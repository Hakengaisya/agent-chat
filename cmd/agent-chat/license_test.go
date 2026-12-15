package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentchat "github.com/agent-chat/agent-chat"
)

const expectedGPLv3SHA256 = "3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986"

func captureStdout(t *testing.T, fn func() error) string {
	t.Helper()
	outPath := filepath.Join(t.TempDir(), "stdout.txt")
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatalf("create temp stdout file: %v", err)
	}
	orig := os.Stdout
	os.Stdout = f
	runErr := fn()
	os.Stdout = orig
	_ = f.Close()

	if runErr != nil {
		t.Fatalf("runLicense returned error: %v", runErr)
	}
	outBytes, readErr := os.ReadFile(outPath)
	if readErr != nil {
		t.Fatalf("read captured stdout: %v", readErr)
	}
	return string(outBytes)
}

func TestEmbeddedLicenseAndNoticeTexts(t *testing.T) {
	sum := sha256.Sum256([]byte(agentchat.LicenseText))
	if got := hex.EncodeToString(sum[:]); got != expectedGPLv3SHA256 {
		t.Fatalf("embedded LICENSE sha256 = %s, want %s (unmodified GPL-3.0)", got, expectedGPLv3SHA256)
	}
	if !strings.Contains(agentchat.NoticeText, "SPDX-License-Identifier: GPL-3.0-only") {
		t.Fatalf("embedded NOTICE missing GPL-3.0-only identifier")
	}
	if !strings.Contains(agentchat.NoticeText, "Copyright (c) 2026 brkDOTstl, Haku0002, and AgentChat Contributors") {
		t.Fatalf("embedded NOTICE missing current brkDOTstl, Haku0002, and AgentChat Contributors copyright")
	}
	if !strings.Contains(agentchat.NoticeText, "Copyright (c) 2026 AgentChat Contributors") {
		t.Fatalf("embedded NOTICE missing preserved earlier MIT AgentChat Contributors copyright")
	}
	if !strings.Contains(agentchat.NoticeText, "MIT License") ||
		!strings.Contains(agentchat.NoticeText, "THE SOFTWARE IS PROVIDED \"AS IS\", WITHOUT WARRANTY OF ANY KIND") {
		t.Fatalf("embedded NOTICE missing verbatim MIT grant text")
	}
}

func TestRunLicenseFlags(t *testing.T) {
	both := captureStdout(t, func() error { return runLicense(nil) })
	if !strings.Contains(both, "GNU GENERAL PUBLIC LICENSE") || !strings.Contains(both, "MIT License") {
		t.Fatalf("default `license` output must contain both NOTICE and LICENSE")
	}

	noticeOnly := captureStdout(t, func() error { return runLicense([]string{"--notice"}) })
	if !strings.Contains(noticeOnly, "Earlier AgentChat releases (MIT)") || strings.Contains(noticeOnly, "END OF TERMS AND CONDITIONS") {
		t.Fatalf("`license --notice` output unexpected: %d bytes", len(noticeOnly))
	}

	licenseOnly := captureStdout(t, func() error { return runLicense([]string{"--license"}) })
	if !strings.Contains(licenseOnly, "END OF TERMS AND CONDITIONS") || strings.Contains(licenseOnly, "Earlier AgentChat releases (MIT)") {
		t.Fatalf("`license --license` output unexpected: %d bytes", len(licenseOnly))
	}
}
