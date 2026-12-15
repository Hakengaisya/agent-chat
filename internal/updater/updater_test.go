package updater

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/agent-chat/agent-chat/internal/installer"
	"github.com/agent-chat/agent-chat/internal/profile"
)

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func writeZip(t *testing.T, path string, entries map[string][]byte) []byte {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func validManifest(buildID string, archive []byte, files []fileEntry) Manifest {
	return Manifest{
		Schema:   1,
		Platform: platform,
		Version:  "0.3.0",
		Commit:   "abcdef0123456789",
		BuiltAt:  "2026-12-16T00:00:00Z",
		BuildID:  buildID,
		Archive: fileEntry{
			Name:   "agent-chat-windows-x64.zip",
			Size:   int64(len(archive)),
			SHA256: shaHex(archive),
		},
		Files: files,
	}
}

func TestManifestValidation(t *testing.T) {
	id := strings.Repeat("a", 64)
	exe := profile.Current.CLIName + ".exe"
	goodFiles := []fileEntry{
		{Name: exe, Size: 10, SHA256: shaHex([]byte("0123456789"))},
		{Name: "LICENSE", Size: 5, SHA256: shaHex([]byte("licen"))},
		{Name: "NOTICE", Size: 4, SHA256: shaHex([]byte("note"))},
	}
	m := validManifest(id, []byte("zipdata"), goodFiles)
	if err := m.validate(); err != nil {
		t.Fatalf("expected valid manifest: %v", err)
	}

	badSchema := m
	badSchema.Schema = 2
	if err := badSchema.validate(); err == nil {
		t.Fatal("accepted schema != 1")
	}

	badPlatform := m
	badPlatform.Platform = "linux-amd64"
	if err := badPlatform.validate(); err == nil {
		t.Fatal("accepted wrong platform")
	}

	badUpper := m
	badUpper.BuildID = strings.Repeat("A", 64)
	if err := badUpper.validate(); err == nil {
		t.Fatal("accepted uppercase build_id")
	}

	dupFiles := m
	dupFiles.Files = []fileEntry{goodFiles[0], goodFiles[0], goodFiles[1]}
	if err := dupFiles.validate(); err == nil {
		t.Fatal("accepted duplicate file entries")
	}

	extraFiles := m
	extraFiles.Files = append(append([]fileEntry{}, goodFiles...), fileEntry{Name: "runtime/node.exe", Size: 1, SHA256: id})
	if err := extraFiles.validate(); err == nil {
		t.Fatal("accepted extra file entry")
	}
}

func TestSourceLatestReleaseChecks(t *testing.T) {
	id := strings.Repeat("b", 64)
	exeName := profile.Current.CLIName + ".exe"
	exeBytes := []byte("exe-bytes")
	licBytes := []byte("gpl")
	notBytes := []byte("notice")
	zipBytes := writeZip(t, filepath.Join(t.TempDir(), "bundle.zip"), map[string][]byte{
		exeName:   exeBytes,
		"LICENSE": licBytes,
		"NOTICE":  notBytes,
	})
	manifest := validManifest(id, zipBytes, []fileEntry{
		{Name: exeName, Size: int64(len(exeBytes)), SHA256: shaHex(exeBytes)},
		{Name: "LICENSE", Size: int64(len(licBytes)), SHA256: shaHex(licBytes)},
		{Name: "NOTICE", Size: int64(len(notBytes)), SHA256: shaHex(notBytes)},
	})

	var draft, prerelease bool
	var reportedSize int64 = int64(len(zipBytes))
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"draft":        draft,
				"prerelease":   prerelease,
				"html_url":     srv.URL + "/release",
				"published_at": "2026-12-16T01:00:00Z",
				"body":         "Release notes",
				"assets": []map[string]any{
					{"name": manifestAsset, "size": 512, "browser_download_url": srv.URL + "/manifest.json"},
					{"name": manifest.Archive.Name, "size": reportedSize, "browser_download_url": srv.URL + "/bundle.zip"},
				},
			})
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(manifest)
		case "/bundle.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv(profile.Current.EnvKeys("UPDATE_SOURCE")[0], srv.URL+"/latest")
	src, err := newSource()
	if err != nil {
		t.Fatalf("newSource: %v", err)
	}
	rel, err := src.latestRelease(t.Context())
	if err != nil || rel.BuildID != id || rel.Size != int64(len(zipBytes)) {
		t.Fatalf("latestRelease failed: %+v err=%v", rel, err)
	}

	draft = true
	if _, err := src.latestRelease(t.Context()); err == nil {
		t.Fatal("accepted draft release")
	}
	draft, prerelease = false, true
	if _, err := src.latestRelease(t.Context()); err == nil {
		t.Fatal("accepted prerelease")
	}
	prerelease = false
	reportedSize = 1
	if _, err := src.latestRelease(t.Context()); err == nil {
		t.Fatal("accepted mismatched archive size")
	}
}

func TestExtractRejectsTamperExtraAndTraversal(t *testing.T) {
	exeName := profile.Current.CLIName + ".exe"
	exeBytes := []byte("exe-content")
	licBytes := []byte("license")
	notBytes := []byte("notice")
	want := []fileEntry{
		{Name: exeName, Size: int64(len(exeBytes)), SHA256: shaHex(exeBytes)},
		{Name: "LICENSE", Size: int64(len(licBytes)), SHA256: shaHex(licBytes)},
		{Name: "NOTICE", Size: int64(len(notBytes)), SHA256: shaHex(notBytes)},
	}

	tmp := t.TempDir()
	goodZip := filepath.Join(tmp, "good.zip")
	writeZip(t, goodZip, map[string][]byte{exeName: exeBytes, "LICENSE": licBytes, "NOTICE": notBytes})
	if err := extract(goodZip, filepath.Join(tmp, "out-good"), want); err != nil {
		t.Fatalf("extract good zip failed: %v", err)
	}

	badDigest := filepath.Join(tmp, "bad-digest.zip")
	writeZip(t, badDigest, map[string][]byte{exeName: []byte("tamper-time"), "LICENSE": licBytes, "NOTICE": notBytes})
	if err := extract(badDigest, filepath.Join(tmp, "out-bad"), want); err == nil {
		t.Fatal("accepted tampered file digest")
	}

	extraZip := filepath.Join(tmp, "extra.zip")
	writeZip(t, extraZip, map[string][]byte{exeName: exeBytes, "LICENSE": licBytes, "NOTICE": notBytes, "evil.exe": []byte("x")})
	if err := extract(extraZip, filepath.Join(tmp, "out-extra"), want); err == nil {
		t.Fatal("accepted archive with extra file")
	}

	traversalZip := filepath.Join(tmp, "traversal.zip")
	writeZip(t, traversalZip, map[string][]byte{"../" + exeName: exeBytes, "LICENSE": licBytes, "NOTICE": notBytes})
	if err := extract(traversalZip, filepath.Join(tmp, "out-trav"), want); err == nil {
		t.Fatal("accepted archive with path traversal")
	}
}

func TestManagerApplyErrorsAndRecoveryTarget(t *testing.T) {
	if got := recoveryTarget("cur", "cand", "cand"); got != "cur" {
		t.Fatalf("recoveryTarget(cur, cand, cand) = %q, want cur", got)
	}
	if got := recoveryTarget("cur", "prev", "cand"); got != "prev" {
		t.Fatalf("recoveryTarget(cur, prev, cand) = %q, want prev", got)
	}

	m := &Manager{
		opts:    Options{DBPath: filepath.Join(t.TempDir(), "db.sqlite")},
		current: installer.Build{Version: "0.2.0", BuildID: strings.Repeat("1", 64), BuiltAt: "2026-12-15T00:00:00Z", Installed: true},
		state:   "idle",
	}
	if runtime.GOOS != "windows" {
		m.reason = "unsupported"
	}
	if _, err := m.Apply(strings.Repeat("2", 64)); !errors.Is(err, ErrStale) && !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unexpected error for empty latest: %v", err)
	}

	m.reason = ""
	m.latest = &Release{BuildID: strings.Repeat("2", 64), BuiltAt: "2026-12-14T00:00:00Z"}
	if _, err := m.Apply(m.latest.BuildID); !errors.Is(err, ErrNotNewer) {
		t.Fatalf("expected ErrNotNewer, got %v", err)
	}
	if _, err := m.Apply(strings.Repeat("3", 64)); !errors.Is(err, ErrStale) {
		t.Fatalf("expected ErrStale, got %v", err)
	}

	m.reason = "disabled"
	if _, err := m.Apply(m.latest.BuildID); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
}

func TestPruneKeepsThreeAndCleansTrash(t *testing.T) {
	root := t.TempDir()
	versions := filepath.Join(root, "versions")
	ids := []string{
		strings.Repeat("1", 64), // active
		strings.Repeat("2", 64), // previous
		strings.Repeat("3", 64), // newest older (kept as #3)
		strings.Repeat("4", 64), // oldest (removed)
	}
	now := time.Now()
	ages := []time.Duration{0, time.Hour, 2 * time.Hour, 3 * time.Hour}
	for i, id := range ids {
		dir := filepath.Join(versions, id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, profile.Current.CLIName+".exe"), []byte("x"), 0o700); err != nil {
			t.Fatal(err)
		}
		mod := now.Add(-ages[i])
		if err := os.Chtimes(dir, mod, mod); err != nil {
			t.Fatalf("Chtimes(%s): %v", id, err)
		}
	}
	trash := filepath.Join(versions, ".remove-"+strings.Repeat("9", 64))
	if err := os.MkdirAll(trash, 0o700); err != nil {
		t.Fatal(err)
	}
	prune(root, ids[0], ids[1])

	for _, kept := range ids[:3] {
		if _, err := os.Stat(filepath.Join(versions, kept)); err != nil {
			t.Fatalf("expected version %s to be kept: %v", kept, err)
		}
	}
	if _, err := os.Stat(filepath.Join(versions, ids[3])); !os.IsNotExist(err) {
		t.Fatalf("expected oldest version %s to be removed", ids[3])
	}
	if _, err := os.Stat(trash); !os.IsNotExist(err) {
		t.Fatalf("expected stale .remove-* folder to be removed")
	}
}
