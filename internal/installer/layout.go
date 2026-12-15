package installer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/agent-chat/agent-chat/internal/profile"
)

const (
	activeFile   = "active-version"
	previousFile = "previous-version"
)

var noticeAssetNames = []string{"LICENSE", "NOTICE"}

func installRoot(home string) (string, error) {
	if runtime.GOOS != "windows" {
		return filepath.Join(home, ".local", "bin"), nil
	}
	base := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(base) {
		return "", errors.New("LOCALAPPDATA must be an absolute directory")
	}
	return filepath.Join(base, "Programs", profile.Current.DataDirName), nil
}

// StableEntry returns the permanent Windows launcher path when exe resides under
// <InstallRoot>/versions/<id>, or exe unchanged otherwise.
func StableEntry(exe string) string {
	root, err := InstallRoot()
	if err != nil {
		return exe
	}
	return stableEntry(exe, root)
}

func stableEntry(exe, root string) string {
	if runtime.GOOS != "windows" || root == "" {
		return exe
	}
	dir := filepath.Dir(exe)
	id := filepath.Base(dir)
	if _, err := versionDir(root, id); err == nil &&
		strings.EqualFold(filepath.Dir(dir), filepath.Join(root, "versions")) &&
		strings.EqualFold(filepath.Base(exe), programName()) {
		return filepath.Join(root, programName())
	}
	return exe
}

func programName() string {
	if runtime.GOOS == "windows" {
		return profile.Current.CLIName + ".exe"
	}
	return profile.Current.CLIName
}

func versionDir(root, version string) (string, error) {
	if len(version) != sha256.Size*2 || version != strings.ToLower(version) {
		return "", errors.New("invalid installed version pointer")
	}
	if b, err := hex.DecodeString(version); err != nil || len(b) != sha256.Size {
		return "", errors.New("invalid installed version pointer")
	}
	return filepath.Join(root, "versions", version), nil
}

// DispatchInstalled forwards execution from the stable Windows launcher
// (%LOCALAPPDATA%\Programs\AgentChat\agent-chat.exe) to versions/<active-version>/agent-chat.exe.
func DispatchInstalled() (bool, error) {
	if runtime.GOOS != "windows" {
		return false, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	root, err := InstallRoot()
	if err != nil {
		return false, nil
	}
	return dispatchInstalled(exe, root, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
}

func dispatchInstalled(exe, root string, args []string, stdin io.Reader, stdout, stderr io.Writer) (bool, error) {
	if runtime.GOOS != "windows" || !strings.EqualFold(exe, filepath.Join(root, programName())) {
		return false, nil
	}
	b, err := os.ReadFile(filepath.Join(root, activeFile))
	if err != nil {
		return true, fmt.Errorf("repair the installation: %w", err)
	}
	dir, err := versionDir(root, strings.TrimSpace(string(b)))
	if err != nil {
		return true, err
	}
	cmd := exec.Command(filepath.Join(dir, programName()), args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	return true, cmd.Run()
}

type fileChange struct {
	path    string
	data    []byte
	perm    os.FileMode
	existed bool
	old     []byte
	oldPerm os.FileMode
	tmp     string
}

type updates []fileChange

func (u *updates) put(path string, data []byte, perm os.FileMode) {
	*u = append(*u, fileChange{path: path, data: data, perm: perm})
}

func (u *updates) commit() error {
	changes := *u
	if len(changes) == 0 {
		return nil
	}
	cleanupTemps := func(from int) {
		for i := from; i < len(changes); i++ {
			if changes[i].tmp != "" {
				_ = os.Remove(changes[i].tmp)
				changes[i].tmp = ""
			}
		}
	}
	for i := range changes {
		c := &changes[i]
		if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
			cleanupTemps(0)
			return err
		}
		if info, err := os.Lstat(c.path); err == nil {
			if !info.Mode().IsRegular() {
				cleanupTemps(0)
				return fmt.Errorf("refusing to overwrite non-regular file %s", c.path)
			}
			old, err := os.ReadFile(c.path)
			if err != nil {
				cleanupTemps(0)
				return err
			}
			c.existed, c.old, c.oldPerm = true, old, info.Mode().Perm()
		} else if !errors.Is(err, os.ErrNotExist) {
			cleanupTemps(0)
			return err
		}
		f, err := os.CreateTemp(filepath.Dir(c.path), ".agent-chat-tmp-*")
		if err != nil {
			cleanupTemps(0)
			return err
		}
		tmpName := f.Name()
		if _, err := f.Write(c.data); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpName)
			cleanupTemps(0)
			return err
		}
		if err := f.Chmod(c.perm); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpName)
			cleanupTemps(0)
			return err
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(tmpName)
			cleanupTemps(0)
			return err
		}
		c.tmp = tmpName
	}
	applied := 0
	for i := range changes {
		c := &changes[i]
		if err := os.Rename(c.tmp, c.path); err != nil {
			cleanupTemps(i)
			for j := applied - 1; j >= 0; j-- {
				prev := changes[j]
				if prev.existed {
					_ = os.WriteFile(prev.path, prev.old, prev.oldPerm)
				} else {
					_ = os.Remove(prev.path)
				}
			}
			return err
		}
		c.tmp = ""
		applied++
	}
	return nil
}

func (u *updates) activate(root, id string) {
	path := filepath.Join(root, activeFile)
	current, err := os.ReadFile(path)
	if err == nil {
		old := strings.TrimSpace(string(current))
		if old == id {
			return
		}
		if previous, valid := versionDir(root, old); valid == nil && checkVersion(previous, old) == nil {
			u.put(filepath.Join(root, previousFile), []byte(old+"\n"), 0o600)
		}
	}
	u.put(path, []byte(id+"\n"), 0o600)
}

// Selected reads the active and previous version pointers; a missing pointer is empty.
func Selected() (active, previous string) {
	root, err := InstallRoot()
	if err != nil {
		return "", ""
	}
	return selectedInRoot(root)
}

func selectedInRoot(root string) (active, previous string) {
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(root, name))
		return strings.TrimSpace(string(b))
	}
	return read(activeFile), read(previousFile)
}

// Restore selects active again after a failed update and keeps previous as the build
// before it (falling back to active when previous is unusable), so a later rollback
// never selects the build that failed.
func Restore(active, previous string) error {
	root, err := InstallRoot()
	if err != nil {
		return err
	}
	return restoreInRoot(root, active, previous)
}

func restoreInRoot(root, active, previous string) error {
	dir, err := versionDir(root, active)
	if err != nil {
		return err
	}
	if err = checkVersion(dir, active); err != nil {
		return err
	}
	if prevDir, err := versionDir(root, previous); err != nil || checkVersion(prevDir, previous) != nil {
		previous = active
	}
	var u updates
	u.put(filepath.Join(root, activeFile), []byte(active+"\n"), 0o600)
	u.put(filepath.Join(root, previousFile), []byte(previous+"\n"), 0o600)
	return u.commit()
}

// Rollback swaps previous-version into active-version on Windows after verifying the target payload.
func Rollback() (InstallResult, error) {
	var res InstallResult
	if runtime.GOOS != "windows" {
		return res, errors.New("version rollback is available on Windows only")
	}
	root, err := InstallRoot()
	if err != nil {
		return res, err
	}
	return rollbackInRoot(root)
}

func rollbackInRoot(root string) (InstallResult, error) {
	var res InstallResult
	b, err := os.ReadFile(filepath.Join(root, previousFile))
	if err != nil {
		return res, fmt.Errorf("no earlier installation available: %w", err)
	}
	id := strings.TrimSpace(string(b))
	dir, err := versionDir(root, id)
	if err != nil {
		return res, err
	}
	if err = checkVersion(dir, id); err != nil {
		return res, err
	}
	var u updates
	u.activate(root, id)
	if err = u.commit(); err != nil {
		return res, err
	}
	res.VersionID = id
	res.BinaryPath = filepath.Join(root, programName())
	return res, nil
}

type asset struct {
	name   string
	source string
}

func (a asset) copyTo(w io.Writer) error {
	f, err := os.Open(a.source)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

func bundleAssets(exe string) ([]asset, error) {
	info, err := os.Stat(exe)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("executable %s is not a regular file", exe)
	}
	files := []asset{{name: programName(), source: exe}}
	base := filepath.Dir(exe)
	for _, name := range noticeAssetNames {
		path := filepath.Join(base, name)
		fi, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("sibling %s must be a regular file", name)
		}
		files = append(files, asset{name: name, source: path})
	}
	return files, nil
}

func buildID(files []asset) (string, error) {
	h := sha256.New()
	for _, a := range files {
		part := sha256.New()
		if err := a.copyTo(part); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s:%x\n", a.name, part.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifyRuntime(dir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, programName()), "version")
	out, err := cmd.Output()
	if err != nil || !strings.HasPrefix(string(out), profile.Current.CLIName+" ") {
		return errors.New("installed program failed its version check")
	}
	return nil
}

func verifyPayload(dir, id string) error {
	files, err := bundleAssets(filepath.Join(dir, programName()))
	if err != nil {
		return errors.New("installation payload failed verification")
	}
	installed, err := buildID(files)
	if err != nil || installed != id {
		return errors.New("installation payload failed verification")
	}
	return nil
}

func checkVersion(dir, id string) error {
	if err := verifyPayload(dir, id); err != nil {
		return err
	}
	return verifyRuntime(dir)
}

// VerifyInstalled checks the files on disk without executing an existing installation.
func VerifyInstalled(root, id string) error {
	dir, err := versionDir(root, id)
	if err != nil {
		return err
	}
	return verifyPayload(dir, id)
}

// stageVersion copies the verified executable and any sibling LICENSE/NOTICE files into
// <root>/versions/<build_id>/ before returning the build ID.
func stageVersion(root, current string) (string, error) {
	files, err := bundleAssets(current)
	if err != nil {
		return "", fmt.Errorf("validate bundle: %w", err)
	}
	id, err := buildID(files)
	if err != nil {
		return "", fmt.Errorf("hash bundle: %w", err)
	}
	dest, err := versionDir(root, id)
	if err != nil {
		return "", err
	}
	versions := filepath.Dir(dest)
	if err = os.MkdirAll(versions, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dest)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if info != nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("unexpected installation directory type")
		}
		if checkVersion(dest, id) == nil {
			return id, nil
		}
	}
	dir, err := os.MkdirTemp(versions, ".install-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)

	for _, a := range files {
		path := filepath.Join(dir, a.name)
		perm := os.FileMode(0o600)
		if a.name == programName() {
			perm = 0o700
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
		if err != nil {
			return "", err
		}
		if err = errors.Join(a.copyTo(f), f.Close()); err != nil {
			return "", err
		}
	}
	if err = checkVersion(dir, id); err != nil {
		return "", err
	}
	if info == nil {
		if err = os.Rename(dir, dest); err != nil {
			return "", err
		}
		return id, nil
	}
	// Repair damaged files in place while removing unexpected notice files that would break payload ID.
	present := make(map[string]bool, len(files))
	var repair updates
	for _, a := range files {
		present[a.name] = true
		data, err := os.ReadFile(filepath.Join(dir, a.name))
		if err != nil {
			return "", err
		}
		perm := os.FileMode(0o600)
		if a.name == programName() {
			perm = 0o700
		}
		repair.put(filepath.Join(dest, a.name), data, perm)
	}
	if err = repair.commit(); err != nil {
		return "", err
	}
	for _, name := range noticeAssetNames {
		if !present[name] {
			_ = os.Remove(filepath.Join(dest, name))
		}
	}
	if err = checkVersion(dest, id); err != nil {
		return "", err
	}
	return id, nil
}

func ensureLauncher(root, current, target string, u *updates) error {
	if _, err := os.Stat(filepath.Join(root, activeFile)); err == nil {
		if f, err := os.Lstat(target); err == nil && f.Mode().IsRegular() {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := os.ReadFile(current)
	if err != nil {
		return err
	}
	u.put(target, data, 0o700)
	return nil
}

func fileSHA256(path string) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	f, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return zero, err
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

// updateLegacyBin refreshes an existing legacy %USERPROFILE%\.local\bin\agent-chat.exe
// when writable, without failing installation if it is locked or read-only.
func updateLegacyBin(home, current, launcherPath string) string {
	if runtime.GOOS != "windows" || home == "" {
		return ""
	}
	legacyPath := filepath.Join(home, ".local", "bin", programName())
	if strings.EqualFold(legacyPath, launcherPath) {
		return ""
	}
	info, err := os.Lstat(legacyPath)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	srcSum, err := fileSHA256(current)
	if err != nil {
		return ""
	}
	if dstSum, err := fileSHA256(legacyPath); err == nil && srcSum == dstSum {
		return ""
	}
	src, err := os.Open(current)
	if err != nil {
		return fmt.Sprintf("skipped legacy binary update (%s): %v", legacyPath, err)
	}
	defer src.Close()

	tmp, err := os.CreateTemp(filepath.Dir(legacyPath), ".agent-chat-legacy-*")
	if err != nil {
		return fmt.Sprintf("skipped legacy binary update (%s): %v", legacyPath, err)
	}
	tmpPath := tmp.Name()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Sprintf("skipped legacy binary update (%s): %v", legacyPath, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Sprintf("skipped legacy binary update (%s): %v", legacyPath, err)
	}
	if err := os.Rename(tmpPath, legacyPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Sprintf("legacy binary %s is in use or not writable; kept existing copy (%v)", legacyPath, err)
	}
	return ""
}
