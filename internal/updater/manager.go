package updater

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/agent-chat/agent-chat/internal/installer"
	"github.com/agent-chat/agent-chat/internal/profile"
)

var (
	ErrBusy        = errors.New("an update check or installation is already running")
	ErrStale       = errors.New("check for updates again; the selected build is no longer the latest")
	ErrUnsupported = errors.New("this copy cannot update itself")
	ErrNotNewer    = errors.New("the latest release is not newer than the running build")
)

type Progress struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// Result is written by the restart helper and survives the restart it reports on.
type Result struct {
	Status     string `json:"status"`
	From       string `json:"from"`
	To         string `json:"to"`
	Error      string `json:"error,omitempty"`
	FinishedAt string `json:"finished_at"`
}

type Status struct {
	Supported  bool            `json:"supported"`
	Reason     string          `json:"reason"`
	Current    installer.Build `json:"current"`
	Latest     *Release        `json:"latest"`
	Available  bool            `json:"available"`
	CheckedAt  *time.Time      `json:"checked_at"`
	State      string          `json:"state"`
	Progress   *Progress       `json:"progress"`
	Error      string          `json:"error"`
	LastResult *Result         `json:"last_result"`
}

type Options struct {
	DBPath    string
	Addr      string
	ServeArgs []string
	Shutdown  func()
}

type Manager struct {
	opts    Options
	current installer.Build
	src     *source
	reason  string

	mu        sync.Mutex
	state     string
	progress  *Progress
	err       string
	latest    *Release
	checkedAt *time.Time
}

func resultPath(db string) string { return db + ".update.json" }

func New(opts Options) *Manager {
	m := &Manager{opts: opts, current: installer.CurrentBuild(), state: "idle"}
	src, err := newSource()
	switch {
	case runtime.GOOS != "windows":
		m.reason = "Updates are available for the Windows installation only."
	case !m.current.Installed:
		m.reason = fmt.Sprintf("This copy was not installed with %s-Setup.exe, so it cannot update itself.", profile.Current.AppName)
	case err != nil:
		m.reason = err.Error()
	case src == nil:
		m.reason = "This build has no update source."
	case opts.DBPath == "" || opts.DBPath == ":memory:":
		m.reason = "An in-memory Hub cannot record an update across its restart."
	}
	m.src = src
	return m
}

func (m *Manager) lastResult() *Result {
	if m.opts.DBPath == "" || m.opts.DBPath == ":memory:" {
		return nil
	}
	b, err := os.ReadFile(resultPath(m.opts.DBPath))
	if err != nil {
		return nil
	}
	var r Result
	if json.Unmarshal(b, &r) != nil || r.Status == "" {
		return nil
	}
	return &r
}

func newer(latest *Release, current installer.Build) bool {
	if latest == nil || latest.BuildID == current.BuildID {
		return false
	}
	l, err := time.Parse(time.RFC3339, latest.BuiltAt)
	if err != nil {
		return false
	}
	c, err := time.Parse(time.RFC3339, current.BuiltAt)
	return err != nil || l.After(c)
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status()
}

func (m *Manager) status() Status {
	s := Status{
		Supported:  m.reason == "",
		Reason:     m.reason,
		Current:    m.current,
		Latest:     m.latest,
		CheckedAt:  m.checkedAt,
		Available:  m.reason == "" && newer(m.latest, m.current),
		State:      m.state,
		Error:      m.err,
		LastResult: m.lastResult(),
	}
	if m.progress != nil {
		p := *m.progress
		s.Progress = &p
	}
	return s
}

func (m *Manager) busy() bool {
	return m.state != "idle" && m.state != "failed"
}

// Check contacts the release feed without installing anything.
func (m *Manager) Check(ctx context.Context) (Status, error) {
	m.mu.Lock()
	if m.reason != "" {
		defer m.mu.Unlock()
		return m.status(), ErrUnsupported
	}
	if m.busy() {
		defer m.mu.Unlock()
		return m.status(), ErrBusy
	}
	m.state, m.err = "checking", ""
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	latest, err := m.src.latestRelease(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.state = "idle"
	if err != nil {
		m.err = err.Error()
		return m.status(), err
	}
	now := time.Now().UTC()
	m.latest, m.checkedAt = latest, &now
	return m.status(), nil
}

// SetupHandover accepts a local setup request only after the new installation is selected.
func (m *Manager) SetupHandover(pid int, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy() {
		return ErrBusy
	}
	if runtime.GOOS != "windows" || m.opts.Shutdown == nil || pid != os.Getpid() || !hex64(id) || id == m.current.BuildID {
		return ErrStale
	}
	selected, _ := installer.Selected()
	root, err := installer.InstallRoot()
	if err != nil || selected != id || installer.VerifyInstalled(root, id) != nil {
		return ErrStale
	}
	m.state = "restarting"
	time.AfterFunc(250*time.Millisecond, m.opts.Shutdown)
	return nil
}

// Apply installs the checked release in the background and then restarts the Hub on it.
func (m *Manager) Apply(buildID string) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.reason != "":
		return m.status(), ErrUnsupported
	case m.busy():
		return m.status(), ErrBusy
	case m.latest == nil || m.latest.BuildID != buildID:
		return m.status(), ErrStale
	case !newer(m.latest, m.current):
		return m.status(), ErrNotNewer
	}
	release := *m.latest
	m.state, m.err, m.progress = "downloading", "", &Progress{Total: release.Size}
	go m.run(release)
	return m.status(), nil
}

func (m *Manager) set(state string) {
	m.mu.Lock()
	m.state = state
	m.mu.Unlock()
}

func (m *Manager) fail(err error) {
	m.mu.Lock()
	m.state, m.err, m.progress = "failed", err.Error(), nil
	m.mu.Unlock()
}

func recoveryTarget(active, previous, candidate string) string {
	if strings.EqualFold(previous, candidate) {
		return active
	}
	return previous
}

func (m *Manager) run(release Release) {
	_, previous := installer.Selected()
	previous = recoveryTarget(m.current.BuildID, previous, release.BuildID)
	if err := m.install(release, previous); err != nil {
		m.fail(err)
		return
	}
	m.set("restarting")
	if err := m.restart(release.BuildID, previous); err != nil {
		m.fail(errors.Join(fmt.Errorf("start the restart helper: %w", err), installer.Restore(m.current.BuildID, previous)))
		return
	}
	if m.opts.Shutdown != nil {
		time.AfterFunc(1500*time.Millisecond, m.opts.Shutdown)
	}
}

type counter struct {
	m *Manager
	w io.Writer
}

func (c counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.m.mu.Lock()
	if c.m.progress != nil {
		c.m.progress.Done += int64(n)
	}
	c.m.mu.Unlock()
	return n, err
}

func (m *Manager) install(release Release, previous string) error {
	root, err := installer.InstallRoot()
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(root, ".update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	archive := filepath.Join(tmp, "bundle.zip")
	if err := m.download(ctx, release, archive); err != nil {
		return err
	}
	m.set("verifying")
	bundle := filepath.Join(tmp, "bundle")
	if err := extract(archive, bundle, release.manifest.Files); err != nil {
		return err
	}
	m.set("installing")
	exeName := profile.Current.CLIName + ".exe"
	cmd := exec.CommandContext(ctx, filepath.Join(bundle, exeName), "install", "--clients", "installed")
	cmd.Dir = bundle
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return fmt.Errorf("install the new build: %s", firstLine(exit.Stderr))
		}
		return fmt.Errorf("install the new build: %w", err)
	}
	var res installer.InstallResult
	if json.Unmarshal(out, &res) != nil || res.VersionID != release.BuildID {
		return errors.Join(
			errors.New("the installed build differs from the release manifest"),
			installer.Restore(m.current.BuildID, previous),
		)
	}
	return nil
}

func firstLine(b []byte) string {
	for i, c := range b {
		if c == '\n' || c == '\r' {
			return string(b[:i])
		}
	}
	return string(b)
}

func (m *Manager) download(ctx context.Context, release Release, path string) error {
	res, err := m.src.get(ctx, release.archiveURL, "application/octet-stream")
	if err != nil {
		return fmt.Errorf("download the release: %w", err)
	}
	defer res.Body.Close()
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	h := sha256.New()
	want := release.manifest.Archive
	n, err := io.Copy(counter{m, io.MultiWriter(f, h)}, io.LimitReader(res.Body, want.Size+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("download the release: %w", err)
	}
	if n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return errors.New("the downloaded release does not match its manifest")
	}
	return nil
}

func isSafeRelZipName(name string) bool {
	if name == "" || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(name)))
	if clean != name || clean == "." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return false
	}
	return !filepath.IsAbs(filepath.FromSlash(name))
}

func extract(archive, dir string, files []fileEntry) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("open the release archive: %w", err)
	}
	defer zr.Close()
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !isSafeRelZipName(f.Name) {
			return errors.New("the release archive contains an unsafe path")
		}
		if entries[f.Name] != nil {
			return errors.New("the release archive repeats a file")
		}
		entries[f.Name] = f
	}
	if len(entries) != len(files) {
		return errors.New("the release archive holds unexpected files")
	}
	for _, want := range files {
		if !isSafeRelZipName(want.Name) {
			return errors.New("the release manifest contains an unsafe path")
		}
		f := entries[want.Name]
		if f == nil {
			return errors.New("the release archive is missing " + want.Name)
		}
		dst := filepath.Join(dir, filepath.FromSlash(want.Name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := extractOne(f, dst, want); err != nil {
			return err
		}
	}
	return nil
}

func extractOne(f *zip.File, dst string, want fileEntry) error {
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(r, want.Size+1))
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	if n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return errors.New(want.Name + " does not match its manifest")
	}
	return nil
}

func (m *Manager) restart(to, previous string) error {
	root, err := installer.InstallRoot()
	if err != nil {
		return err
	}
	helper, err := installer.VersionProgram(root, to)
	if err != nil {
		return err
	}
	args := []string{
		restartCommand,
		"--pid", strconv.Itoa(os.Getpid()),
		"--addr", m.opts.Addr,
		"--root", root,
		"--from", m.current.BuildID,
		"--to", to,
		"--previous", previous,
		"--result", resultPath(m.opts.DBPath),
	}
	if visibleConsole() {
		args = append(args, "--console")
	}
	args = append(args, "--", "serve")
	args = append(args, m.opts.ServeArgs...)
	cmd := exec.Command(helper, args...)
	cmd.Dir = filepath.Dir(helper)
	cmd.SysProcAttr = detached()
	_, err = startDetached(cmd)
	return err
}
