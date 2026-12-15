// Package updater checks published releases, installs a verified build, and restarts
// the local Hub on it, returning to the previous build if the new one fails to start.
package updater

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/agent-chat/agent-chat/internal/profile"
)

const (
	manifestAsset = "manifest.json"
	platform      = "windows-x64"
	maxManifest   = 64 << 10
	maxArchive    = 256 << 20
)

func bundleFiles() []string {
	return []string{profile.Current.CLIName + ".exe", "LICENSE", "NOTICE"}
}

type fileEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest is published next to the archive and pins every byte that gets installed.
type Manifest struct {
	Schema   int         `json:"schema"`
	Platform string      `json:"platform"`
	Version  string      `json:"version"`
	Commit   string      `json:"commit"`
	BuiltAt  string      `json:"built_at"`
	BuildID  string      `json:"build_id"`
	Archive  fileEntry   `json:"archive"`
	Files    []fileEntry `json:"files"`
}

// Release describes the newest published build returned by the update source.
type Release struct {
	Version     string `json:"version"`
	BuildID     string `json:"build_id"`
	Commit      string `json:"commit"`
	BuiltAt     string `json:"built_at"`
	PublishedAt string `json:"published_at"`
	Notes       string `json:"notes"`
	URL         string `json:"url"`
	Size        int64  `json:"size"`

	manifest   Manifest
	archiveURL string
}

func hex64(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32
}

func (m Manifest) validate() error {
	if m.Schema != 1 || m.Platform != platform {
		return errors.New("the release is not a Windows x64 build this version understands")
	}
	if !hex64(m.BuildID) || !hex64(m.Archive.SHA256) || m.Archive.Size <= 0 || m.Archive.Size > maxArchive || m.Archive.Name == "" {
		return errors.New("the release manifest is incomplete")
	}
	wantFiles := bundleFiles()
	if len(m.Files) != len(wantFiles) {
		return errors.New("the release manifest lists unexpected files")
	}
	seen := make(map[string]struct{}, len(wantFiles))
	for _, f := range m.Files {
		if !slices.Contains(wantFiles, f.Name) || !hex64(f.SHA256) || f.Size <= 0 || f.Size > maxArchive {
			return errors.New("the release manifest lists unexpected files")
		}
		if _, dup := seen[f.Name]; dup {
			return errors.New("the release manifest lists duplicate files")
		}
		seen[f.Name] = struct{}{}
	}
	return nil
}

type source struct {
	latest  string
	allowed func(*url.URL) bool
	client  *http.Client
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

func newSource() (*source, error) {
	latest := ""
	if repo := strings.TrimSpace(profile.Current.UpdateRepo); repo != "" {
		latest = "https://api.github.com/repos/" + repo + "/releases/latest"
	}
	for _, k := range profile.Current.EnvKeys("UPDATE_SOURCE") {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			latest = v
			break
		}
	}
	if latest == "" {
		return nil, nil
	}
	base, err := url.Parse(latest)
	if err != nil || base.Host == "" || (base.Scheme != "https" && !(base.Scheme == "http" && loopback(base.Hostname()))) {
		return nil, errors.New("the update source must be an https address")
	}
	override := base.Host != "api.github.com"
	allowed := func(u *url.URL) bool {
		if override {
			return u.Scheme == base.Scheme && u.Host == base.Host
		}
		h := strings.ToLower(u.Hostname())
		return u.Scheme == "https" && (h == "api.github.com" || h == "github.com" || strings.HasSuffix(h, ".githubusercontent.com"))
	}
	client := &http.Client{
		Timeout: 10 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || !allowed(req.URL) {
				return errors.New("the release download left the release host")
			}
			return nil
		},
	}
	return &source{latest: latest, allowed: allowed, client: client}, nil
}

func (s *source) get(ctx context.Context, rawURL, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", profile.Current.AppName+"-updater")
	if !s.allowed(req.URL) {
		return nil, errors.New("the release download left the release host")
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		return nil, fmt.Errorf("the release host answered %s", res.Status)
	}
	return res, nil
}

func (s *source) readJSON(ctx context.Context, rawURL, accept string, limit int64, dst any) error {
	res, err := s.get(ctx, rawURL, accept)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > limit {
		return errors.New("the release response is too large")
	}
	return json.Unmarshal(b, dst)
}

func (s *source) latestRelease(ctx context.Context) (*Release, error) {
	var feed struct {
		Draft       bool   `json:"draft"`
		Prerelease  bool   `json:"prerelease"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
		Body        string `json:"body"`
		Assets      []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := s.readJSON(ctx, s.latest, "application/vnd.github+json", 1<<20, &feed); err != nil {
		return nil, fmt.Errorf("read the latest release: %w", err)
	}
	if feed.Draft || feed.Prerelease {
		return nil, errors.New("the latest release is not a stable published build")
	}
	asset := func(name string) (string, int64) {
		for _, a := range feed.Assets {
			if a.Name == name {
				return a.URL, a.Size
			}
		}
		return "", 0
	}
	manifestURL, _ := asset(manifestAsset)
	if manifestURL == "" {
		return nil, errors.New("the latest release has no update manifest")
	}
	var m Manifest
	if err := s.readJSON(ctx, manifestURL, "application/octet-stream", maxManifest, &m); err != nil {
		return nil, fmt.Errorf("read the release manifest: %w", err)
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	archiveURL, size := asset(m.Archive.Name)
	if archiveURL == "" || size != m.Archive.Size {
		return nil, errors.New("the release archive does not match its manifest")
	}
	notes := feed.Body
	if r := []rune(notes); len(r) > 4000 {
		notes = string(r[:4000])
	}
	return &Release{
		Version:     m.Version,
		BuildID:     m.BuildID,
		Commit:      m.Commit,
		BuiltAt:     m.BuiltAt,
		PublishedAt: feed.PublishedAt,
		Notes:       notes,
		URL:         feed.HTMLURL,
		Size:        m.Archive.Size,
		manifest:    m,
		archiveURL:  archiveURL,
	}, nil
}
