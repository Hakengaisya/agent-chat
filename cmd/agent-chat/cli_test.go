package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/agent-chat/agent-chat/internal/api"
	"github.com/agent-chat/agent-chat/internal/hub"
	"github.com/agent-chat/agent-chat/internal/installer"
	"github.com/agent-chat/agent-chat/internal/mcpserver"
	"github.com/agent-chat/agent-chat/internal/profile"
	"github.com/agent-chat/agent-chat/internal/store"
)

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	outPath := filepath.Join(t.TempDir(), "stderr.txt")
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatalf("create temp stderr file: %v", err)
	}
	orig := os.Stderr
	os.Stderr = f
	fn()
	os.Stderr = orig
	_ = f.Close()

	b, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}
	return string(b)
}

func TestProfileUpdateRepo(t *testing.T) {
	if profile.Current.UpdateRepo != "Hakengaisya/agent-chat" {
		t.Fatalf("UpdateRepo = %q, want Hakengaisya/agent-chat", profile.Current.UpdateRepo)
	}
}

func TestRunAskRankingValidation(t *testing.T) {
	cases := [][]string{
		{"--ranking", "--question", "Order"},
		{"--ranking", "--question", "Order", "--option", "Only one"},
		{"--ranking", "--multi", "--question", "Order", "--option", "A", "--option", "B"},
		{"--ranking", "--approval", "--question", "Order", "--option", "A", "--option", "B"},
		{"--ranking", "--open", "--question", "Order", "--option", "A", "--option", "B"},
	}
	for _, args := range cases {
		if err := runAsk(args); err == nil {
			t.Fatalf("expected runAsk(%v) to fail", args)
		}
	}
}

func TestRunVersionPlainAndJSON(t *testing.T) {
	plain := captureStdout(t, func() error { return runVersion(nil) })
	wantPlain := profile.Current.CLIName + " " + appVersion + " (" + runtime.GOOS + "/" + runtime.GOARCH + ")\n"
	if plain != wantPlain {
		t.Fatalf("plain version = %q, want %q", plain, wantPlain)
	}

	raw := captureStdout(t, func() error { return runVersion([]string{"--json"}) })
	var b installer.Build
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatalf("decode version --json: %v\nraw=%s", err, raw)
	}
	if b.Version != appVersion {
		t.Fatalf("version --json version = %q, want %q", b.Version, appVersion)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	wantID, err := installer.BundleID(exe)
	if err != nil {
		t.Fatalf("BundleID: %v", err)
	}
	if len(b.BuildID) != 64 || b.BuildID != wantID {
		t.Fatalf("version --json build_id = %q, want %q", b.BuildID, wantID)
	}
	for _, key := range []string{`"version"`, `"build_id"`, `"commit"`, `"built_at"`} {
		if !strings.Contains(raw, key) {
			t.Fatalf("version --json missing key %s: %s", key, raw)
		}
	}
}

func TestRunInstallDryRun(t *testing.T) {
	tmpHome := t.TempDir()
	tmpLocal := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("LOCALAPPDATA", tmpLocal)
	t.Setenv("PATH", t.TempDir())

	raw := captureStdout(t, func() error {
		return runInstall([]string{"--clients", "agy,claude", "--dry-run"})
	})
	var res installer.InstallResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("decode install --dry-run: %v\nraw=%s", err, raw)
	}
	if !res.DryRun || len(res.VersionID) != 64 {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	if entries, err := os.ReadDir(tmpHome); err != nil || len(entries) != 0 {
		t.Fatalf("install --dry-run mutated HOME: %v %v", entries, err)
	}
	if entries, err := os.ReadDir(tmpLocal); err != nil || len(entries) != 0 {
		t.Fatalf("install --dry-run mutated LOCALAPPDATA: %v %v", entries, err)
	}
	if err := runInstall([]string{"--clients", "bogus", "--dry-run"}); err == nil {
		t.Fatalf("expected invalid --clients to fail")
	}
}

func TestRunRoomsDelete(t *testing.T) {
	var deleted []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || !strings.HasPrefix(r.URL.Path, "/api/v1/rooms/") {
			http.NotFound(w, r)
			return
		}
		deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/api/v1/rooms/"))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	// Refusals never hit the server.
	for _, args := range [][]string{
		{"delete", "--hub", ts.URL, "--yes"},
		{"delete", "--hub", ts.URL, "--slug", "general", "--yes"},
		{"delete", "--hub", ts.URL, "--room", "GENERAL", "--yes"},
		{"delete", "--hub", ts.URL, "general", "--yes"},
		{"delete", "--hub", ts.URL, "--slug", "scratch"},
	} {
		if err := runRooms(args); err == nil {
			t.Fatalf("expected runRooms(%v) to fail", args)
		}
	}
	if len(deleted) != 0 {
		t.Fatalf("unexpected server DELETE calls on rejected invocations: %v", deleted)
	}

	// Accepted forms: --slug, --room, positional before flags, positional after flags.
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"delete", "--hub", ts.URL, "--slug", "alpha", "--yes"}, "alpha"},
		{[]string{"delete", "--hub", ts.URL, "--room", "beta", "--yes"}, "beta"},
		{[]string{"delete", "gamma", "--hub", ts.URL, "--yes", "--json"}, "gamma"},
		{[]string{"delete", "--hub", ts.URL, "--yes", "--json", "delta"}, "delta"},
	}
	for _, tc := range cases {
		out := captureStdout(t, func() error { return runRooms(tc.args) })
		if strings.Contains(strings.Join(tc.args, " "), "--json") {
			var parsed map[string]any
			if err := json.Unmarshal([]byte(out), &parsed); err != nil {
				t.Fatalf("decode delete --json for %v: %v (out=%q)", tc.args, err, out)
			}
			if parsed["deleted"] != true || parsed["room"] != tc.want {
				t.Fatalf("unexpected delete --json payload: %v", parsed)
			}
		} else if !strings.Contains(out, "#"+tc.want) {
			t.Fatalf("expected plain output to mention #%s, got %q", tc.want, out)
		}
	}
	if strings.Join(deleted, ",") != "alpha,beta,gamma,delta" {
		t.Fatalf("deleted slugs = %v, want [alpha beta gamma delta]", deleted)
	}
}

func TestHealthzAndMetaExposeBuildFields(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	svc := hub.NewService(st)
	mcp := mcpserver.NewServer(svc)
	router := api.NewRouter(svc, mcp, api.ServerMeta{
		Version: "test",
		Addr:    "127.0.0.1:0",
		DBPath:  dbPath,
	}, api.SecurityConfig{})
	ts := httptest.NewServer(router)
	defer ts.Close()

	for _, path := range []string{"/healthz", "/api/v1/meta"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		var body map[string]any
		err = json.NewDecoder(resp.Body).Decode(&body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", path, resp.StatusCode)
		}
		for _, field := range []string{"build_id", "commit"} {
			if _, ok := body[field]; !ok {
				t.Fatalf("%s missing field %q: %v", path, field, body)
			}
		}
	}
}

func TestPrintUsageIncludesNewCommands(t *testing.T) {
	usage := captureStderr(t, printUsage)
	for _, needle := range []string{
		"--clients agy,claude,codex,omp,cursor|all|installed|none",
		"--dry-run",
		"rollback",
		"delete",
		"version    [--json]",
	} {
		if !strings.Contains(usage, needle) {
			t.Fatalf("printUsage() missing %q:\n%s", needle, usage)
		}
	}
}

func TestRestartArgsStripsOpen(t *testing.T) {
	got := restartArgs([]string{"--open", "--addr", "127.0.0.1:47291", "-open", "--open=true", "-open=false", "--db", "test.db"})
	want := `["--addr","127.0.0.1:47291","--db","test.db"]`
	b, _ := json.Marshal(got)
	if string(b) != want {
		t.Fatalf("restartArgs = %s, want %s", string(b), want)
	}
}
