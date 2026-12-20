package installer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/agent-chat/agent-chat/internal/profile"
)

func TestGroupchatDocsCodexDesktopForegroundWatch(t *testing.T) {
	cliCmdPrefix := profile.Current.CLIName + " wait --room <slug> --member-id <id> --as <name> --after-seq <latest_seq> --only-wake --until-wake --timeout 60"

	docs := []struct {
		name string
		text string
	}{
		{name: "skill_default", text: groupchatSkillDoc(false)},
		{name: "skill_cursor", text: groupchatSkillDoc(true)},
		{name: "command", text: groupchatCommandDoc()},
	}

	required := []string{
		"OMP watch duty",
		"Antigravity Desktop/IDE watch duty",
		"two separate wakes",
		"Codex Desktop",
		"Scope boundary",
		"outside room/watch duty",
		"exec_command",
		"yield_time_ms=30000",
		"write_stdin",
		"yield_time_ms=55000",
		"wait_for_messages(after_seq=latest_seq, timeout_sec=30)",
		cliCmdPrefix,
		"停下",
		"下班",
		"结束值守",
		"先下线",
		`status="offline"`,
	}

	for _, doc := range docs {
		t.Run(doc.name, func(t *testing.T) {
			if strings.Contains(doc.text, "Codex CLI / Codex Desktop") {
				t.Fatalf("found contradictory Codex Desktop auto_wake grouping in %s", doc.name)
			}
			for _, want := range required {
				if !strings.Contains(doc.text, want) {
					t.Fatalf("expected %s to contain %q", doc.name, want)
				}
			}
		})
	}

	if !strings.Contains(docs[1].text, "disable-model-invocation: false") {
		t.Fatalf("expected cursor skill doc to include disable-model-invocation flag")
	}
}

func TestBuildSkillBodyProfileSubstitution(t *testing.T) {
	orig := profile.Current
	t.Cleanup(func() {
		profile.Current = orig
	})

	profile.Current = profile.Profile{
		AppName:       "CustomChat",
		SkillName:     "custom-room",
		CLIName:       "custom-cli",
		DefaultHubURL: "http://127.0.0.1:49999",
	}

	body := buildSkillBody()
	skillDoc := groupchatSkillDoc(false)
	cmdDoc := groupchatCommandDoc()

	for _, want := range []string{
		"# /custom-room — Open or Join an CustomChat Live Group Discussion",
		"http://127.0.0.1:49999",
		"`custom-cli wait --room <slug> --member-id <id> --as <name> --after-seq <latest_seq> --only-wake --until-wake --timeout 60`",
		"`custom-cli set-status --room <slug> --member-id <id> --status offline`",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected substituted body to contain %q", want)
		}
	}

	if !strings.Contains(skillDoc, "name: custom-room") || !strings.Contains(skillDoc, "Open or join an CustomChat multi-agent live group discussion room") {
		t.Fatalf("unexpected skill doc frontmatter: %s", skillDoc)
	}
	if !strings.Contains(cmdDoc, "Open or join an CustomChat multi-agent live group discussion room") {
		t.Fatalf("unexpected command doc frontmatter: %s", cmdDoc)
	}
}

func TestInstallDryRunAndValidation(t *testing.T) {
	tmpHome := t.TempDir()
	tmpLocal := t.TempDir()
	emptyPath := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("LOCALAPPDATA", tmpLocal)
	t.Setenv("CODEX_HOME", filepath.Join(tmpHome, ".codex"))
	t.Setenv("PATH", emptyPath)

	bundleDir := t.TempDir()
	exe := filepath.Join(bundleDir, programName())
	if err := os.WriteFile(exe, []byte("dry-run-binary"), 0o700); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	wantID, err := BundleID(exe)
	if err != nil {
		t.Fatalf("BundleID: %v", err)
	}

	res, err := Install(exe, InstallOptions{Clients: "agy, omp, agy", DryRun: true})
	if err != nil {
		t.Fatalf("Install dry-run: %v", err)
	}
	if !res.DryRun || res.VersionID != wantID {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	if !slices.Equal(res.Configured, []string{"agy", "omp"}) {
		t.Fatalf("dry-run Configured = %#v, want [agy omp]", res.Configured)
	}
	if entries, err := os.ReadDir(tmpHome); err != nil || len(entries) != 0 {
		t.Fatalf("dry-run mutated HOME: entries=%v err=%v", entries, err)
	}
	if entries, err := os.ReadDir(tmpLocal); err != nil || len(entries) != 0 {
		t.Fatalf("dry-run mutated LOCALAPPDATA: entries=%v err=%v", entries, err)
	}

	if _, err := Install(exe, InstallOptions{Clients: "invalid", DryRun: true}); err == nil {
		t.Fatalf("expected invalid client selection to fail")
	}
	if _, err := Install(filepath.Join(bundleDir, "missing.exe"), InstallOptions{Clients: "none", DryRun: true}); err == nil {
		t.Fatalf("expected missing executable to fail dry-run")
	}
}

func TestCodexHasServer(t *testing.T) {
	cases := []struct {
		name string
		toml string
		want bool
	}{
		{"standard table", "[mcp_servers.agent-chat]\ncommand = \"x\"\n", true},
		{"quoted table", "[mcp_servers.\"agent-chat\"] # inline comment\ncommand = \"x\"\n", true},
		{"inline key under table", "[mcp_servers]\nagent-chat = { command = \"x\" }\n", true},
		{"commented out", "# [mcp_servers.agent-chat]\n", false},
		{"prefix collision", "[mcp_servers.agent-chat-dev]\ncommand = \"x\"\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := codexHasServer([]byte(tc.toml), "agent-chat"); got != tc.want {
				t.Fatalf("codexHasServer() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInstallClientsSelectionAndStableEntry(t *testing.T) {
	bundleDir := t.TempDir()
	exe := buildStubCLI(t, bundleDir, "install-test")

	tmpHome := t.TempDir()
	tmpLocal := t.TempDir()
	tmpCodex := filepath.Join(tmpHome, "custom-codex")
	emptyPath := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("LOCALAPPDATA", tmpLocal)
	t.Setenv("CODEX_HOME", tmpCodex)
	t.Setenv("PATH", emptyPath)

	// Clients: "none" installs binary only and leaves client configs absent.
	resNone, err := Install(exe, InstallOptions{Clients: "none"})
	if err != nil {
		t.Fatalf("Install none: %v", err)
	}
	if len(resNone.Configured) != 0 || len(resNone.Commands) != 0 {
		t.Fatalf("expected no clients configured for none, got %+v", resNone)
	}
	root, err := InstallRoot()
	if err != nil {
		t.Fatalf("InstallRoot: %v", err)
	}
	wantBin := filepath.Join(root, programName())
	if !strings.EqualFold(resNone.BinaryPath, wantBin) {
		t.Fatalf("BinaryPath = %q, want %q", resNone.BinaryPath, wantBin)
	}

	// Clients: "agy,omp" configures only agy and omp using StableEntry command path.
	if _, err := Install(exe, InstallOptions{Clients: "agy,omp"}); err != nil {
		t.Fatalf("Install agy,omp: %v", err)
	}
	for _, cfg := range []string{
		filepath.Join(tmpHome, ".gemini", "config", "mcp_config.json"),
		filepath.Join(tmpHome, ".omp", "agent", "mcp.json"),
	} {
		raw, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatalf("read %s: %v", cfg, err)
		}
		var doc struct {
			Servers map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
				Timeout int      `json:"timeout"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("parse %s: %v", cfg, err)
		}
		entry, ok := doc.Servers["agent-chat"]
		if !ok {
			t.Fatalf("missing agent-chat entry in %s", cfg)
		}
		if !strings.EqualFold(entry.Command, wantBin) {
			t.Fatalf("%s command = %q, want stable entry %q", cfg, entry.Command, wantBin)
		}
		if runtime.GOOS == "windows" && strings.Contains(strings.ToLower(entry.Command), `\versions\`) {
			t.Fatalf("%s command must point to stable launcher, not versions/: %q", cfg, entry.Command)
		}
	}
	if _, err := os.Stat(filepath.Join(tmpHome, ".claude.json")); !os.IsNotExist(err) {
		t.Fatalf("claude config should not be created when only agy,omp were selected")
	}

	// Pre-register codex in custom CODEX_HOME and verify "installed" picks only agy, codex, omp.
	if err := os.MkdirAll(tmpCodex, 0o700); err != nil {
		t.Fatalf("mkdir CODEX_HOME: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpCodex, "config.toml"), []byte("[mcp_servers.agent-chat]\ncommand = \"old\"\n"), 0o600); err != nil {
		t.Fatalf("write codex config: %v", err)
	}
	resInstalled, err := Install(exe, InstallOptions{Clients: "installed"})
	if err != nil {
		t.Fatalf("Install installed: %v", err)
	}
	joined := strings.Join(resInstalled.Configured, " | ")
	if !strings.Contains(joined, "Antigravity") || !strings.Contains(joined, "OMP") {
		t.Fatalf("expected Antigravity and OMP in installed result, got %q", joined)
	}
	if strings.Contains(joined, "Claude") || strings.Contains(joined, "Cursor") {
		t.Fatalf("did not expect Claude or Cursor in installed result, got %q", joined)
	}
	if _, err := os.Stat(filepath.Join(tmpCodex, "skills", "groupchat", "SKILL.md")); err != nil {
		t.Fatalf("expected codex skill written under CODEX_HOME: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmpHome, ".claude.json")); !os.IsNotExist(err) {
		t.Fatalf("claude config should remain absent for installed")
	}

	// Explicit "cursor" creates Cursor config even when ~/.cursor didn't exist yet.
	if _, err := Install(exe, InstallOptions{Clients: "cursor"}); err != nil {
		t.Fatalf("Install cursor: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmpHome, ".cursor", "mcp.json")); err != nil {
		t.Fatalf("expected cursor mcp.json for explicit selection: %v", err)
	}

	// InstallAll delegates to Install(..., Clients: "all").
	if _, err := InstallAll(exe); err != nil {
		t.Fatalf("InstallAll: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmpHome, ".claude.json")); err != nil {
		t.Fatalf("expected claude config after InstallAll: %v", err)
	}
}
