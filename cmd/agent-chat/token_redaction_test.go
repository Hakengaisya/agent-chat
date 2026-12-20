package main

import (
	"bytes"
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	dummyPrimaryToken = "dummy-primary-token-9f31a7c2"
	dummyLegacyToken  = "dummy-legacy-token-4b82e5d1"
)

func sanitizedDummyTokenEnv(primary, legacy string) []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "AGENTCHAT_") ||
			strings.HasPrefix(upper, "AGENTROOM_") ||
			strings.HasPrefix(upper, "HAKENGAISYA_") {
			continue
		}
		env = append(env, entry)
	}
	if primary != "" {
		env = append(env, "AGENTCHAT_TOKEN="+primary)
	}
	if legacy != "" {
		env = append(env, "AGENTROOM_TOKEN="+legacy)
	}
	return env
}

func buildTestCLI(t *testing.T) string {
	t.Helper()
	name := "agent-chat-test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-o", exe, ".")
	cmd.Env = sanitizedDummyTokenEnv("", "")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build test cli: %v\n%s", err, string(out))
	}
	return exe
}

func TestResolveTokenFlagPreservesEnvAndExplicitOverrides(t *testing.T) {
	newFS := func() (*flag.FlagSet, *string) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(&bytes.Buffer{})
		tok := fs.String("token", "", "Bearer token")
		return fs, tok
	}

	t.Setenv("AGENTCHAT_TOKEN", "  "+dummyPrimaryToken+"  ")
	t.Setenv("AGENTROOM_TOKEN", dummyLegacyToken)

	// Omitted --token reads primary env var (trimmed) while keeping flag DefValue empty.
	fs, tok := newFS()
	if f := fs.Lookup("token"); f == nil || f.DefValue != "" {
		t.Fatalf("expected empty token flag DefValue, got %+v", f)
	}
	if err := parseTokenFlags(fs, nil, tok); err != nil {
		t.Fatalf("parse omitted: %v", err)
	}
	if *tok != dummyPrimaryToken {
		t.Fatalf("expected primary env token fallback")
	}

	// Explicit --token overrides env vars.
	fs, tok = newFS()
	if err := parseTokenFlags(fs, []string{"--token", "explicit-dummy"}, tok); err != nil {
		t.Fatalf("parse explicit: %v", err)
	}
	if *tok != "explicit-dummy" {
		t.Fatalf("expected explicit token override")
	}

	// Explicit empty --token clears env fallback.
	fs, tok = newFS()
	if err := parseTokenFlags(fs, []string{"--token", ""}, tok); err != nil {
		t.Fatalf("parse explicit empty: %v", err)
	}
	if *tok != "" {
		t.Fatalf("expected explicit empty token to override env fallback")
	}

	// Legacy env var applies when primary is absent.
	t.Setenv("AGENTCHAT_TOKEN", "")
	fs, tok = newFS()
	if err := parseTokenFlags(fs, nil, tok); err != nil {
		t.Fatalf("parse legacy: %v", err)
	}
	if *tok != dummyLegacyToken {
		t.Fatalf("expected legacy env token fallback")
	}
}

func TestCLICommandsNeverLeakEnvTokenInHelpOrErrors(t *testing.T) {
	exe := buildTestCLI(t)
	env := sanitizedDummyTokenEnv(dummyPrimaryToken, dummyLegacyToken)

	commands := [][]string{
		{"serve"},
		{"mcp-stdio"},
		{"rooms"},
		{"rooms", "list"},
		{"rooms", "create"},
		{"rooms", "delete"},
		{"join"},
		{"wake"},
		{"set-status"},
		{"invite"},
		{"send"},
		{"ask"},
		{"wait"},
		{"listen"},
		{"read"},
		{"search"},
		{"who"},
		{"gc-attachments"},
	}

	type checkCase struct {
		name string
		args []string
	}
	var cases []checkCase
	cases = append(cases, checkCase{name: "top-help", args: []string{"--help"}})
	cases = append(cases, checkCase{name: "unknown-cmd", args: []string{"no-such-command"}})
	for _, base := range commands {
		label := strings.Join(base, " ")
		cases = append(cases,
			checkCase{name: label + " -h", args: append(append([]string(nil), base...), "-h")},
			checkCase{name: label + " --no-such-flag", args: append(append([]string(nil), base...), "--no-such-flag")},
		)
	}
	for _, name := range []string{"wait", "listen", "ask"} {
		cases = append(cases, checkCase{
			name: name + " --timeout invalid",
			args: []string{name, "--timeout", "invalid"},
		})
	}

	for _, tc := range cases {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, exe, tc.args...)
		cmd.Env = env
		out, _ := cmd.CombinedOutput()
		cancel()
		if bytes.Contains(out, []byte(dummyPrimaryToken)) {
			t.Errorf("%s leaked primary dummy env token in CLI output", tc.name)
		}
		if bytes.Contains(out, []byte(dummyLegacyToken)) {
			t.Errorf("%s leaked legacy dummy env token in CLI output", tc.name)
		}
	}
}

func TestCLICommandsStillAuthenticateWithEnvToken(t *testing.T) {
	exe := buildTestCLI(t)

	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"room":{"slug":"general"},"members":[]}`))
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "who", "--hub", ts.URL, "--room", "general")
	cmd.Env = sanitizedDummyTokenEnv(dummyPrimaryToken, dummyLegacyToken)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("who failed: %v\noutputLen=%d", err, len(out))
	}
	if gotAuth != "Bearer "+dummyPrimaryToken {
		t.Fatalf("expected Authorization Bearer primary dummy token, got header present=%v", gotAuth != "")
	}
}
