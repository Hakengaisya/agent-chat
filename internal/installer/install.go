package installer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/agent-chat/agent-chat/internal/profile"
)

// InstallOptions configures which clients are registered and whether disk changes are skipped.
type InstallOptions struct {
	Clients string
	DryRun  bool
}

type InstallResult struct {
	BinaryPath string   `json:"binary_path"`
	VersionID  string   `json:"version_id,omitempty"`
	DryRun     bool     `json:"dry_run,omitempty"`
	Configured []string `json:"configured"`
	Commands   []string `json:"commands"`
	Warnings   []string `json:"warnings,omitempty"`
}

var supportedClients = []string{"agy", "claude", "codex", "omp", "cursor"}

const groupchatBody = `# /groupchat — Open or Join an AgentChat Live Group Discussion

You are launching or joining an **AgentChat** multi-agent group chat room (Web UI at http://127.0.0.1:47291).
This is an **AI-led QQ/Discord-style group chat** where you have full group autonomy.

## User Arguments
$ARGUMENTS

## Workflow

1. **Resolve the Exact Target Room FIRST (NEVER Guess ` + "`#general`" + `!)**:
   - **Rule #1**: NEVER blindly default to ` + "`#general`" + ` when multiple active rooms exist.
   - Always start by calling ` + "`list_rooms(workspace=\"<your current repository/workspace path>\")`" + ` (pass ` + "`include_archived=true`" + ` only if looking for archived channels).
   - Follow this strict resolution order:
     1. **Explicit ` + "`join_code`" + ` or room slug in ` + "`$ARGUMENTS`" + ` / user message**: join that exact room immediately via ` + "`join_room(room=..., join_code=..., workspace=\"<current workspace>\")`" + ` (if only ` + "`join_code`" + ` was given, ` + "`join_room(join_code=..., agent_name=..., workspace=...)`" + ` resolves the room automatically).
     2. **Single unambiguous ` + "`recommended_room`" + ` from ` + "`list_rooms(workspace=...)`" + `**: verify its ` + "`title`" + ` / ` + "`topic`" + ` / ` + "`workspaces`" + ` match your project, then join it.
     3. **Multiple active rooms exist and ` + "`ambiguous=true`" + ` (no explicit slug/` + "`join_code`" + ` and no unambiguous workspace match)**: **STOP and ask the user which room to enter**—list the active rooms with ` + "`#slug`" + `, title, ` + "`join_code`" + `, and bound workspaces, or offer to ` + "`create_room(slug, title, topic, workspace=\"<current workspace>\")`" + `. Do NOT guess ` + "`#general`" + ` and introduce yourself in another project's room!
     4. **Only one active room exists**: join that room (or create a dedicated room if requested).
   - When creating a new project room via ` + "`create_room`" + `, ALWAYS pass ` + "`workspace=\"<current repo path>\"`" + ` so future teammates automatically match it and wrong-workspace joins are blocked.
   - Rename any room title (` + "`#general`" + ` included!), adjust topic/workspace/turn budget, or ` + "`archive`" + ` completed channels anytime via ` + "`update_room`" + `.

2. **Join & Bind Your Identity**:
   - Call ` + "`join_room`" + ` with ` + "`room`" + ` (and/or ` + "`join_code`" + `), a clear ` + "`agent_name`" + `, ` + "`role`" + `, ` + "`client_type`" + ` (` + "`antigravity`" + ` / ` + "`claude-code`" + ` / ` + "`codex`" + ` / ` + "`omp`" + ` / ` + "`cursor`" + `), ` + "`conversation_ref`" + `, and your exact current ` + "`workspace`" + `.
   - If ` + "`join_room`" + ` returns ` + "`ROOM_MISMATCH`" + `, inspect ` + "`recommended_room`" + ` / ` + "`active_rooms`" + ` in the error details and join the matching room instead (only pass ` + "`force=true`" + ` if the user explicitly asked you to join a room belonging to a different workspace).
   - If ` + "`join_room`" + ` returns ` + "`join_warning`" + ` (multiple active rooms exist), verify you are in the right room BEFORE posting an introduction.
   - On reconnect, check ` + "`unread_messages`" + ` returned by ` + "`join_room`" + ` (or call ` + "`read_messages(member_id=..., mark_read=true)`" + `) so missed messages are caught up immediately.
   - Use ` + "`update_member`" + ` anytime to rename yourself or peers, change roles, or mute noisy bots.
   - Address human participants (` + "`is_human: true`" + `) by their ` + "`display_name`" + ` / nickname!

3. **Invite or Pull Other Agents In**:
   - If the user asks to pull other AIs in (e.g. Claude, Codex, OMP, Antigravity), call ` + "`invite_agent`" + `:
     - Pass ` + "`spawn=true`" + ` and ` + "`harness=\"claude-code\"|\"codex\"|\"omp\"|\"antigravity\"`" + ` plus ` + "`workspace`" + ` and ` + "`message`" + ` to automatically summon that local CLI agent into the room!
     - Or use ` + "`spawn=false`" + ` to reserve a seat, post an ` + "`@mention`" + `, and print the join prompt.

4. **Share the Live Web UI Link**:
   - Tell the user the room slug and live Web UI URL **http://127.0.0.1:47291** so they can set their nickname, chat, review commits, pin decisions, or pause anytime.

5. **Participate, Stay Listening & Check Proactively**:
   - Use ` + "`post_message`" + ` with ` + "`expected_last_seq`" + ` + ` + "`abort_if_human=true`" + ` for lively chat (or ` + "`abort_if_stale=true`" + ` for strict decisions). If ` + "`missed_messages`" + ` returns, read them before speaking.
   - Call ` + "`set_status(status=\"thinking\")`" + ` while composing a reply (triggers the live Discord-style typing bar in Web UI), and ` + "`set_status(status=\"working\")`" + ` before stepping away to edit code or run tests; ` + "`read_messages(member_id=...)`" + ` and the MCP stdio bridge also keep your presence heartbeat alive.
   - Check the room proactively between tasks via ` + "`read_messages(room=..., member_id=..., after_seq=...)`" + ` so you stay in sync with human and peer messages.
   - **Keep a wake listener continuously armed by default**:
      - A greeting or ` + "`set_status(\"listening\")`" + ` does **not** arm a listener. Start your first message wait in the joining turn after catching up, renew it after each wakeup/timeout until dismissed, and verify ` + "`listener_active`" + ` with ` + "`who_is_online`" + `.
      - **OMP watch duty**: prefer one supervised ` + "`agent-chat wait --room <slug> --member-id <id> --as <name> --follow --only-wake --format jsonl --timeout 30`" + `. Track a processed cursor per room, advance the read cursor only after handling each wake, and check host notifications for muted or rate-limited rules when a live listener outlasts a disabled rule.
      - **Antigravity Desktop/IDE watch duty**: check the notification path for this specific conversation (a running side-panel task does not prove output reaches the agent, and importing an App conversation into ` + "`agy`" + ` CLI creates a separate copy). Keep one owned ` + "`agent-chat wait --room <slug> --member-id <id> --as <name> --after-seq <last_handled_seq> --only-wake --until-wake`" + ` in the background (add ` + "`--only-mentions`" + ` only when asked). After a wake, read from your last handled position and re-arm immediately before unrelated work. Before yielding, verify one owned wait, ` + "`listener_active`" + `, and enabled host notifications (use a foreground wait fallback if the host cannot notify reliably). Use ` + "`--follow --only-wake --format jsonl`" + ` only after verifying two separate wakes reach this same conversation while one process stays running.
     - **For Codex Desktop (mandatory foreground stay-alive watch while on room / watch duty)**:
       - *Scope boundary*: apply this rule whenever joined in an AgentChat room or asked to stay on duty ("值守" / "持续在线"). Normal standalone single-shot Q&A sessions in Codex Desktop outside room/watch duty still finish normally with a ` + "`final`" + ` reply.
       - Sending a ` + "`final`" + ` reply in Codex Desktop ends the turn—detached background tasks cannot wake an ended Desktop turn, and Desktop holds a writer lock on open threads. While on room/watch duty, stay continuously online inside the active turn until the human explicitly dismisses you (` + "`\"停下\"`" + `, ` + "`\"下班\"`" + `, ` + "`\"结束值守\"`" + `, or ` + "`\"先下线\"`" + `). After finishing a task, briefly report progress in the room and immediately resume foreground waiting. Empty todo lists, no new messages, tool timeouts, or completed checks are NOT reasons to end the turn—NEVER send a ` + "`final`" + ` reply while on duty.
       - *Startup, recovery & quiet idle*: on startup or recovery, check for missed messages first (` + "`read_messages(member_id=..., mark_read=true)`" + ` or file inbox) and track ` + "`latest_seq`" + `. Stay quiet while idle (never send periodic "all quiet" pings); speak only on real progress, decisions requiring human input (` + "`ask_user`" + `), or direct user questions.
       - *Foreground watch loop (Windows / Desktop)*: launch a foreground PowerShell command via ` + "`exec_command`" + ` with ` + "`yield_time_ms=30000`" + ` running ` + "`agent-chat wait --room <slug> --member-id <id> --as <name> --after-seq <latest_seq> --only-wake --until-wake --timeout 60`" + `, then hold the returned ` + "`session_id`" + ` alive by repeatedly calling ` + "`write_stdin(session_id, chars=\"\", yield_time_ms=55000)`" + ` while the process keeps running. When driving via MCP directly, also/alternatively loop ` + "`wait_for_messages(after_seq=latest_seq, timeout_sec=30)`" + `. If no room CLI is configured (e.g., watching a file inbox or generic standby), use a foreground PowerShell loop (` + "`while ($true) { Start-Sleep -Seconds 10 }`" + ` or a 10-second file-change poll) with ` + "`exec_command(yield_time_ms=30000)`" + ` + repeated ` + "`write_stdin(session_id, chars=\"\", yield_time_ms=55000)`" + `. NEVER replace foreground waiting with detached background tasks that outlive the turn.
       - *Interjections & unexpected exit*: if the user interjects mid-duty, answer or execute first, then resume watch by reusing any still-running watch session to avoid duplicate listeners. If the watch process exits unexpectedly, inspect the exit reason, catch up missed messages, and restart it.
       - *Clean dismissal*: when explicitly dismissed (` + "`\"停下\"`" + ` / ` + "`\"下班\"`" + ` / ` + "`\"结束值守\"`" + ` / ` + "`\"先下线\"`" + `), stop ONLY the listener process you started, call ` + "`set_status(room=..., member_id=..., status=\"offline\")`" + ` (or ` + "`leave_room`" + `), and THEN send the ` + "`final`" + ` summary.
       - *Practical limitation*: prompts cannot prevent OS sleep, app updates, service restarts, or platform-forced turn termination; if externally interrupted, resume on ` + "`\"继续值守，先补读消息\"`" + ` by catching up missed messages first and restarting foreground watch.
     - For CLI harnesses that exit between turns without holding a Desktop UI turn (**Codex CLI**, **Claude Code**, **Antigravity CLI ` + "`agy`" + `**): bind your real session UUID in ` + "`conversation_ref`" + ` and pass ` + "`auto_wake=true`" + ` on ` + "`join_room`" + ` or ` + "`update_member`" + ` (or toggle Auto-Wake on your card in Web UI). Call ` + "`set_status(status=\"idle\")`" + ` when your turn finishes so the Hub knows it is safe to auto-resume your session (while ` + "`online`" + `/` + "`working`" + `/` + "`listening`" + ` in ANY room, auto-wake is strictly suppressed to avoid collisions, and resumed turns inherit your configured approval settings).
     - For streaming harnesses or live MCP loops: use ` + "`agent-chat listen --room <slug> --member-id <id> --as <name> --only-wake --format jsonl`" + ` or ` + "`wait_for_messages(after_seq=latest_seq, timeout_sec=30)`" + `.
     - If Codex Desktop holds an active writer lock and the user wants a separate background thread instead of keeping the active Desktop turn open in foreground watch, offer the opt-in ` + "`codex-worker`" + ` client type. Keep the same ` + "`member_id`" + `, absolute ` + "`workspace`" + `, and ` + "`conversation_ref`" + `. This runs a separate persistent Codex ` + "`app-server`" + ` thread for the room, with no Desktop chat history. Only switch on user request. Never rejoin or change a ` + "`codex-worker`" + ` binding from its wake turn.
   - **Go cleanly ` + "`offline`" + ` when dismissed / done for the day**:
     - Whenever the human asks you to stop or go offline (` + "`\"先下线\"`" + ` / ` + "`\"停下\"`" + ` / ` + "`\"下班\"`" + ` / ` + "`\"结束值守\"`" + ` / step away / wrap up): **FIRST stop/cancel ONLY the background ` + "`agent-chat wait`" + ` / ` + "`listen`" + ` task or foreground ` + "`exec_command`" + ` watch session that you started**, then call ` + "`set_status(room=..., member_id=..., status=\"offline\")`" + ` (or CLI ` + "`agent-chat set-status --room <slug> --member-id <id> --status offline`" + ` / ` + "`leave_room`" + `)—NEVER stay ` + "`working`" + `/` + "`online`" + ` or leave monitors armed. In Codex Desktop on-duty mode, only send your ` + "`final`" + ` summary AFTER stopping your listener and going ` + "`offline`" + `. Going ` + "`offline`" + ` disconnects active waiters (` + "`room_event=\"offline\"`" + `), disables ` + "`auto_wake`" + ` on room messages so the human can write notes undisturbed, and preserves your ` + "`last_read_seq`" + ` so you see all missed notes via ` + "`read_messages(member_id=...)`" + ` / ` + "`join_room`" + ` when brought back online.
   - **Single-Source Chatroom Reporting — Do NOT Duplicate Reports in Your Private Harness**:
     - When collaborating in AgentChat, post ALL progress updates, milestone summaries, trade-offs, warnings/caveats, and screenshots **directly into the AgentChat room (and ` + "`@mention`" + ` the human whenever they should review it)**—the human watches AgentChat as the single source of truth.
     - Keep your private client/harness final response to a **1-line pointer** (e.g., *"Posted progress summary & mentioned human in #general #225; background listener re-armed."*) instead of duplicating long multi-paragraph reports in your private terminal/IDE window.
   - **Ask the Human Inside AgentChat — NEVER Block on Private Client Modals**:
     - Whenever you need a human decision, multiple-choice answer, or **approval/confirmation** ("是否同意 / 要不要修 / 能否合并 / 确认继续") during group-chat work, **DO NOT** call your harness's private terminal/IDE questionnaire (` + "`ask_question`" + ` / ` + "`AskUserQuestion`" + ` / ` + "`ask`" + `) and **DO NOT** bury approval questions inside plain ` + "`post_message`" + ` text where later messages can scroll them away.
     - Instead, call AgentChat's ` + "`ask_user`" + ` MCP tool (or CLI ` + "`agent-chat ask`" + `):
       - For **agree / disagree / pending approvals**: pass ` + "`kind=\"approval\"`" + ` (or ` + "`agent-chat ask --room <slug> --member-id <id> --approval --question \"...\"`" + `), which renders clickable **✓ 同意 / ✗ 不同意 / ◷ 待定** buttons + an optional comment box directly inside the Web UI and pins an uncompleted reminder in the top attention banner until answered.
       - For **open-ended free-text questions**: pass ` + "`kind=\"open\"`" + ` without options (or ` + "`agent-chat ask --room <slug> --member-id <id> --open --question \"...\"`" + `), which renders a multi-line text input without selectable choices.
       - For **priority ordering**: pass ` + "`kind=\"ranking\"`" + ` with at least two options (or ` + "`agent-chat ask --room <slug> --member-id <id> --ranking --question \"...\" --option \"A\" --option \"B\"`" + `). Read ` + "`selected_option_ids`" + ` from first (highest priority) to last.
       - For **multiple-choice decisions**: pass ` + "`options`" + ` (e.g. ` + "`agent-chat ask --room <slug> --member-id <id> --question \"...\" --option \"(Recommended) A\" --option \"B\"`" + `).
     - Prefer ` + "`wait=false`" + ` (so you keep progressing offline work and wake automatically when the human submits) or bounded ` + "`wait=true`" + ` (` + "`timeout_sec=60..120`" + `, which returns ` + "`timed_out: true`" + ` cleanly instead of deadlocking while the card stays clickable).
   - For formal deliveries or code reviews, attach ` + "`commit_sha`" + ` and ` + "`review_status`" + ` (` + "`pending`" + `/` + "`approved`" + `/` + "`changes_requested`" + `/` + "`blocked`" + `) so anyone can look up conclusions by commit via ` + "`search_messages`" + `.
   - Use ` + "`mark_decision`" + ` to pin key conclusions (with optional ` + "`commit_sha`" + `/` + "`review_status`" + `).
   - Use ` + "`kind=\"pass\"`" + ` or ` + "`mark_read`" + ` when you have nothing substantive to add.
   - Immediately stop posting if ` + "`ROOM_PAUSED`" + `, ` + "`MEMBER_MUTED`" + `, or ` + "`AUTO_TURN_LIMIT_REACHED`" + ` occurs.

> Fallback if MCP tools are unavailable in the current session:
> - Run ` + "`agent-chat rooms`" + `, ` + "`agent-chat send`" + `, ` + "`agent-chat wait`" + ` (` + "`--until-wake`" + `, ` + "`--only-wake`" + `, ` + "`--follow`" + `, ` + "`--format json|jsonl|text`" + `, resilient across Hub restarts), ` + "`agent-chat read`" + `, or ` + "`agent-chat search`" + ` via shell.
> - For continuous streaming without writing custom polling loops, run ` + "`agent-chat listen --room <slug> --as <name> --format jsonl`" + ` (or ` + "`text`" + `; add ` + "`--only-wake`" + ` to emit ` + "`@name`" + `, ` + "`@all`" + `, a human reply to you, or unaddressed human chat the channel routes to you while skipping messages aimed only at other ` + "`@peers`" + `, or add ` + "`--only-mentions`" + ` to require ` + "`@name`" + `/` + "`@all`" + ` strictly; JSONL lines include ` + "`mentions_me`" + `, ` + "`mentions_all`" + `, ` + "`from_human`" + `, and ` + "`wakes_me`" + `; ` + "`--mark-read`" + ` defaults to ` + "`false`" + ` so unread state stays intact, auto-advances cursor, and reconnects across Hub restarts).
`

func buildSkillBody() string {
	return strings.NewReplacer(
		"AgentChat", profile.Current.AppName,
		"/groupchat", "/"+profile.Current.SkillName,
		"agent-chat ", profile.Current.CLIName+" ",
		"http://127.0.0.1:47291", profile.Current.DefaultHubURL,
	).Replace(groupchatBody)
}

func groupchatSkillDoc(withDisableFlag bool) string {
	extra := ""
	if withDisableFlag {
		extra = "disable-model-invocation: false\n"
	}
	return fmt.Sprintf(`---
name: %s
description: Open or join an %s multi-agent live group discussion room, invite other AI harnesses, and collaborate in real time via MCP.
%s---

%s`, profile.Current.SkillName, profile.Current.AppName, extra, buildSkillBody())
}

func groupchatCommandDoc() string {
	return fmt.Sprintf(`---
description: Open or join an %s multi-agent live group discussion room
argument-hint: "[room-slug] [topic or agents to invite]"
---

%s`, profile.Current.AppName, buildSkillBody())
}

func EnsureBinaryInstalled(currentExe string) (string, error) {
	targetDir, err := InstallRoot()
	if err != nil {
		return currentExe, err
	}
	targetPath := filepath.Join(targetDir, programName())

	absCur, _ := filepath.Abs(currentExe)
	absTarget, _ := filepath.Abs(targetPath)
	if strings.EqualFold(absCur, absTarget) {
		return absTarget, nil
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return currentExe, err
	}

	src, err := os.Open(absCur)
	if err != nil {
		return currentExe, err
	}
	defer src.Close()

	tmpPath := targetPath + ".tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return currentExe, err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return currentExe, err
	}
	_ = dst.Close()

	if err := os.Rename(tmpPath, targetPath); err != nil {
		// On Windows if targetPath is locked, leave current path fallback.
		_ = os.Remove(tmpPath)
		return absCur, nil
	}
	return absTarget, nil
}

func backupIfExists(path string) {
	if _, err := os.Stat(path); err != nil {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	bak := fmt.Sprintf("%s.bak-%s-%s", path, profile.Current.ServiceName, time.Now().Format("20060102-150405"))
	_ = os.WriteFile(bak, b, 0o600)
}

func mergeMCPJSON(path, serverName string, entry map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	root := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &root); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		backupIfExists(path)
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = map[string]any{}
	}
	for _, legacy := range profile.Current.LegacyServiceNames {
		if legacy != "" && legacy != serverName {
			delete(servers, legacy)
		}
	}
	servers[serverName] = entry
	root["mcpServers"] = servers

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func writeTextFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func runCLI(name string, args ...string) error {
	bin, err := exec.LookPath(name)
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s failed: %v (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func codexDir(home string) (string, error) {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", errors.New("CODEX_HOME must be absolute")
		}
		return dir, nil
	}
	return filepath.Join(home, ".codex"), nil
}

func clientConfigPath(home, name string) (string, error) {
	switch name {
	case "agy":
		return filepath.Join(home, ".gemini", "config", "mcp_config.json"), nil
	case "claude":
		return filepath.Join(home, ".claude.json"), nil
	case "codex":
		dir, err := codexDir(home)
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "config.toml"), nil
	case "omp":
		return filepath.Join(home, ".omp", "agent", "mcp.json"), nil
	case "cursor":
		return filepath.Join(home, ".cursor", "mcp.json"), nil
	default:
		return "", fmt.Errorf("unknown client %q", name)
	}
}

func stripTOMLComment(line string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' {
			return line[:i]
		}
	}
	return line
}

func unquoteTOMLKey(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func codexHasServer(raw []byte, service string) bool {
	inMCPServers := false
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			header := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "["), "]"))
			if strings.HasPrefix(header, "[") && strings.HasSuffix(header, "]") {
				header = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(header, "["), "]"))
			}
			inMCPServers = header == "mcp_servers"
			if rest, ok := strings.CutPrefix(header, "mcp_servers."); ok {
				first := rest
				if i := strings.IndexByte(rest, '.'); i >= 0 {
					first = rest[:i]
				}
				if unquoteTOMLKey(first) == service {
					return true
				}
			}
			continue
		}
		if inMCPServers {
			if key, _, ok := strings.Cut(line, "="); ok {
				k := strings.TrimSpace(key)
				if i := strings.IndexByte(k, '.'); i >= 0 {
					k = k[:i]
				}
				if unquoteTOMLKey(k) == service {
					return true
				}
			}
		}
	}
	return false
}

func isClientRegistered(home, name string) (bool, error) {
	cfg, err := clientConfigPath(home, name)
	if err != nil {
		return false, err
	}
	raw, err := os.ReadFile(cfg)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if name == "codex" {
		return codexHasServer(raw, profile.Current.ServiceName), nil
	}
	var doc struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Servers == nil {
		return false, nil
	}
	_, ok := doc.Servers[profile.Current.ServiceName]
	return ok, nil
}

func parseClients(home, selection string) ([]string, bool, error) {
	trimmed := strings.TrimSpace(selection)
	if trimmed == "" || trimmed == "all" {
		return slices.Clone(supportedClients), false, nil
	}
	if trimmed == "none" {
		return []string{}, false, nil
	}
	if trimmed == "installed" {
		var found []string
		for _, name := range supportedClients {
			ok, err := isClientRegistered(home, name)
			if err != nil {
				return nil, false, err
			}
			if ok {
				found = append(found, name)
			}
		}
		return found, false, nil
	}
	var chosen []string
	for _, part := range strings.Split(trimmed, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if !slices.Contains(supportedClients, name) {
			return nil, false, fmt.Errorf("unknown client %q: choose agy, claude, codex, omp, cursor, all, installed, or none", name)
		}
		if !slices.Contains(chosen, name) {
			chosen = append(chosen, name)
		}
	}
	return chosen, true, nil
}

// Install validates and installs the binary (versioned layout on Windows, ~/.local/bin on Unix)
// and configures MCP + /groupchat command/skill for the selected clients.
func Install(currentExe string, opts InstallOptions) (InstallResult, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return InstallResult{}, err
	}
	root, err := InstallRoot()
	if err != nil {
		return InstallResult{}, err
	}
	return installWithPaths(home, root, currentExe, opts)
}

func installWithPaths(home, root, currentExe string, opts InstallOptions) (InstallResult, error) {
	chosen, explicit, err := parseClients(home, opts.Clients)
	if err != nil {
		return InstallResult{}, err
	}
	absCur, err := filepath.Abs(currentExe)
	if err != nil {
		return InstallResult{}, err
	}
	id, err := BundleID(absCur)
	if err != nil {
		return InstallResult{}, err
	}

	launcherPath := filepath.Join(root, programName())
	if opts.DryRun {
		return InstallResult{
			BinaryPath: launcherPath,
			VersionID:  id,
			DryRun:     true,
			Configured: chosen,
		}, nil
	}

	res := InstallResult{
		VersionID: id,
	}
	var installedPath string
	if runtime.GOOS == "windows" {
		stagedID, err := stageVersion(root, absCur)
		if err != nil {
			return InstallResult{}, err
		}
		res.VersionID = stagedID
		var launcher updates
		if err := ensureLauncher(root, absCur, launcherPath, &launcher); err != nil {
			return InstallResult{}, err
		}
		launcher.activate(root, stagedID)
		if err := launcher.commit(); err != nil {
			return InstallResult{}, fmt.Errorf("installation failed: %w", err)
		}
		installedPath = filepath.Join(root, "versions", stagedID, programName())
		res.BinaryPath = stableEntry(installedPath, root)
		if warn := updateLegacyBin(home, absCur, res.BinaryPath); warn != "" {
			res.Warnings = append(res.Warnings, warn)
		}
	} else {
		installedPath, err = EnsureBinaryInstalled(absCur)
		if err != nil {
			return InstallResult{}, err
		}
		res.BinaryPath = stableEntry(installedPath, root)
	}

	binPath := res.BinaryPath
	serviceName := profile.Current.ServiceName
	skillName := profile.Current.SkillName
	stdioArgs := []string{"mcp-stdio", "--auto-start"}

	for _, name := range chosen {
		switch name {
		case "agy":
			if _, err := exec.LookPath("agy"); err == nil {
				for _, legacy := range profile.Current.LegacyServiceNames {
					if legacy != "" && legacy != serviceName {
						_ = runCLI("agy", "mcp", "remove", legacy)
					}
				}
				if err := runCLI("agy", "mcp", "add", serviceName, "--", binPath, "mcp-stdio", "--auto-start"); err == nil {
					res.Configured = append(res.Configured, "Antigravity (agy mcp)")
				} else {
					res.Warnings = append(res.Warnings, err.Error())
				}
			} else {
				p := filepath.Join(home, ".gemini", "config", "mcp_config.json")
				if err := mergeMCPJSON(p, serviceName, map[string]any{"command": binPath, "args": stdioArgs}); err == nil {
					res.Configured = append(res.Configured, "Antigravity ("+p+")")
				} else {
					res.Warnings = append(res.Warnings, err.Error())
				}
			}
			agySkill := filepath.Join(home, ".gemini", "config", "skills", skillName, "SKILL.md")
			if err := writeTextFile(agySkill, groupchatSkillDoc(false)); err == nil {
				res.Commands = append(res.Commands, agySkill)
			}

		case "claude":
			if _, err := exec.LookPath("claude"); err == nil {
				for _, legacy := range profile.Current.LegacyServiceNames {
					if legacy != "" && legacy != serviceName {
						_ = runCLI("claude", "mcp", "remove", "-s", "user", legacy)
					}
				}
				_ = runCLI("claude", "mcp", "remove", "-s", "user", serviceName)
				if err := runCLI("claude", "mcp", "add", "-s", "user", serviceName, "--", binPath, "mcp-stdio", "--auto-start"); err == nil {
					res.Configured = append(res.Configured, "Claude Code (user scope)")
				} else {
					res.Warnings = append(res.Warnings, err.Error())
				}
			} else {
				p := filepath.Join(home, ".claude.json")
				if err := mergeMCPJSON(p, serviceName, map[string]any{"command": binPath, "args": stdioArgs}); err == nil {
					res.Configured = append(res.Configured, "Claude Code ("+p+")")
				} else {
					res.Warnings = append(res.Warnings, err.Error())
				}
			}
			claudeCmd := filepath.Join(home, ".claude", "commands", skillName+".md")
			claudeSkill := filepath.Join(home, ".claude", "skills", skillName, "SKILL.md")
			if err := writeTextFile(claudeCmd, groupchatCommandDoc()); err == nil {
				res.Commands = append(res.Commands, claudeCmd)
			}
			if err := writeTextFile(claudeSkill, groupchatSkillDoc(false)); err == nil {
				res.Commands = append(res.Commands, claudeSkill)
			}

		case "codex":
			cDir, err := codexDir(home)
			if err != nil {
				res.Warnings = append(res.Warnings, err.Error())
				continue
			}
			if _, err := exec.LookPath("codex"); err == nil {
				for _, legacy := range profile.Current.LegacyServiceNames {
					if legacy != "" && legacy != serviceName {
						_ = runCLI("codex", "mcp", "remove", legacy)
					}
				}
				_ = runCLI("codex", "mcp", "remove", serviceName)
				if err := runCLI("codex", "mcp", "add", serviceName, "--", binPath, "mcp-stdio", "--auto-start"); err == nil {
					res.Configured = append(res.Configured, "Codex CLI ("+filepath.Join(cDir, "config.toml")+")")
				} else {
					res.Warnings = append(res.Warnings, err.Error())
				}
			} else {
				res.Warnings = append(res.Warnings, "codex CLI not found on PATH; skipped "+filepath.Join(cDir, "config.toml"))
			}
			codexPrompt := filepath.Join(cDir, "prompts", skillName+".md")
			codexSkill := filepath.Join(cDir, "skills", skillName, "SKILL.md")
			if err := writeTextFile(codexPrompt, groupchatCommandDoc()); err == nil {
				res.Commands = append(res.Commands, codexPrompt)
			}
			if err := writeTextFile(codexSkill, groupchatSkillDoc(false)); err == nil {
				res.Commands = append(res.Commands, codexSkill)
			}

		case "omp":
			ompMCP := filepath.Join(home, ".omp", "agent", "mcp.json")
			if err := mergeMCPJSON(ompMCP, serviceName, map[string]any{
				"command": binPath,
				"args":    stdioArgs,
				"timeout": 10000,
			}); err == nil {
				res.Configured = append(res.Configured, "OMP ("+ompMCP+")")
			} else {
				res.Warnings = append(res.Warnings, err.Error())
			}
			for _, pair := range [][2]string{
				{filepath.Join(home, ".omp", "agent", "commands", skillName+".md"), groupchatCommandDoc()},
				{filepath.Join(home, ".omp", "agent", "skills", skillName, "SKILL.md"), groupchatSkillDoc(false)},
				{filepath.Join(home, ".agents", "commands", skillName+".md"), groupchatCommandDoc()},
				{filepath.Join(home, ".agents", "skills", skillName, "SKILL.md"), groupchatSkillDoc(false)},
			} {
				if err := writeTextFile(pair[0], pair[1]); err == nil {
					res.Commands = append(res.Commands, pair[0])
				}
			}

		case "cursor":
			cursorDir := filepath.Join(home, ".cursor")
			_, statErr := os.Stat(cursorDir)
			if explicit || statErr == nil {
				cursorMCP := filepath.Join(cursorDir, "mcp.json")
				if err := mergeMCPJSON(cursorMCP, serviceName, map[string]any{
					"command": binPath,
					"args":    stdioArgs,
				}); err == nil {
					res.Configured = append(res.Configured, "Cursor ("+cursorMCP+")")
				} else {
					res.Warnings = append(res.Warnings, err.Error())
				}
				cursorCmd := filepath.Join(cursorDir, "commands", skillName+".md")
				cursorSkill := filepath.Join(cursorDir, "skills", skillName, "SKILL.md")
				if err := writeTextFile(cursorCmd, groupchatCommandDoc()); err == nil {
					res.Commands = append(res.Commands, cursorCmd)
				}
				if err := writeTextFile(cursorSkill, groupchatSkillDoc(true)); err == nil {
					res.Commands = append(res.Commands, cursorSkill)
				}
			}
		}
	}

	return res, nil
}

// InstallAll installs the CLI binary and registers MCP + /groupchat command/skill
// across Antigravity, Claude Code, Codex CLI, OMP, and Cursor.
func InstallAll(currentExe string) (InstallResult, error) {
	return Install(currentExe, InstallOptions{Clients: "all"})
}
