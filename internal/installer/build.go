package installer

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/agent-chat/agent-chat/internal/profile"
)

// Build identifies the running program. BuildID is a 64-hex SHA-256 over the
// program and any sibling LICENSE/NOTICE files, matching versions/<id> on Windows.
type Build struct {
	Version   string `json:"version"`
	BuildID   string `json:"build_id"`
	Commit    string `json:"commit"`
	BuiltAt   string `json:"built_at"`
	Modified  bool   `json:"modified,omitempty"`
	Installed bool   `json:"-"`
}

var currentBuild = sync.OnceValue(func() Build {
	b := Build{Version: profile.Current.Version}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				b.Commit = s.Value
			case "vcs.time":
				b.BuiltAt = s.Value
			case "vcs.modified":
				b.Modified = s.Value == "true"
			}
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return b
	}
	root, err := InstallRoot()
	if err != nil || runtime.GOOS != "windows" {
		return b
	}
	dir := filepath.Dir(exe)
	id := filepath.Base(dir)
	if _, err := versionDir(root, id); err == nil &&
		strings.EqualFold(filepath.Dir(dir), filepath.Join(root, "versions")) &&
		strings.EqualFold(filepath.Base(exe), programName()) {
		b.BuildID, b.Installed = id, true
	}
	return b
})

// CurrentBuild reports the running program metadata. BuildID is populated when
// running from an installed Windows versions/<id> directory.
func CurrentBuild() Build { return currentBuild() }

// InstallRoot is the per-user installation directory holding the launcher and versions/
// on Windows (%LOCALAPPDATA%\Programs\AgentChat), or ~/.local/bin on Unix.
func InstallRoot() (string, error) {
	if runtime.GOOS == "windows" {
		return installRoot("")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return installRoot(home)
}

// VersionProgram returns the executable path inside an installed version directory.
func VersionProgram(root, id string) (string, error) {
	dir, err := versionDir(root, id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, programName()), nil
}

// BundleID returns the deterministic 64-hex SHA-256 build ID over exe plus
// sibling LICENSE and NOTICE files when present alongside exe.
func BundleID(exe string) (string, error) {
	files, err := bundleAssets(exe)
	if err != nil {
		return "", err
	}
	return buildID(files)
}
