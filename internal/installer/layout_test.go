package installer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func buildStubCLI(t *testing.T, dir, label string) string {
	t.Helper()
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "main.go")
	src := fmt.Sprintf(`package main
import (
	"fmt"
	"os"
	"strconv"
	"time"
)
func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println("agent-chat %s")
			return
		case "exit-code":
			if len(os.Args) > 2 {
				n, _ := strconv.Atoi(os.Args[2])
				os.Exit(n)
			}
			os.Exit(2)
		case "sleep":
			time.Sleep(15 * time.Second)
			return
		}
	}
	fmt.Println("ok")
}
`, label)
	if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
		t.Fatalf("write stub source: %v", err)
	}
	outPath := filepath.Join(dir, programName())
	cmd := exec.Command("go", "build", "-o", outPath, srcPath)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build stub CLI: %v\n%s", err, string(out))
	}
	return outPath
}

func sha256Bytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestBundleIDAndNotices(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, programName())
	exeData := []byte("fake-binary-bytes-1")
	if err := os.WriteFile(exe, exeData, 0o700); err != nil {
		t.Fatalf("write exe: %v", err)
	}

	idOnly, err := BundleID(exe)
	if err != nil {
		t.Fatalf("BundleID(exe only): %v", err)
	}
	wantOnly := sha256Bytes([]byte(fmt.Sprintf("%s:%s\n", programName(), sha256Bytes(exeData))))
	if idOnly != wantOnly {
		t.Fatalf("BundleID(exe only) = %s, want %s", idOnly, wantOnly)
	}

	// Basename does not change BundleID.
	alt := filepath.Join(t.TempDir(), "renamed-bin")
	if err := os.WriteFile(alt, exeData, 0o700); err != nil {
		t.Fatalf("write alt exe: %v", err)
	}
	if got, err := BundleID(alt); err != nil || got != idOnly {
		t.Fatalf("BundleID(renamed) = %q, %v; want %s", got, err, idOnly)
	}

	// Adding LICENSE and NOTICE updates BundleID deterministically.
	licData := []byte("GPL-3.0-only text")
	notData := []byte("NOTICE text")
	if err := os.WriteFile(filepath.Join(dir, "LICENSE"), licData, 0o600); err != nil {
		t.Fatalf("write LICENSE: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "NOTICE"), notData, 0o600); err != nil {
		t.Fatalf("write NOTICE: %v", err)
	}
	idWithNotices, err := BundleID(exe)
	if err != nil {
		t.Fatalf("BundleID(with notices): %v", err)
	}
	if idWithNotices == idOnly {
		t.Fatalf("expected BundleID to change when LICENSE/NOTICE are added")
	}
	wantWithNotices := sha256Bytes([]byte(fmt.Sprintf(
		"%s:%s\nLICENSE:%s\nNOTICE:%s\n",
		programName(), sha256Bytes(exeData), sha256Bytes(licData), sha256Bytes(notData),
	)))
	if idWithNotices != wantWithNotices {
		t.Fatalf("BundleID(with notices) = %s, want %s", idWithNotices, wantWithNotices)
	}

	// Changing NOTICE changes BundleID.
	if err := os.WriteFile(filepath.Join(dir, "NOTICE"), []byte("changed"), 0o600); err != nil {
		t.Fatalf("update NOTICE: %v", err)
	}
	idChanged, err := BundleID(exe)
	if err != nil {
		t.Fatalf("BundleID(changed notice): %v", err)
	}
	if idChanged == idWithNotices {
		t.Fatalf("expected BundleID to change when NOTICE changes")
	}

	// Symlinked sibling LICENSE is rejected if platform permits symlinks.
	symDir := t.TempDir()
	symExe := filepath.Join(symDir, programName())
	if err := os.WriteFile(symExe, exeData, 0o700); err != nil {
		t.Fatalf("write symExe: %v", err)
	}
	if err := os.Symlink(filepath.Join(dir, "LICENSE"), filepath.Join(symDir, "LICENSE")); err == nil {
		if _, err := BundleID(symExe); err == nil {
			t.Fatalf("expected symlinked sibling LICENSE to be rejected")
		}
	}
}

func TestVersionProgramAndStableEntry(t *testing.T) {
	validID := strings.Repeat("a", 64)
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", "relative/path")
		if _, err := InstallRoot(); err == nil {
			t.Fatalf("expected relative LOCALAPPDATA to fail")
		}
		tmpLocal := t.TempDir()
		t.Setenv("LOCALAPPDATA", tmpLocal)
		root, err := InstallRoot()
		if err != nil {
			t.Fatalf("InstallRoot: %v", err)
		}
		wantRoot := filepath.Join(tmpLocal, "Programs", "AgentChat")
		if !strings.EqualFold(root, wantRoot) {
			t.Fatalf("InstallRoot = %q, want %q", root, wantRoot)
		}
		versioned := filepath.Join(root, "versions", validID, programName())
		if got := StableEntry(versioned); !strings.EqualFold(got, filepath.Join(root, programName())) {
			t.Fatalf("StableEntry(versioned) = %q, want %q", got, filepath.Join(root, programName()))
		}
		other := filepath.Join(tmpLocal, "elsewhere", programName())
		if got := StableEntry(other); got != other {
			t.Fatalf("StableEntry(other) = %q, want unchanged %q", got, other)
		}
	}

	root := t.TempDir()
	if got, err := VersionProgram(root, validID); err != nil || got != filepath.Join(root, "versions", validID, programName()) {
		t.Fatalf("VersionProgram(valid) = %q, %v", got, err)
	}
	for _, bad := range []string{"", "short", strings.Repeat("A", 64), "../" + strings.Repeat("a", 61), strings.Repeat("z", 64)} {
		if _, err := VersionProgram(root, bad); err == nil {
			t.Fatalf("expected VersionProgram(%q) to fail", bad)
		}
	}
}

func TestStageActivateRollbackAndDispatchWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows versioned layout and dispatch test")
	}
	tmpLocal := t.TempDir()
	tmpHome := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmpLocal)
	t.Setenv("USERPROFILE", tmpHome)

	// Place a sentinel DB at %LOCALAPPDATA%\AgentChat\agent-chat.db to ensure it stays untouched.
	dbDir := filepath.Join(tmpLocal, "AgentChat")
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		t.Fatalf("mkdir dbDir: %v", err)
	}
	dbPath := filepath.Join(dbDir, "agent-chat.db")
	dbSentinel := []byte("sqlite-sentinel-payload")
	if err := os.WriteFile(dbPath, dbSentinel, 0o600); err != nil {
		t.Fatalf("write db sentinel: %v", err)
	}

	root, err := InstallRoot()
	if err != nil {
		t.Fatalf("InstallRoot: %v", err)
	}
	bundle1Dir := t.TempDir()
	exe1 := buildStubCLI(t, bundle1Dir, "v1-stub")
	if err := os.WriteFile(filepath.Join(bundle1Dir, "LICENSE"), []byte("lic-v1"), 0o600); err != nil {
		t.Fatalf("write lic-v1: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundle1Dir, "NOTICE"), []byte("not-v1"), 0o600); err != nil {
		t.Fatalf("write not-v1: %v", err)
	}

	bundle2Dir := t.TempDir()
	exe2 := buildStubCLI(t, bundle2Dir, "v2-stub")
	if err := os.WriteFile(filepath.Join(bundle2Dir, "LICENSE"), []byte("lic-v2"), 0o600); err != nil {
		t.Fatalf("write lic-v2: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundle2Dir, "NOTICE"), []byte("not-v2"), 0o600); err != nil {
		t.Fatalf("write not-v2: %v", err)
	}

	// Stage and activate v1.
	res1, err := installWithPaths(tmpHome, root, exe1, InstallOptions{Clients: "none"})
	if err != nil {
		t.Fatalf("install v1: %v", err)
	}
	active, prev := selectedInRoot(root)
	if active != res1.VersionID || prev != "" {
		t.Fatalf("after v1: active=%q prev=%q, want %q / empty", active, prev, res1.VersionID)
	}
	launcher := filepath.Join(root, programName())
	if !strings.EqualFold(res1.BinaryPath, launcher) {
		t.Fatalf("v1 BinaryPath = %q, want %q", res1.BinaryPath, launcher)
	}
	for _, name := range []string{programName(), "LICENSE", "NOTICE"} {
		if _, err := os.Stat(filepath.Join(root, "versions", res1.VersionID, name)); err != nil {
			t.Fatalf("missing staged file %s: %v", name, err)
		}
	}

	// Dispatch through launcher invokes active v1 and preserves child exit code.
	var out bytes.Buffer
	handled, err := dispatchInstalled(launcher, root, []string{"version"}, strings.NewReader(""), &out, &out)
	if !handled || err != nil || !strings.Contains(out.String(), "agent-chat v1-stub") {
		t.Fatalf("dispatch v1: handled=%v err=%v out=%q", handled, err, out.String())
	}
	handled, err = dispatchInstalled(launcher, root, []string{"exit-code", "2"}, strings.NewReader(""), &out, &out)
	var exitErr *exec.ExitError
	if !handled || !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("dispatch exit-code 2: handled=%v err=%v", handled, err)
	}

	// Stage and activate v2; launcher remains intact while dispatch routes to v2.
	launcherBefore, err := os.ReadFile(launcher)
	if err != nil {
		t.Fatalf("read launcher before v2: %v", err)
	}
	res2, err := installWithPaths(tmpHome, root, exe2, InstallOptions{Clients: "none"})
	if err != nil {
		t.Fatalf("install v2: %v", err)
	}
	active, prev = selectedInRoot(root)
	if active != res2.VersionID || prev != res1.VersionID {
		t.Fatalf("after v2: active=%q prev=%q, want %q / %q", active, prev, res2.VersionID, res1.VersionID)
	}
	launcherAfter, err := os.ReadFile(launcher)
	if err != nil || !bytes.Equal(launcherBefore, launcherAfter) {
		t.Fatalf("expected working launcher to remain untouched during upgrade")
	}
	out.Reset()
	handled, err = dispatchInstalled(launcher, root, []string{"version"}, strings.NewReader(""), &out, &out)
	if !handled || err != nil || !strings.Contains(out.String(), "agent-chat v2-stub") {
		t.Fatalf("dispatch v2: handled=%v err=%v out=%q", handled, err, out.String())
	}

	// Rollback swaps back to v1, and a second rollback swaps back to v2.
	rb1, err := rollbackInRoot(root)
	if err != nil {
		t.Fatalf("rollback 1: %v", err)
	}
	if rb1.VersionID != res1.VersionID {
		t.Fatalf("rollback 1 version = %q, want %q", rb1.VersionID, res1.VersionID)
	}
	active, prev = selectedInRoot(root)
	if active != res1.VersionID || prev != res2.VersionID {
		t.Fatalf("after rollback 1: active=%q prev=%q, want %q / %q", active, prev, res1.VersionID, res2.VersionID)
	}
	out.Reset()
	handled, err = dispatchInstalled(launcher, root, []string{"version"}, strings.NewReader(""), &out, &out)
	if !handled || err != nil || !strings.Contains(out.String(), "agent-chat v1-stub") {
		t.Fatalf("dispatch after rollback 1: handled=%v err=%v out=%q", handled, err, out.String())
	}

	rb2, err := rollbackInRoot(root)
	if err != nil {
		t.Fatalf("rollback 2: %v", err)
	}
	if rb2.VersionID != res2.VersionID {
		t.Fatalf("rollback 2 version = %q, want %q", rb2.VersionID, res2.VersionID)
	}

	// VerifyInstalled passes on intact v2 and fails if LICENSE is tampered with.
	if err := VerifyInstalled(root, res2.VersionID); err != nil {
		t.Fatalf("VerifyInstalled(intact): %v", err)
	}
	licPath := filepath.Join(root, "versions", res2.VersionID, "LICENSE")
	if err := os.WriteFile(licPath, []byte("tampered"), 0o600); err != nil {
		t.Fatalf("tamper LICENSE: %v", err)
	}
	if err := VerifyInstalled(root, res2.VersionID); err == nil {
		t.Fatalf("expected VerifyInstalled to fail on tampered LICENSE")
	}
	// Re-staging repairs the tampered file and cleans stray files.
	stray := filepath.Join(root, "versions", res2.VersionID, "LICENSE")
	if repairedID, err := stageVersion(root, exe2); err != nil || repairedID != res2.VersionID {
		t.Fatalf("repair stageVersion: id=%q err=%v", repairedID, err)
	}
	if got, err := os.ReadFile(stray); err != nil || string(got) != "lic-v2" {
		t.Fatalf("expected LICENSE repaired to lic-v2, got %q err=%v", string(got), err)
	}

	// DB sentinel remains completely untouched.
	gotDB, err := os.ReadFile(dbPath)
	if err != nil || !bytes.Equal(gotDB, dbSentinel) {
		t.Fatalf("expected DB sentinel untouched, got %q err=%v", string(gotDB), err)
	}
}

func TestUpdateLegacyBinWritableAndLockedWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows legacy binary transition test")
	}
	tmpHome := t.TempDir()
	tmpRoot := filepath.Join(t.TempDir(), "Programs", "AgentChat")
	legacyDir := filepath.Join(tmpHome, ".local", "bin")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatalf("mkdir legacyDir: %v", err)
	}

	oldExe := buildStubCLI(t, legacyDir, "legacy-old")
	newDir := t.TempDir()
	newExe := buildStubCLI(t, newDir, "legacy-new")
	newBytes, err := os.ReadFile(newExe)
	if err != nil {
		t.Fatalf("read newExe: %v", err)
	}
	launcher := filepath.Join(tmpRoot, programName())

	if warn := updateLegacyBin(tmpHome, newExe, launcher); warn != "" {
		t.Fatalf("expected writable legacy update without warning, got %q", warn)
	}
	gotBytes, err := os.ReadFile(oldExe)
	if err != nil || !bytes.Equal(gotBytes, newBytes) {
		t.Fatalf("expected legacy binary updated to newExe bytes")
	}

	// Updating when already identical is a no-op with no warning.
	if warn := updateLegacyBin(tmpHome, newExe, launcher); warn != "" {
		t.Fatalf("expected identical legacy binary no-op, got %q", warn)
	}

	// Running legacy exe locks it on Windows; updateLegacyBin warns instead of failing install.
	cmd := exec.Command(oldExe, "sleep")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start locking legacy stub: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	time.Sleep(150 * time.Millisecond)

	otherDir := t.TempDir()
	otherExe := buildStubCLI(t, otherDir, "legacy-other")
	warn := updateLegacyBin(tmpHome, otherExe, launcher)
	if warn == "" {
		t.Log("legacy rename succeeded while running on this filesystem; continuing")
	}
}

func TestRestoreAndVerifyInstalled(t *testing.T) {
	root := t.TempDir()
	buildInstalled := func(label string) string {
		t.Helper()
		tmp := t.TempDir()
		exe := buildStubCLI(t, tmp, label)
		id, err := BundleID(exe)
		if err != nil {
			t.Fatalf("BundleID(%s): %v", label, err)
		}
		dest := filepath.Join(root, "versions", id)
		if err := os.MkdirAll(dest, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dest, err)
		}
		data, err := os.ReadFile(exe)
		if err != nil {
			t.Fatalf("read stub: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dest, programName()), data, 0o700); err != nil {
			t.Fatalf("write installed stub: %v", err)
		}
		return id
	}

	idA := buildInstalled("1.0")
	idB := buildInstalled("2.0")

	if err := VerifyInstalled(root, idA); err != nil {
		t.Fatalf("VerifyInstalled(idA) failed: %v", err)
	}
	if err := VerifyInstalled(root, "not-hex"); err == nil {
		t.Fatalf("expected VerifyInstalled to reject invalid pointer")
	}

	if err := restoreInRoot(root, idB, idA); err != nil {
		t.Fatalf("restoreInRoot(idB, idA): %v", err)
	}
	active, previous := selectedInRoot(root)
	if active != idB || previous != idA {
		t.Fatalf("after restore got active=%s previous=%s, want %s / %s", active, previous, idB, idA)
	}

	if err := restoreInRoot(root, idA, strings.Repeat("f", 64)); err != nil {
		t.Fatalf("restoreInRoot fallback: %v", err)
	}
	active, previous = selectedInRoot(root)
	if active != idA || previous != idA {
		t.Fatalf("after fallback restore got active=%s previous=%s, want %s / %s", active, previous, idA, idA)
	}

	if err := os.WriteFile(filepath.Join(root, "versions", idB, programName()), []byte("corrupt"), 0o700); err != nil {
		t.Fatalf("corrupt idB: %v", err)
	}
	if err := VerifyInstalled(root, idB); err == nil {
		t.Fatalf("expected VerifyInstalled to fail on tampered binary")
	}
	if err := restoreInRoot(root, idB, idA); err == nil {
		t.Fatalf("expected restoreInRoot to fail on tampered active binary")
	}
}
