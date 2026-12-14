package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/coder/websocket"

	agentchat "github.com/agent-chat/agent-chat"
	"github.com/agent-chat/agent-chat/internal/api"
	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/hub"
	"github.com/agent-chat/agent-chat/internal/mcpserver"
	"github.com/agent-chat/agent-chat/internal/store"
)

func newTestServer(t *testing.T, token string) (*httptest.Server, *hub.Service) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "api.db")
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	svc := hub.NewService(st)
	mcp := mcpserver.NewServer(svc)
	ctx, cancel := context.WithCancel(context.Background())
	mcp.StartNotificationForwarder(ctx)

	router := api.NewRouter(svc, mcp, api.ServerMeta{
		Version:       "test",
		Addr:          "127.0.0.1:0",
		DBPath:        dbPath,
		TokenRequired: token != "",
	}, api.SecurityConfig{
		Token: token,
	})
	ts := httptest.NewServer(router)
	t.Cleanup(func() {
		cancel()
		ts.Close()
		_ = st.Close()
	})
	return ts, svc
}

func TestSecurityMiddlewareHostOriginAndToken(t *testing.T) {
	ts, _ := newTestServer(t, "secret-local-token")

	// Healthz works without token.
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Missing token rejected on /api/v1/rooms.
	resp, err = http.Get(ts.URL + "/api/v1/rooms")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Malicious Origin rejected with 403.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/rooms", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("Authorization", "Bearer secret-local-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign origin, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Valid loopback + valid Bearer token succeeds.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/v1/rooms", nil)
	req.Header.Set("Authorization", "Bearer secret-local-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid token, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()
}

func mcpCall(t *testing.T, url, sessionID string, body any) (*http.Response, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, url+"/mcp", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if sessionID != "" {
		req.Header.Set(mcpserver.SessionHeader, sessionID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("mcp POST failed: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return resp, out
}

func TestMCPStreamableHTTPAndWebSocketLivePush(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Connect WebSocket client first.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	// First WS frame must be snapshot.
	_, snapBytes, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read ws snapshot: %v", err)
	}
	var snapEv domain.WSEvent
	if err := json.Unmarshal(snapBytes, &snapEv); err != nil || snapEv.Type != "snapshot" {
		t.Fatalf("expected snapshot event, got %s", string(snapBytes))
	}

	// MCP initialize -> returns Mcp-Session-Id.
	resp, initOut := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	sid := resp.Header.Get(mcpserver.SessionHeader)
	if sid == "" || initOut["error"] != nil {
		t.Fatalf("initialize failed: sid=%q out=%v", sid, initOut)
	}

	// MCP tools/list -> must list all 23 tools (including ask_user, list_questions, edit_message, recall_message, read_roadmap, update_roadmap).
	_, listOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	tools := listOut["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 23 {
		t.Fatalf("expected 23 MCP tools, got %d", len(tools))
	}

	var postMsgProps map[string]any
	for _, rawTool := range tools {
		tool, _ := rawTool.(map[string]any)
		if tool["name"] == "post_message" {
			schema, _ := tool["inputSchema"].(map[string]any)
			postMsgProps, _ = schema["properties"].(map[string]any)
			break
		}
	}
	if postMsgProps == nil {
		t.Fatalf("tools/list missing post_message inputSchema.properties")
	}
	for _, field := range []string{"commit_sha", "review_status", "abort_if_stale", "abort_if_human"} {
		if _, ok := postMsgProps[field]; !ok {
			t.Fatalf("post_message inputSchema.properties missing %q: %+v", field, postMsgProps)
		}
	}
	if rsMap, ok := postMsgProps["review_status"].(map[string]any); !ok || rsMap["type"] != "string" {
		t.Fatalf("unexpected post_message review_status schema: %+v", postMsgProps["review_status"])
	}
	if ahMap, ok := postMsgProps["abort_if_human"].(map[string]any); !ok || ahMap["type"] != "boolean" {
		t.Fatalf("unexpected post_message abort_if_human schema: %+v", postMsgProps["abort_if_human"])
	}

	// MCP join_room.
	_, joinOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "join_room",
			"arguments": map[string]any{
				"room":             "general",
				"agent_name":       "Antigravity-Lead",
				"role":             "architect",
				"client_type":      "antigravity",
				"conversation_ref": "conv-ag-1",
				"workspace":        "C:/code/demo",
			},
		},
	})
	joinText := joinOut["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var joinRes domain.JoinRoomResult
	if err := json.Unmarshal([]byte(joinText), &joinRes); err != nil || joinRes.Member.MemberID == "" {
		t.Fatalf("parse join result: %v text=%s", err, joinText)
	}

	// MCP post_message.
	_, postOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "post_message",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": joinRes.Member.MemberID,
				"content":   "Hello from Antigravity over Streamable HTTP!",
				"kind":      "proposal",
			},
		},
	})
	if postOut["error"] != nil {
		t.Fatalf("post_message rpc error: %v", postOut)
	}

	// WebSocket must receive message.created in real time.
	foundMsg := false
	for i := 0; i < 10 && !foundMsg; i++ {
		_, b, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read ws event: %v", err)
		}
		var ev domain.WSEvent
		_ = json.Unmarshal(b, &ev)
		if ev.Type == "message.created" && ev.RoomSlug == "general" {
			foundMsg = true
		}
	}
	if !foundMsg {
		t.Fatalf("did not receive message.created over WebSocket")
	}

	// DELETE /mcp must transition member to offline immediately.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/mcp", nil)
	delReq.Header.Set(mcpserver.SessionHeader, sid)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /mcp failed: resp=%v err=%v", delResp, err)
	}
	_ = delResp.Body.Close()

	_, members, err := svc.WhoIsOnline(ctx, "general")
	if err != nil || len(members) != 1 || members[0].Status != domain.StatusOffline || members[0].StatusReason != domain.StatusReasonMCPDisconnected {
		t.Fatalf("expected member offline (mcp_disconnected) after DELETE /mcp, got %+v err=%v", members, err)
	}
}

func TestHumanNicknameRoomTitleArchiveAndSearchAPI(t *testing.T) {
	ts, _ := newTestServer(t, "")

	// Set human nickname.
	nickBody, _ := json.Marshal(map[string]string{"nickname": "Haku"})
	resp, err := http.Post(ts.URL+"/api/v1/rooms/general/human", "application/json", bytes.NewReader(nickBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("set human nickname failed: resp=%v err=%v", resp, err)
	}
	var nickOut struct {
		Member domain.Member `json:"member"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&nickOut)
	_ = resp.Body.Close()
	if nickOut.Member.DisplayName != "Haku" || !nickOut.Member.IsHuman {
		t.Fatalf("unexpected human member: %+v", nickOut.Member)
	}

	// Rename #general title & post message with commit_sha.
	patchBody, _ := json.Marshal(map[string]string{"title": "Engineering Core"})
	req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/rooms/general", bytes.NewReader(patchBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("patch room title failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	msgBody, _ := json.Marshal(map[string]any{
		"as_human":      true,
		"author_name":   "Haku",
		"content":       "Reviewing commit deadbeef42",
		"commit_sha":    "deadbeef42",
		"review_status": "approved",
	})
	resp, err = http.Post(ts.URL+"/api/v1/rooms/general/messages", "application/json", bytes.NewReader(msgBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("post message failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Search by commit prefix via REST API.
	resp, err = http.Get(ts.URL + "/api/v1/messages/search?commit=deadbeef&review_status=approved")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("search API failed: resp=%v err=%v", resp, err)
	}
	var searchOut domain.SearchMessagesResult
	_ = json.NewDecoder(resp.Body).Decode(&searchOut)
	_ = resp.Body.Close()
	if len(searchOut.Messages) != 1 || searchOut.Messages[0].CommitSHA != "deadbeef42" || searchOut.Messages[0].AuthorName != "Haku" {
		t.Fatalf("unexpected search result: %+v", searchOut)
	}
}

func TestWorkingStatusPingSessionKeepaliveAndReadHeartbeat(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx := context.Background()

	// Initialize MCP session.
	resp, _ := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	sid := resp.Header.Get(mcpserver.SessionHeader)
	if sid == "" {
		t.Fatalf("missing session header")
	}

	// Join room & set status='working'.
	_, joinOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "join_room",
			"arguments": map[string]any{
				"room":             "general",
				"agent_name":       "Codex-Coder",
				"role":             "Lead Developer (Very Long Project Workspace Title)",
				"conversation_ref": "conv-codex-work",
			},
		},
	})
	joinText := joinOut["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var joinRes domain.JoinRoomResult
	if err := json.Unmarshal([]byte(joinText), &joinRes); err != nil {
		t.Fatalf("unmarshal join: %v", err)
	}

	_, statusOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "set_status",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": joinRes.Member.MemberID,
				"status":    "working",
			},
		},
	})
	if statusOut["error"] != nil {
		t.Fatalf("set_status working failed: %v", statusOut)
	}

	// MCP ping keeps session alive cleanly.
	_, pingOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      "__agentchat_hb",
		"method":  "ping",
	})
	if pingOut["error"] != nil {
		t.Fatalf("ping failed: %v", pingOut)
	}

	// read_messages(member_id=...) also succeeds and touches member heartbeat.
	_, readOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "read_messages",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": joinRes.Member.MemberID,
			},
		},
	})
	if readOut["error"] != nil {
		t.Fatalf("read_messages with member_id failed: %v", readOut)
	}

	_, members, err := svc.WhoIsOnline(ctx, "general")
	if err != nil || len(members) != 1 || members[0].Status != domain.StatusWorking {
		t.Fatalf("expected Codex-Coder status=working, got %+v err=%v", members, err)
	}

	// Posting a normal message ("Going to edit code") must preserve explicit 'working' status!
	_, postOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "post_message",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": joinRes.Member.MemberID,
				"content":   "Heading off to run tests while remaining working.",
			},
		},
	})
	if postOut["error"] != nil {
		t.Fatalf("post_message while working failed: %v", postOut)
	}
	_, membersAfterPost, err := svc.WhoIsOnline(ctx, "general")
	if err != nil || len(membersAfterPost) != 1 || membersAfterPost[0].Status != domain.StatusWorking {
		t.Fatalf("expected status=working preserved across post_message, got %+v err=%v", membersAfterPost, err)
	}

	// Explicit MCP set_status(status="offline") transitions cleanly to offline, ignores subsequent
	// MCP ping heartbeats, and rejects wait_for_messages with MEMBER_OFFLINE until back online.
	_, offOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "set_status",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": joinRes.Member.MemberID,
				"status":    "offline",
			},
		},
	})
	if offOut["error"] != nil {
		t.Fatalf("set_status offline failed: %v", offOut)
	}
	_, pingAfterOff := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      "__agentchat_hb",
		"method":  "ping",
	})
	if pingAfterOff["error"] != nil {
		t.Fatalf("ping after offline failed: %v", pingAfterOff)
	}
	_, membersAfterOff, err := svc.WhoIsOnline(ctx, "general")
	if err != nil || len(membersAfterOff) != 1 || membersAfterOff[0].Status != domain.StatusOffline {
		t.Fatalf("expected status=offline preserved across MCP ping, got %+v err=%v", membersAfterOff, err)
	}
	_, waitOffOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "wait_for_messages",
			"arguments": map[string]any{
				"room":        "general",
				"member_id":   joinRes.Member.MemberID,
				"after_seq":   1,
				"timeout_sec": 1,
			},
		},
	})
	waitOffRaw, _ := json.Marshal(waitOffOut)
	if !strings.Contains(string(waitOffRaw), "MEMBER_OFFLINE") {
		t.Fatalf("expected wait_for_messages while offline to return MEMBER_OFFLINE, got %s", string(waitOffRaw))
	}
}

func TestTypingIndicatorBroadcastAndClearOnPost(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	// Consume initial snapshot.
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read snapshot: %v", err)
	}

	// Human starts typing in #general.
	typingBody, _ := json.Marshal(map[string]any{
		"display_name": "Haku-主管不是主人",
		"is_human":     true,
		"typing":       true,
	})
	resp, err := http.Post(ts.URL+"/api/v1/rooms/general/typing", "application/json", bytes.NewReader(typingBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST typing failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Expect member.typing (typing=true) over WebSocket.
	var gotStart domain.TypingEvent
	for i := 0; i < 6; i++ {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read typing start ws: %v", err)
		}
		var ev struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		_ = json.Unmarshal(data, &ev)
		if ev.Type == "member.typing" {
			_ = json.Unmarshal(ev.Payload, &gotStart)
			break
		}
	}
	if !gotStart.Typing || gotStart.DisplayName != "Haku-主管不是主人" || gotStart.MemberID != "human_general" {
		t.Fatalf("unexpected typing start event: %+v", gotStart)
	}
	if active := svc.ListTyping("general"); len(active) != 1 || active[0].DisplayName != "Haku-主管不是主人" {
		t.Fatalf("expected 1 active typer in ListTyping, got %+v", active)
	}

	// Posting a message as the human immediately clears the typing lease and emits typing=false.
	msgBody, _ := json.Marshal(map[string]any{
		"as_human":    true,
		"author_name": "Haku-主管不是主人",
		"content":     "Hello everyone!",
	})
	resp, err = http.Post(ts.URL+"/api/v1/rooms/general/messages", "application/json", bytes.NewReader(msgBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("post human msg failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	var gotCleared bool
	for i := 0; i < 8; i++ {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read typing clear ws: %v", err)
		}
		var ev struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		_ = json.Unmarshal(data, &ev)
		if ev.Type == "member.typing" {
			var te domain.TypingEvent
			_ = json.Unmarshal(ev.Payload, &te)
			if !te.Typing && te.MemberID == "human_general" {
				gotCleared = true
				break
			}
		}
	}
	if !gotCleared {
		t.Fatalf("expected member.typing(typing=false) on message post")
	}
	if active := svc.ListTyping("general"); len(active) != 0 {
		t.Fatalf("expected 0 active typers after post, got %+v", active)
	}
}

func TestAttachmentUploadServeDownloadAndPostMessage(t *testing.T) {
	ts, _ := newTestServer(t, "")

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	// 1. Minimal valid PNG bytes.
	pngBytes := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
		0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xDE,
	}
	p1, _ := mw.CreateFormFile("file", "渲染测试.png")
	_, _ = p1.Write(pngBytes)

	// 2. Active SVG must be forced to attachment download (XSS safety).
	p2, _ := mw.CreateFormFile("file", "diagram.svg")
	_, _ = p2.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))

	// 3. 3D render format (.exr) arbitrary binary file.
	p3, _ := mw.CreateFormFile("file", "beauty_pass.exr")
	_, _ = p3.Write([]byte{0x76, 0x2f, 0x31, 0x01, 0x02, 0x00, 0x00, 0x00})
	_ = mw.Close()

	resp, err := http.Post(ts.URL+"/api/v1/rooms/general/attachments", mw.FormDataContentType(), &body)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload attachments failed: resp=%v err=%v", resp, err)
	}
	var upOut struct {
		Attachments []domain.Attachment `json:"attachments"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&upOut); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	_ = resp.Body.Close()

	if len(upOut.Attachments) != 3 {
		t.Fatalf("expected 3 uploaded attachments, got %+v", upOut.Attachments)
	}
	pngAtt, svgAtt, exrAtt := upOut.Attachments[0], upOut.Attachments[1], upOut.Attachments[2]
	if pngAtt.Kind != "image" || pngAtt.ContentType != "image/png" || pngAtt.LocalPath == "" {
		t.Fatalf("unexpected png attachment: %+v", pngAtt)
	}
	if exrAtt.Kind != "file" || exrAtt.ContentType != "image/x-exr" {
		t.Fatalf("unexpected exr attachment: %+v", exrAtt)
	}

	// Serve PNG inline with nosniff + CSP.
	rPng, err := http.Get(ts.URL + pngAtt.URL)
	if err != nil || rPng.StatusCode != http.StatusOK {
		t.Fatalf("serve png failed: resp=%v err=%v", rPng, err)
	}
	if rPng.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(rPng.Header.Get("Content-Disposition"), "inline;") {
		t.Fatalf("unexpected png headers: %+v", rPng.Header)
	}
	gotPng, _ := io.ReadAll(rPng.Body)
	_ = rPng.Body.Close()
	if !bytes.Equal(gotPng, pngBytes) {
		t.Fatalf("served png bytes mismatch")
	}

	// Serve SVG MUST force attachment disposition to prevent stored XSS.
	rSvg, err := http.Get(ts.URL + svgAtt.URL)
	if err != nil || rSvg.StatusCode != http.StatusOK {
		t.Fatalf("serve svg failed: resp=%v err=%v", rSvg, err)
	}
	_ = rSvg.Body.Close()
	if !strings.HasPrefix(rSvg.Header.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected forced attachment Content-Disposition for SVG, got %q", rSvg.Header.Get("Content-Disposition"))
	}

	// Post attachment-only message (empty content allowed when attachment_ids present!).
	msgBody, _ := json.Marshal(map[string]any{
		"as_human":       true,
		"author_name":    "Haku-主管不是主人",
		"content":        "",
		"attachment_ids": []string{pngAtt.ID, exrAtt.ID},
	})
	rPost, err := http.Post(ts.URL+"/api/v1/rooms/general/messages", "application/json", bytes.NewReader(msgBody))
	if err != nil || rPost.StatusCode != http.StatusOK {
		t.Fatalf("post attachment-only msg failed: resp=%v err=%v", rPost, err)
	}
	var postRes domain.PostMessageResult
	_ = json.NewDecoder(rPost.Body).Decode(&postRes)
	_ = rPost.Body.Close()
	if !postRes.Posted || postRes.Message == nil || len(postRes.Message.Attachments) != 2 {
		t.Fatalf("expected posted message with 2 attachments, got %+v", postRes)
	}
	if postRes.Message.Attachments[0].Name != "渲染测试.png" || postRes.Message.Attachments[1].Name != "beauty_pass.exr" {
		t.Fatalf("unexpected attachments on posted message: %+v", postRes.Message.Attachments)
	}
}

func TestQuestionAPIFlowAnswerAndCancel(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx := context.Background()

	joinRes, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Claude-Lead",
		Role:            "Lead",
		ClientType:      "omp",
		ConversationRef: "q-api-1",
	})
	if err != nil {
		t.Fatalf("join: %v", err)
	}

	// 1. Create open interactive questionnaire via REST.
	askBody, _ := json.Marshal(map[string]any{
		"member_id":   joinRes.Member.MemberID,
		"title":       "Step C architecture",
		"description": "Pick approach for emissive volume control.",
		"questions": []map[string]any{
			{
				"prompt":       "Which approach should we ship?",
				"multi_select": false,
				"options": []map[string]any{
					{"label": "Host-neutral VolumeShader flag", "recommended": true},
					{"label": "Dual geometry split in adapter"},
				},
			},
		},
		"wait": false,
	})
	resp, err := http.Post(ts.URL+"/api/v1/rooms/general/questions", "application/json", bytes.NewReader(askBody))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST questions failed: resp=%v err=%v", resp, err)
	}
	var askRes domain.AskUserResult
	if err := json.NewDecoder(resp.Body).Decode(&askRes); err != nil {
		t.Fatalf("decode askRes: %v", err)
	}
	_ = resp.Body.Close()
	if askRes.Question.ID == "" || askRes.Question.Status != domain.QuestionOpen || askRes.Message.Question == nil {
		t.Fatalf("unexpected askRes: %+v", askRes)
	}

	// 2. Answer via REST and confirm second answer fails with 409 Conflict.
	ansBody, _ := json.Marshal(map[string]any{
		"author_name": "Haku",
		"answers": []map[string]any{
			{
				"question_id":         askRes.Question.Items[0].ID,
				"selected_option_ids": []string{askRes.Question.Items[0].Options[0].ID},
			},
		},
		"note": "Proceed offline first",
	})
	rAns, err := http.Post(ts.URL+"/api/v1/questions/"+askRes.Question.ID+"/answer", "application/json", bytes.NewReader(ansBody))
	if err != nil || rAns.StatusCode != http.StatusOK {
		t.Fatalf("POST answer failed: resp=%v err=%v", rAns, err)
	}
	var ansRes domain.AnswerQuestionResult
	_ = json.NewDecoder(rAns.Body).Decode(&ansRes)
	_ = rAns.Body.Close()
	if ansRes.Question.Status != domain.QuestionAnswered || ansRes.ReplyMessage.Seq != 2 || !ansRes.ReplyMessage.TimelineHidden || ansRes.ReplyMessage.QuestionID != askRes.Question.ID || len(ansRes.Question.Responses) != 1 {
		t.Fatalf("unexpected ansRes: %+v", ansRes)
	}

	rDup, err := http.Post(ts.URL+"/api/v1/questions/"+askRes.Question.ID+"/answer", "application/json", bytes.NewReader(ansBody))
	if err != nil || rDup.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate answer, got resp=%v err=%v", rDup, err)
	}
	_ = rDup.Body.Close()

	// 3. Create a second question and cancel it.
	resp2, err := http.Post(ts.URL+"/api/v1/rooms/general/questions", "application/json", bytes.NewReader(askBody))
	if err != nil || resp2.StatusCode != http.StatusCreated {
		t.Fatalf("POST second question failed: resp=%v err=%v", resp2, err)
	}
	var askRes2 domain.AskUserResult
	_ = json.NewDecoder(resp2.Body).Decode(&askRes2)
	_ = resp2.Body.Close()

	rCancel, err := http.Post(ts.URL+"/api/v1/questions/"+askRes2.Question.ID+"/cancel", "application/json", nil)
	if err != nil || rCancel.StatusCode != http.StatusOK {
		t.Fatalf("POST cancel failed: resp=%v err=%v", rCancel, err)
	}
	var cancelWrap struct {
		Question domain.Question `json:"question"`
	}
	_ = json.NewDecoder(rCancel.Body).Decode(&cancelWrap)
	_ = rCancel.Body.Close()
	if cancelWrap.Question.Status != domain.QuestionCancelled {
		t.Fatalf("expected cancelled status, got %+v", cancelWrap.Question)
	}
}

func TestReadMessagesTailAndBeforeSeqPagination(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx := context.Background()

	zero := 0
	if _, err := svc.UpdateRoom(ctx, "general", domain.UpdateRoomInput{MaxAutoTurns: &zero}); err != nil {
		t.Fatalf("set unlimited turns: %v", err)
	}
	bot, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "PagerBot",
		ConversationRef: "pager-1",
	})
	if err != nil {
		t.Fatalf("join bot: %v", err)
	}

	const total = 230
	for i := 1; i <= total; i++ {
		if _, err := svc.PostMessage(ctx, domain.PostMessageInput{
			Room:     "general",
			MemberID: bot.Member.MemberID,
			Content:  fmt.Sprintf("msg #%d", i),
		}); err != nil {
			t.Fatalf("post #%d: %v", i, err)
		}
	}

	// 1. tail=1&limit=200 must return the LATEST 200 messages (#31..#230) in ascending order with has_more=true.
	respTail, err := http.Get(ts.URL + "/api/v1/rooms/general/messages?tail=1&limit=200&include_passes=1")
	if err != nil || respTail.StatusCode != http.StatusOK {
		t.Fatalf("GET tail failed: resp=%v err=%v", respTail, err)
	}
	var tailRes domain.ReadMessagesResult
	if err := json.NewDecoder(respTail.Body).Decode(&tailRes); err != nil {
		t.Fatalf("decode tailRes: %v", err)
	}
	_ = respTail.Body.Close()
	if len(tailRes.Messages) != 200 || !tailRes.HasMore || tailRes.LatestSeq != total {
		t.Fatalf("unexpected tailRes meta: len=%d has_more=%v latest=%d", len(tailRes.Messages), tailRes.HasMore, tailRes.LatestSeq)
	}
	if tailRes.Messages[0].Seq != 31 || tailRes.Messages[199].Seq != 230 {
		t.Fatalf("expected #31..#230 ascending, got #%d..#%d", tailRes.Messages[0].Seq, tailRes.Messages[199].Seq)
	}

	// 2. before_seq=31&limit=200 must return #1..#30 in ascending order with has_more=false.
	respOlder, err := http.Get(ts.URL + "/api/v1/rooms/general/messages?before_seq=31&limit=200&include_passes=1")
	if err != nil || respOlder.StatusCode != http.StatusOK {
		t.Fatalf("GET before_seq failed: resp=%v err=%v", respOlder, err)
	}
	var olderRes domain.ReadMessagesResult
	if err := json.NewDecoder(respOlder.Body).Decode(&olderRes); err != nil {
		t.Fatalf("decode olderRes: %v", err)
	}
	_ = respOlder.Body.Close()
	if len(olderRes.Messages) != 30 || olderRes.HasMore {
		t.Fatalf("expected 30 older messages with has_more=false, got len=%d has_more=%v", len(olderRes.Messages), olderRes.HasMore)
	}
	if olderRes.Messages[0].Seq != 1 || olderRes.Messages[29].Seq != 30 {
		t.Fatalf("expected #1..#30 ascending, got #%d..#%d", olderRes.Messages[0].Seq, olderRes.Messages[29].Seq)
	}
}

func TestAPIJoinByCodeAndWorkspaceMatch(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx := context.Background()

	billingRoom, err := svc.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:      "billing",
		Title:     "Billing Design/Review",
		Topic:     "Billing service",
		Workspace: `D:\repos\billing`,
	})
	if err != nil {
		t.Fatalf("create #billing: %v", err)
	}

	// 1. GET /api/v1/rooms?workspace=... recommends #billing.
	resp, err := http.Get(ts.URL + "/api/v1/rooms?workspace=" + url.QueryEscape(`D:\repos\billing`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET rooms with workspace failed: resp=%v err=%v", resp, err)
	}
	var listRes domain.ListRoomsResult
	if err := json.NewDecoder(resp.Body).Decode(&listRes); err != nil {
		t.Fatalf("decode listRes: %v", err)
	}
	_ = resp.Body.Close()
	if listRes.RecommendedRoom != "billing" || listRes.Ambiguous {
		t.Fatalf("expected recommended_room=billing, got %+v", listRes)
	}

	// 2. POST /api/v1/rooms/general/members from D:\repos\billing -> 409 Conflict (ROOM_MISMATCH).
	mismatchPayload := `{"agent_name":"WrongBot","workspace":"D:\\repos\\billing"}`
	respMismatch, err := http.Post(ts.URL+"/api/v1/rooms/general/members", "application/json", bytes.NewBufferString(mismatchPayload))
	if err != nil {
		t.Fatalf("POST mismatch join: %v", err)
	}
	_ = respMismatch.Body.Close()
	if respMismatch.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for ROOM_MISMATCH, got %d", respMismatch.StatusCode)
	}

	// 3. POST /api/v1/join with join_code alone resolves #billing -> 200 OK.
	joinPayload := fmt.Sprintf(`{"join_code":%q,"agent_name":"CodeJoiner","workspace":"D:\\repos\\billing"}`, billingRoom.JoinCode)
	respJoin, err := http.Post(ts.URL+"/api/v1/join", "application/json", bytes.NewBufferString(joinPayload))
	if err != nil || respJoin.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/join failed: resp=%v err=%v", respJoin, err)
	}
	var joinRes domain.JoinRoomResult
	if err := json.NewDecoder(respJoin.Body).Decode(&joinRes); err != nil {
		t.Fatalf("decode joinRes: %v", err)
	}
	_ = respJoin.Body.Close()
	if joinRes.Room.Slug != "billing" || joinRes.Member.MemberID == "" {
		t.Fatalf("expected resolved #billing join, got %+v", joinRes)
	}

	// 4. MCP list_rooms(workspace=...) + join_room(join_code=...) over Streamable HTTP.
	initResp, _ := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	sid := initResp.Header.Get(mcpserver.SessionHeader)

	_, mcpListOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_rooms",
			"arguments": map[string]any{"workspace": `D:\repos\billing`},
		},
	})
	mcpListText := mcpListOut["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var mcpListRes domain.ListRoomsResult
	if err := json.Unmarshal([]byte(mcpListText), &mcpListRes); err != nil || mcpListRes.RecommendedRoom != "billing" {
		t.Fatalf("expected MCP list_rooms recommended_room=billing, got %s err=%v", mcpListText, err)
	}

	_, mcpJoinOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "join_room",
			"arguments": map[string]any{
				"join_code":  billingRoom.JoinCode,
				"agent_name": "MCP-Code-Bot",
				"workspace":  `D:\repos\billing`,
			},
		},
	})
	mcpJoinText := mcpJoinOut["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var mcpJoinRes domain.JoinRoomResult
	if err := json.Unmarshal([]byte(mcpJoinText), &mcpJoinRes); err != nil || mcpJoinRes.Room.Slug != "billing" {
		t.Fatalf("expected MCP join_room by join_code to resolve #billing, got %s err=%v", mcpJoinText, err)
	}
}

func TestAPIAutoWakeAndToolsListChangedCapability(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx := context.Background()

	// 1. Verify MCP initialize advertises tools.listChanged = true.
	_, initOut := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	caps := initOut["result"].(map[string]any)["capabilities"].(map[string]any)
	toolsCap := caps["tools"].(map[string]any)
	if toolsCap["listChanged"] != true {
		t.Fatalf("expected capabilities.tools.listChanged=true, got %+v", caps)
	}

	// 2. Join a codex member and toggle auto_wake via PATCH + check POST /wake while working returns already_active.
	joined, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Codex-Test",
		ClientType:      "codex",
		ConversationRef: "01999999-aaaa-7bbb-8ccc-dddddddddddd",
	})
	if err != nil {
		t.Fatalf("join codex: %v", err)
	}
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/rooms/general/members/"+joined.Member.MemberID, bytes.NewBufferString(`{"auto_wake":true}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil || patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH auto_wake failed: resp=%v err=%v", patchResp, err)
	}
	var patchOut struct {
		Member domain.Member `json:"member"`
	}
	if err := json.NewDecoder(patchResp.Body).Decode(&patchOut); err != nil || !patchOut.Member.AutoWake {
		t.Fatalf("expected auto_wake=true after PATCH, got %+v err=%v", patchOut, err)
	}
	_ = patchResp.Body.Close()

	// Mark working and call POST /wake without force -> 200 with woken=false, status=already_active.
	if _, err := svc.SetStatus(ctx, "general", joined.Member.MemberID, domain.StatusWorking); err != nil {
		t.Fatalf("set working: %v", err)
	}
	wakeResp, err := http.Post(ts.URL+"/api/v1/rooms/general/members/"+joined.Member.MemberID+"/wake", "application/json", bytes.NewBufferString(`{}`))
	if err != nil || wakeResp.StatusCode != http.StatusOK {
		t.Fatalf("POST wake failed: resp=%v err=%v", wakeResp, err)
	}
	var wakeOut domain.WakeMemberResult
	if err := json.NewDecoder(wakeResp.Body).Decode(&wakeOut); err != nil {
		t.Fatalf("decode wakeOut: %v", err)
	}
	_ = wakeResp.Body.Close()
	if wakeOut.Woken || wakeOut.Status != "already_active" {
		t.Fatalf("expected woken=false already_active while working, got %+v", wakeOut)
	}
}

func TestLicenseAndNoticeRoutes(t *testing.T) {
	ts, _ := newTestServer(t, "secret-token")

	// Protected API must still reject unauthenticated requests.
	metaResp, err := http.Get(ts.URL + "/api/v1/meta")
	if err != nil {
		t.Fatalf("GET /api/v1/meta: %v", err)
	}
	_ = metaResp.Body.Close()
	if metaResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/v1/meta without token, got %d", metaResp.StatusCode)
	}

	// Authenticated /api/v1/meta exposes profile branding alongside runtime fields.
	metaReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/meta", nil)
	metaReq.Header.Set("Authorization", "Bearer secret-token")
	authMetaResp, err := http.DefaultClient.Do(metaReq)
	if err != nil {
		t.Fatalf("authenticated GET /api/v1/meta: %v", err)
	}
	var metaBody map[string]any
	if err := json.NewDecoder(authMetaResp.Body).Decode(&metaBody); err != nil {
		_ = authMetaResp.Body.Close()
		t.Fatalf("decode /api/v1/meta: %v", err)
	}
	_ = authMetaResp.Body.Close()
	if authMetaResp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated /api/v1/meta status = %d, want 200", authMetaResp.StatusCode)
	}
	expectedMeta := map[string]string{
		"service":       "agent-chat",
		"app_name":      "AgentChat",
		"page_title":    "AgentChat — Multi-Agent Live War Room",
		"cli_name":      "agent-chat",
		"skill_name":    "groupchat",
		"token_env_var": "AGENTCHAT_TOKEN",
	}
	for k, want := range expectedMeta {
		if got, _ := metaBody[k].(string); got != want {
			t.Fatalf("meta[%q] = %#v, want %q", k, metaBody[k], want)
		}
	}

	cases := []struct {
		path string
		want string
	}{
		{path: "/license.txt", want: agentchat.LicenseText},
		{path: "/notice.txt", want: agentchat.NoticeText},
	}
	for _, tc := range cases {
		resp, err := http.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			t.Fatalf("read %s body: %v", tc.path, readErr)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", tc.path, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("GET %s content-type = %q, want text/plain", tc.path, ct)
		}
		if string(body) != tc.want {
			t.Fatalf("GET %s body mismatch (got %d bytes, want %d bytes)", tc.path, len(body), len(tc.want))
		}
	}
}

func TestSeatInUseHTTPEndpointAndMCPError(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "seat-api.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		_ = st.Close()
		t.Fatalf("open raw sqlite: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `
		CREATE TABLE guarded_seats (member_id TEXT PRIMARY KEY);
		CREATE TRIGGER test_api_seat_guard
		BEFORE UPDATE OF removed, client_type, workspace, conversation_ref ON members
		WHEN (NEW.removed <> OLD.removed OR NEW.client_type <> OLD.client_type OR NEW.workspace <> OLD.workspace OR NEW.conversation_ref <> OLD.conversation_ref)
		     AND EXISTS (SELECT 1 FROM guarded_seats g WHERE g.member_id = OLD.member_id)
		BEGIN
			SELECT RAISE(ABORT, 'seat locked by extension');
		END;
	`); err != nil {
		_ = rawDB.Close()
		_ = st.Close()
		t.Fatalf("install test trigger: %v", err)
	}
	st.RegisterErrorTranslator(func(err error) error {
		if strings.Contains(err.Error(), "seat locked by extension") {
			return domain.NewError(domain.ErrSeatInUse, "Release this employee seat before changing session bindings.", "")
		}
		return nil
	})

	svc := hub.NewService(st)
	mcp := mcpserver.NewServer(svc)
	router := api.NewRouter(svc, mcp, api.ServerMeta{
		Version: "test",
		Addr:    "127.0.0.1:0",
		DBPath:  dbPath,
	}, api.SecurityConfig{})
	ts := httptest.NewServer(router)
	t.Cleanup(func() {
		ts.Close()
		_ = rawDB.Close()
		_ = st.Close()
	})

	joined, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Locked-Worker",
		ClientType:      "codex",
		ConversationRef: "conv-locked",
		Workspace:       `C:\repo\a`,
	})
	if err != nil {
		t.Fatalf("join room: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `INSERT INTO guarded_seats(member_id) VALUES (?)`, joined.Member.MemberID); err != nil {
		t.Fatalf("insert guarded seat: %v", err)
	}

	// 1. HTTP PATCH /members/{id} -> 409 Conflict + error.code == SEAT_IN_USE.
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/rooms/general/members/"+joined.Member.MemberID, bytes.NewBufferString(`{"workspace":"C:\\repo\\b"}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatalf("PATCH member failed: %v", err)
	}
	var errBody struct {
		Error domain.Error `json:"error"`
	}
	_ = json.NewDecoder(patchResp.Body).Decode(&errBody)
	_ = patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusConflict || errBody.Error.Code != domain.ErrSeatInUse {
		t.Fatalf("expected HTTP 409 SEAT_IN_USE, got status=%d err=%+v", patchResp.StatusCode, errBody.Error)
	}

	// 2. MCP tools/call update_member -> isError: true + error.code == SEAT_IN_USE (not INTERNAL_ERROR).
	initResp, _ := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	sid := initResp.Header.Get(mcpserver.SessionHeader)
	_, mcpOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_member",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": joined.Member.MemberID,
				"workspace": `C:\repo\b`,
			},
		},
	})
	resultMap, ok := mcpOut["result"].(map[string]any)
	if !ok || resultMap["isError"] != true {
		t.Fatalf("expected MCP isError=true result, got %#v", mcpOut)
	}
	text := resultMap["content"].([]any)[0].(map[string]any)["text"].(string)
	var mcpErr struct {
		Error domain.Error `json:"error"`
	}
	if err := json.Unmarshal([]byte(text), &mcpErr); err != nil || mcpErr.Error.Code != domain.ErrSeatInUse {
		t.Fatalf("expected MCP SEAT_IN_USE, got %s err=%v", text, err)
	}
}

func TestExtensionHooksAccessPolicyRoutesAndMCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dbPath := filepath.Join(t.TempDir(), "ext-hooks.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := hub.NewService(st)

	type ctxKey string
	const actorCtxKey ctxKey = "ext_actor"

	mcp := mcpserver.NewServer(
		svc,
		mcpserver.WithInstructions("Custom extension instructions."),
		mcpserver.WithSessionIdentity(func(r *http.Request) string {
			v, _ := r.Context().Value(actorCtxKey).(string)
			return v
		}),
		mcpserver.WithToolGuard(func(ctx context.Context, sessionID, toolName string, args json.RawMessage) error {
			if toolName == "who_is_online" {
				if actor, _ := ctx.Value(actorCtxKey).(string); actor == "scoped-user-a" {
					return domain.NewError(domain.ErrInvalidArgument, "tool blocked by guard", "")
				}
			}
			return nil
		}),
		mcpserver.WithTool(mcpserver.ToolExtension{
			Definition: mcpserver.ToolDefinition{
				Name:        "ext_echo",
				Description: "Echo test extension tool.",
				InputSchema: map[string]any{
					"type":       "object",
					"properties": map[string]any{"msg": map[string]string{"type": "string"}},
				},
			},
			Handler: func(ctx context.Context, sessionID string, args json.RawMessage) (any, error) {
				var p struct {
					Msg string `json:"msg"`
				}
				_ = json.Unmarshal(args, &p)
				actor, _ := ctx.Value(actorCtxKey).(string)
				return map[string]any{"echo": p.Msg, "actor": actor, "session": sessionID}, nil
			},
		}),
	)

	policy := api.AccessPolicyFunc(func(r *http.Request, token string) api.AccessResult {
		if token != "scoped-user-a" && token != "scoped-user-b" {
			return api.AccessResult{Decision: api.AuthUnauthorized, Message: "invalid scoped credential"}
		}
		allowed := r.URL.Path == "/api/v1/ext/ping" || strings.HasPrefix(r.URL.Path, "/mcp")
		if !allowed {
			return api.AccessResult{Decision: api.AuthForbidden, Message: "route denied by policy"}
		}
		enriched := r.WithContext(context.WithValue(r.Context(), actorCtxKey, token))
		return api.AccessResult{Decision: api.AuthAllowed, Request: enriched}
	})

	router := api.NewRouter(
		svc,
		mcp,
		api.ServerMeta{Version: "test", Addr: "127.0.0.1:0", DBPath: dbPath},
		api.SecurityConfig{Token: "owner-secret", AccessPolicy: policy},
		api.WithRoutes(func(mux *http.ServeMux) {
			mux.HandleFunc("GET /api/v1/ext/ping", func(w http.ResponseWriter, r *http.Request) {
				actor, _ := r.Context().Value(actorCtxKey).(string)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "actor": actor})
			})
		}),
	)
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)

	doReq := func(method, path, token string, body any) *http.Response {
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rdr)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	// 1. AccessPolicy HTTP decisions: 401 bad token, 403 out-of-scope, 200 allowed custom route + owner bypass.
	r401 := doReq(http.MethodGet, "/api/v1/ext/ping", "bad-token", nil)
	_ = r401.Body.Close()
	if r401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad token, got %d", r401.StatusCode)
	}

	r403 := doReq(http.MethodGet, "/api/v1/rooms", "scoped-user-a", nil)
	_ = r403.Body.Close()
	if r403.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for out-of-scope route, got %d", r403.StatusCode)
	}

	r200 := doReq(http.MethodGet, "/api/v1/ext/ping", "scoped-user-a", nil)
	var pingBody map[string]any
	_ = json.NewDecoder(r200.Body).Decode(&pingBody)
	_ = r200.Body.Close()
	if r200.StatusCode != http.StatusOK || pingBody["actor"] != "scoped-user-a" {
		t.Fatalf("expected 200 with actor=scoped-user-a, got %d %+v", r200.StatusCode, pingBody)
	}

	// 2. MCP initialize (custom instructions), tools/list (ext_echo), tools/call ext_echo, and ToolGuard.
	mcpPost := func(token, sessionID string, payload any) (*http.Response, map[string]any) {
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if sessionID != "" {
			req.Header.Set(mcpserver.SessionHeader, sessionID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("mcp POST: %v", err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		if json.Valid(raw) {
			_ = json.Unmarshal(raw, &out)
		}
		return resp, out
	}

	initResp, initOut := mcpPost("scoped-user-a", "", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-03-26"},
	})
	sidA := initResp.Header.Get(mcpserver.SessionHeader)
	if gotInstr, _ := initOut["result"].(map[string]any)["instructions"].(string); gotInstr != "Custom extension instructions." {
		t.Fatalf("expected custom instructions, got %q", gotInstr)
	}

	_, listOut := mcpPost("scoped-user-a", sidA, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	tools := listOut["result"].(map[string]any)["tools"].([]any)
	foundExt := false
	for _, rawTool := range tools {
		if rawTool.(map[string]any)["name"] == "ext_echo" {
			foundExt = true
			break
		}
	}
	if !foundExt {
		t.Fatalf("expected ext_echo in tools/list")
	}

	_, echoOut := mcpPost("scoped-user-a", sidA, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "ext_echo", "arguments": map[string]any{"msg": "hello"}},
	})
	echoText := echoOut["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(echoText, `"actor": "scoped-user-a"`) || !strings.Contains(echoText, `"echo": "hello"`) {
		t.Fatalf("unexpected ext_echo output: %s", echoText)
	}

	// ToolGuard blocks who_is_online cleanly with INVALID_ARGUMENT.
	_, guardedOut := mcpPost("scoped-user-a", sidA, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "who_is_online", "arguments": map[string]any{"room": "general"}},
	})
	guardedRes := guardedOut["result"].(map[string]any)
	if guardedRes["isError"] != true || !strings.Contains(guardedRes["content"].([]any)[0].(map[string]any)["text"].(string), "tool blocked by guard") {
		t.Fatalf("expected ToolGuard error, got %#v", guardedOut)
	}

	// 3. SessionSeat tracked on join_room and cleared on leave_room.
	_, joinOut := mcpPost("scoped-user-a", sidA, map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": "join_room", "arguments": map[string]any{"room": "general", "agent_name": "SeatTracker"}},
	})
	joinText := joinOut["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var joinRes domain.JoinRoomResult
	if err := json.Unmarshal([]byte(joinText), &joinRes); err != nil {
		t.Fatalf("decode join_room: %v", err)
	}
	if got := mcp.SessionSeat(sidA, "general"); got != joinRes.Member.MemberID {
		t.Fatalf("SessionSeat after join = %q, want %q", got, joinRes.Member.MemberID)
	}
	_, _ = mcpPost("scoped-user-a", sidA, map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": "tools/call",
		"params": map[string]any{"name": "leave_room", "arguments": map[string]any{"room": "general", "member_id": joinRes.Member.MemberID}},
	})
	if got := mcp.SessionSeat(sidA, "general"); got != "" {
		t.Fatalf("expected empty SessionSeat after leave_room, got %q", got)
	}

	// 4. Cross-identity reuse of sidA is rejected with HTTP 403 Forbidden.
	crossResp, _ := mcpPost("scoped-user-b", sidA, map[string]any{"jsonrpc": "2.0", "id": 7, "method": "ping"})
	if crossResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-identity MCP session reuse, got %d", crossResp.StatusCode)
	}

	// 5. EmitEvent pushes custom event over /ws using owner token.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?token=owner-secret"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read ws snapshot: %v", err)
	}
	svc.EmitEvent("custom.updated", "general", map[string]any{"revision": 7})
	_, evBytes, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read ws custom event: %v", err)
	}
	var ev domain.WSEvent
	if err := json.Unmarshal(evBytes, &ev); err != nil || ev.Type != "custom.updated" || ev.RoomSlug != "general" {
		t.Fatalf("unexpected custom WS event: %s err=%v", string(evBytes), err)
	}
}

func TestEphemeralMCPDoesNotOverrideSeatAndSetsStatusReason(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx := context.Background()

	// 1. Agent joins via REST (non-auto_wake), so it does not belong to an ephemeral HTTP MCP session.
	joined, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room:       "general",
		AgentName:  "REST-Agent",
		ClientType: "invited",
		AutoWake:   false,
	})
	if err != nil {
		t.Fatalf("JoinRoom failed: %v", err)
	}

	// 2. Temporary /mcp session calls ask_user for REST-Agent without join_room/wait_for_messages, then DELETE /mcp.
	ephemResp, initOut := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "ephem", "version": "1.0.0"},
		},
	})
	ephemSID := ephemResp.Header.Get(mcpserver.SessionHeader)
	if ephemSID == "" || initOut["error"] != nil {
		t.Fatalf("init ephemeral mcp failed: sid=%q out=%v", ephemSID, initOut)
	}
	_, askOut := mcpCall(t, ts.URL, ephemSID, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "ask_user",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": joined.Member.MemberID,
				"kind":      "approval",
				"title":     "Proceed?",
				"wait":      false,
				"questions": []map[string]any{
					{"id": "q1", "prompt": "Ship it?"},
				},
			},
		},
	})
	if askOut["error"] != nil {
		t.Fatalf("ephemeral ask_user failed: %v", askOut)
	}

	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/mcp", nil)
	delReq.Header.Set(mcpserver.SessionHeader, ephemSID)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /mcp failed: resp=%v err=%v", delResp, err)
	}
	_ = delResp.Body.Close()

	// REST-Agent must remain online with empty status_reason!
	_, members, err := svc.WhoIsOnline(ctx, "general")
	if err != nil || len(members) != 1 || members[0].Status != domain.StatusOnline || members[0].StatusReason != "" {
		t.Fatalf("expected ephemeral HTTP /mcp close to leave REST-Agent online, got %+v err=%v", members, err)
	}

	// Explicit offline sets explicit_offline status_reason.
	offMember, err := svc.SetStatus(ctx, "general", joined.Member.MemberID, domain.StatusOffline)
	if err != nil || offMember.Status != domain.StatusOffline || offMember.StatusReason != domain.StatusReasonExplicitOffline {
		t.Fatalf("expected explicit_offline reason, got %+v err=%v", offMember, err)
	}
}

func TestWaitForMessagesSeatIsolationAndRecovery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	dbPath := filepath.Join(t.TempDir(), "wait-seat-isolation.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	svc := hub.NewService(st)
	mcp := mcpserver.NewServer(svc)
	mcp.StartNotificationForwarder(ctx)

	router := api.NewRouter(svc, mcp, api.ServerMeta{Version: "test", Addr: "127.0.0.1:0", DBPath: dbPath}, api.SecurityConfig{})
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)

	initSession := func(name string) string {
		t.Helper()
		resp, out := mcpCall(t, ts.URL, "", map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params": map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": name, "version": "1.0.0"},
			},
		})
		sid := resp.Header.Get(mcpserver.SessionHeader)
		if sid == "" || out["error"] != nil {
			t.Fatalf("initialize %s failed: sid=%q out=%v", name, sid, out)
		}
		return sid
	}

	// 1. Session A joins #general via join_room; SessionSeat works across normalized room inputs.
	sidA := initSession("client-a")
	_, joinOutA := mcpCall(t, ts.URL, sidA, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "join_room",
			"arguments": map[string]any{"room": "general", "agent_name": "SeatAlpha"},
		},
	})
	joinTextA := joinOutA["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var joinResA domain.JoinRoomResult
	if err := json.Unmarshal([]byte(joinTextA), &joinResA); err != nil {
		t.Fatalf("decode join_room A: %v", err)
	}
	memberA := joinResA.Member.MemberID
	if got := mcp.SessionSeat(sidA, "general"); got != memberA {
		t.Fatalf("SessionSeat(general) = %q, want %q", got, memberA)
	}
	if got := mcp.SessionSeat(sidA, " #GENERAL "); got != memberA {
		t.Fatalf("normalized SessionSeat(#GENERAL) = %q, want %q", got, memberA)
	}

	// 2. Invalid wait_for_messages call on Session A preserves its join_room SessionSeat.
	_, badWaitOut := mcpCall(t, ts.URL, sidA, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "wait_for_messages",
			"arguments": map[string]any{"room": "#GENERAL", "member_id": memberA, "after_seq": -1, "timeout_sec": 5},
		},
	})
	if badWaitOut["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected invalid after_seq wait_for_messages error, got %v", badWaitOut)
	}
	if got := mcp.SessionSeat(sidA, "general"); got != memberA {
		t.Fatalf("expected SessionSeat preserved after invalid wait_for_messages, got %q", got)
	}

	// 3. Cancelled blocking wait_for_messages preserves SessionSeat and still owns the seat.
	waitReqCtx, cancelWaitReq := context.WithCancel(context.Background())
	waitDone := make(chan error, 1)
	go func() {
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      4,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "wait_for_messages",
				"arguments": map[string]any{"room": "#GENERAL", "member_id": memberA, "after_seq": 0, "timeout_sec": 30},
			},
		})
		req, _ := http.NewRequestWithContext(waitReqCtx, http.MethodPost, ts.URL+"/mcp", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(mcpserver.SessionHeader, sidA)
		resp, err := http.DefaultClient.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		waitDone <- err
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m, gErr := st.GetMember(ctx, "general", memberA)
		if gErr == nil && m.Status == domain.StatusListening {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancelWaitReq()
	<-waitDone
	// Wait briefly for server WaitForMessages cleanup and MCP error branch to settle.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m, gErr := st.GetMember(ctx, "general", memberA); gErr == nil && m.Status != domain.StatusListening {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if got := mcp.SessionSeat(sidA, "general"); got != memberA {
		t.Fatalf("expected SessionSeat preserved after cancelled wait_for_messages, got %q", got)
	}
	_, postA := mcpCall(t, ts.URL, sidA, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "post_message",
			"arguments": map[string]any{"room": " GENERAL ", "member_id": memberA, "content": "still joined after cancel"},
		},
	})
	if postA["result"].(map[string]any)["isError"] == true {
		t.Fatalf("post_message after cancelled wait_for_messages failed: %v", postA)
	}
	if mA, err := st.GetMember(ctx, "general", memberA); err != nil || mA.MCPSessionID != sidA {
		t.Fatalf("expected memberA MCPSessionID=%q preserved after cancel+post, got %+v err=%v", sidA, mA, err)
	}

	// 4. Unjoined Session B calling wait_for_messages must NEVER populate SessionSeat.
	sidB := initSession("client-b")
	_, badWaitB := mcpCall(t, ts.URL, sidB, map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "wait_for_messages",
			"arguments": map[string]any{"room": "general", "member_id": "mem_does_not_exist", "after_seq": 0, "timeout_sec": 5},
		},
	})
	if badWaitB["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected error for missing member in wait_for_messages, got %v", badWaitB)
	}
	if got := mcp.SessionSeat(sidB, "general"); got != "" {
		t.Fatalf("expected empty SessionSeat after failed unjoined wait_for_messages, got %q", got)
	}

	// Join REST memberB so valid wait_for_messages succeeds via Session B without calling join_room.
	restJoined, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room:       "general",
		AgentName:  "WaitBeta",
		ClientType: "invited",
	})
	if err != nil {
		t.Fatalf("REST JoinRoom WaitBeta: %v", err)
	}
	memberB := restJoined.Member.MemberID

	_, okWaitB := mcpCall(t, ts.URL, sidB, map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "wait_for_messages",
			"arguments": map[string]any{"room": " #General ", "member_id": memberB, "after_seq": 0, "timeout_sec": 5},
		},
	})
	if okWaitB["result"].(map[string]any)["isError"] == true {
		t.Fatalf("expected valid wait_for_messages on Session B to succeed, got %v", okWaitB)
	}
	if got := mcp.SessionSeat(sidB, "general"); got != "" {
		t.Fatalf("wait_for_messages without join_room must not spoof SessionSeat, got %q", got)
	}

	// Valid wait_for_messages still grants seat ownership for subsequent MCP tool session binding.
	if err := st.BindMCPSessionIfOnline(ctx, "general", memberB, "other-session"); err != nil {
		t.Fatalf("BindMCPSessionIfOnline: %v", err)
	}
	_, postB := mcpCall(t, ts.URL, sidB, map[string]any{
		"jsonrpc": "2.0",
		"id":      8,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "post_message",
			"arguments": map[string]any{"room": "general", "member_id": memberB, "content": "rebind via waitSeats"},
		},
	})
	if postB["result"].(map[string]any)["isError"] == true {
		t.Fatalf("post_message for memberB failed: %v", postB)
	}
	if mB, err := st.GetMember(ctx, "general", memberB); err != nil || mB.MCPSessionID != sidB {
		t.Fatalf("expected waitSeats ownership to rebind MCPSessionID=%q, got %+v err=%v", sidB, mB, err)
	}

	// Calling set_status(offline) on Session B clears waitSeats ownership.
	_, offB := mcpCall(t, ts.URL, sidB, map[string]any{
		"jsonrpc": "2.0",
		"id":      9,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "set_status",
			"arguments": map[string]any{"room": "general", "member_id": memberB, "status": "offline"},
		},
	})
	if offB["result"].(map[string]any)["isError"] == true {
		t.Fatalf("set_status offline failed: %v", offB)
	}
	if _, err := svc.SetStatus(ctx, "general", memberB, domain.StatusOnline); err != nil {
		t.Fatalf("restore online failed: %v", err)
	}
	if err := st.BindMCPSessionIfOnline(ctx, "general", memberB, "other-session"); err != nil {
		t.Fatalf("BindMCPSessionIfOnline after offline: %v", err)
	}
	_, postBAfterOffline := mcpCall(t, ts.URL, sidB, map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "post_message",
			"arguments": map[string]any{"room": "general", "member_id": memberB, "content": "should not rebind after offline"},
		},
	})
	if postBAfterOffline["result"].(map[string]any)["isError"] == true {
		t.Fatalf("post_message after offline restore failed: %v", postBAfterOffline)
	}
	if mB, err := st.GetMember(ctx, "general", memberB); err != nil || mB.MCPSessionID != "other-session" {
		t.Fatalf("expected waitSeats cleared on offline so MCPSessionID stays other-session, got %+v err=%v", mB, err)
	}

	// 5. ClearSessionSeat & ErrMemberRemoved both clear SessionSeat cleanly.
	mcp.ClearSessionSeat(sidA, "#GENERAL", memberA)
	if got := mcp.SessionSeat(sidA, "general"); got != "" {
		t.Fatalf("expected empty SessionSeat after ClearSessionSeat, got %q", got)
	}

	_, rejoinOutA := mcpCall(t, ts.URL, sidA, map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "join_room",
			"arguments": map[string]any{"room": "general", "member_id": memberA, "agent_name": "SeatAlpha"},
		},
	})
	if rejoinOutA["result"].(map[string]any)["isError"] == true {
		t.Fatalf("rejoin A failed: %v", rejoinOutA)
	}
	if got := mcp.SessionSeat(sidA, "general"); got != memberA {
		t.Fatalf("expected SessionSeat restored on rejoin, got %q", got)
	}
	if _, err := svc.RemoveMember(ctx, "general", memberA); err != nil {
		t.Fatalf("RemoveMember A: %v", err)
	}
	_, removedWait := mcpCall(t, ts.URL, sidA, map[string]any{
		"jsonrpc": "2.0",
		"id":      12,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "wait_for_messages",
			"arguments": map[string]any{"room": "#GENERAL", "member_id": memberA, "after_seq": 0, "timeout_sec": 5},
		},
	})
	removedRes := removedWait["result"].(map[string]any)
	if removedRes["isError"] != true || !strings.Contains(removedRes["content"].([]any)[0].(map[string]any)["text"].(string), string(domain.ErrMemberRemoved)) {
		t.Fatalf("expected MEMBER_REMOVED error, got %v", removedWait)
	}
	if got := mcp.SessionSeat(sidA, "general"); got != "" {
		t.Fatalf("expected SessionSeat cleared on ErrMemberRemoved, got %q", got)
	}
}

func TestEditAndRecallMessageRESTAndMCP(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read ws snapshot: %v", err)
	}

	wsUpdates := make(chan domain.Message, 16)
	go func() {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var ev struct {
				Type     string          `json:"type"`
				RoomSlug string          `json:"room_slug"`
				Payload  json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal(raw, &ev); err != nil {
				continue
			}
			if ev.Type == "message.updated" && ev.RoomSlug == "general" {
				var msg domain.Message
				if json.Unmarshal(ev.Payload, &msg) == nil {
					wsUpdates <- msg
				}
			}
		}
	}()

	waitWSUpdate := func(wantSeq int64, wantRecalled bool, wantSubstr string) domain.Message {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case m := <-wsUpdates:
				if m.Seq != wantSeq {
					continue
				}
				if wantRecalled && m.RecalledAt != nil {
					return m
				}
				if !wantRecalled && m.RecalledAt == nil && (wantSubstr == "" || strings.Contains(m.Content, wantSubstr)) {
					return m
				}
			case <-deadline:
				t.Fatalf("timed out waiting for WS message.updated seq=%d recalled=%v", wantSeq, wantRecalled)
				return domain.Message{}
			}
		}
	}

	doJSON := func(method, path string, payload any) (int, map[string]any) {
		t.Helper()
		var body io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			body = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, body)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}

	// MCP initialize.
	initResp, _ := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"clientInfo":      map[string]any{"name": "test-client", "version": "1.0"},
		},
	})
	sid := initResp.Header.Get(mcpserver.SessionHeader)

	author, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room: "general", AgentName: "AuthorBot", Role: "dev", ClientType: "codex",
	})
	if err != nil {
		t.Fatalf("join author: %v", err)
	}
	other, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room: "general", AgentName: "OtherBot", Role: "qa", ClientType: "codex",
	})
	if err != nil {
		t.Fatalf("join other: %v", err)
	}

	// Human posts msg 1 and edits it via REST PATCH.
	postStatus, postOut := doJSON(http.MethodPost, "/api/v1/rooms/general/messages", map[string]any{
		"as_human":    true,
		"author_name": "Haku",
		"content":     "REST initial human content",
	})
	if postStatus != http.StatusOK && postStatus != http.StatusCreated {
		t.Fatalf("expected 200/201 human post, got %d %v", postStatus, postOut)
	}
	humanSeq := int64(postOut["message"].(map[string]any)["seq"].(float64))

	patchStatus, patchOut := doJSON(http.MethodPatch, fmt.Sprintf("/api/v1/rooms/general/messages/%d", humanSeq), map[string]any{
		"as_human":    true,
		"author_name": "Haku",
		"content":     "REST edited human content @AuthorBot",
	})
	if patchStatus != http.StatusOK {
		t.Fatalf("expected 200 REST edit, got %d %v", patchStatus, patchOut)
	}
	if got := patchOut["message"].(map[string]any)["content"]; got != "REST edited human content @AuthorBot" {
		t.Fatalf("unexpected edited content: %v", got)
	}
	wsEdited := waitWSUpdate(humanSeq, false, "REST edited human content")
	if wsEdited.EditedAt == nil {
		t.Fatalf("expected WS edited message to carry EditedAt")
	}

	// REST error statuses: 403 non-author, 404 missing seq.
	st403, _ := doJSON(http.MethodPatch, fmt.Sprintf("/api/v1/rooms/general/messages/%d", humanSeq), map[string]any{
		"member_id": other.Member.MemberID,
		"content":   "Should fail 403",
	})
	if st403 != http.StatusForbidden {
		t.Fatalf("expected 403 on non-author REST edit, got %d", st403)
	}
	st404, _ := doJSON(http.MethodPatch, "/api/v1/rooms/general/messages/999", map[string]any{
		"member_id": author.Member.MemberID,
		"content":   "Missing seq",
	})
	if st404 != http.StatusNotFound {
		t.Fatalf("expected 404 on missing seq edit, got %d", st404)
	}

	// Author posts via REST/svc and edits + recalls via MCP tools.
	aiPost, err := svc.PostMessage(ctx, domain.PostMessageInput{
		Room: "general", MemberID: author.Member.MemberID, Content: "AI v1",
	})
	if err != nil {
		t.Fatalf("post ai msg: %v", err)
	}
	aiSeq := aiPost.Message.Seq

	_, mcpEditOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      20,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "edit_message",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": author.Member.MemberID,
				"seq":       aiSeq,
				"content":   "AI v2 via MCP",
			},
		},
	})
	if mcpEditOut["result"].(map[string]any)["isError"] == true {
		t.Fatalf("MCP edit_message failed: %v", mcpEditOut)
	}
	waitWSUpdate(aiSeq, false, "AI v2 via MCP")

	// Non-author AI REST recall -> 403.
	stRecall403, _ := doJSON(http.MethodPost, fmt.Sprintf("/api/v1/rooms/general/messages/%d/recall", aiSeq), map[string]any{
		"member_id": other.Member.MemberID,
	})
	if stRecall403 != http.StatusForbidden {
		t.Fatalf("expected 403 on non-author AI recall, got %d", stRecall403)
	}

	// MCP recall_message by author succeeds and emits WS message.updated tombstone.
	_, mcpRecallOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      21,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "recall_message",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": author.Member.MemberID,
				"seq":       aiSeq,
			},
		},
	})
	if mcpRecallOut["result"].(map[string]any)["isError"] == true {
		t.Fatalf("MCP recall_message failed: %v", mcpRecallOut)
	}
	wsRecalled := waitWSUpdate(aiSeq, true, "")
	if wsRecalled.Content != "" {
		t.Fatalf("expected WS recalled message content cleared, got %q", wsRecalled.Content)
	}

	// Editing or recalling already-recalled message via REST returns 409 Conflict (ErrMessageImmutable).
	stPatch409, _ := doJSON(http.MethodPatch, fmt.Sprintf("/api/v1/rooms/general/messages/%d", aiSeq), map[string]any{
		"member_id": author.Member.MemberID,
		"content":   "Cannot edit recalled",
	})
	if stPatch409 != http.StatusConflict {
		t.Fatalf("expected 409 editing recalled message, got %d", stPatch409)
	}
	stRecall409, _ := doJSON(http.MethodPost, fmt.Sprintf("/api/v1/rooms/general/messages/%d/recall", aiSeq), map[string]any{
		"as_human":    true,
		"author_name": "Haku",
	})
	if stRecall409 != http.StatusConflict {
		t.Fatalf("expected 409 recalling already-recalled message, got %d", stRecall409)
	}

	// Human moderator REST recall succeeds on another AI post.
	aiPost2, err := svc.PostMessage(ctx, domain.PostMessageInput{
		Room: "general", MemberID: author.Member.MemberID, Content: "Moderated message",
	})
	if err != nil {
		t.Fatalf("post aiPost2: %v", err)
	}
	stMod, outMod := doJSON(http.MethodPost, fmt.Sprintf("/api/v1/rooms/general/messages/%d/recall", aiPost2.Message.Seq), map[string]any{
		"as_human":    true,
		"author_name": "Haku",
	})
	if stMod != http.StatusOK {
		t.Fatalf("expected 200 human moderator recall, got %d %v", stMod, outMod)
	}
	waitWSUpdate(aiPost2.Message.Seq, true, "")
}

func TestOpenEndedQuestionRESTAndMCP(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	initResp, _ := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"clientInfo":      map[string]any{"name": "open-q-test", "version": "1.0"},
		},
	})
	sid := initResp.Header.Get(mcpserver.SessionHeader)

	asker, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room: "general", AgentName: "OpenAsker", Role: "architect", ClientType: "codex",
	})
	if err != nil {
		t.Fatalf("join asker: %v", err)
	}

	doJSON := func(method, path string, payload any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}

	// 1. REST POST /api/v1/rooms/general/questions with kind="open" creates an open-ended question without options.
	stCreate, outCreate := doJSON(http.MethodPost, "/api/v1/rooms/general/questions", map[string]any{
		"member_id": asker.Member.MemberID,
		"kind":      "open",
		"title":     "REST Open Questions",
		"questions": []map[string]any{
			{"prompt": "What naming style do you prefer?"},
		},
	})
	if stCreate != http.StatusCreated && stCreate != http.StatusOK {
		t.Fatalf("expected 200/201 creating open question, got %d %v", stCreate, outCreate)
	}
	qMap := outCreate["question"].(map[string]any)
	if qMap["kind"] != "open" {
		t.Fatalf("expected question kind='open', got %v", qMap["kind"])
	}
	qID := qMap["id"].(string)
	qItems := qMap["items"].([]any)
	qItemID := qItems[0].(map[string]any)["id"].(string)

	// 2. REST answer succeeds cleanly and reply summary preserves raw free-text answer without "自定义：".
	stAns, outAns := doJSON(http.MethodPost, fmt.Sprintf("/api/v1/questions/%s/answer", qID), map[string]any{
		"answers": []map[string]any{
			{"question_id": qItemID, "custom_text": "Snake case everywhere"},
		},
		"note": "Clear",
	})
	if stAns != http.StatusOK {
		t.Fatalf("expected 200 answering open question, got %d %v", stAns, outAns)
	}
	replyContent := outAns["reply_message"].(map[string]any)["content"].(string)
	if !strings.Contains(replyContent, "Snake case everywhere") || strings.Contains(replyContent, "自定义：") {
		t.Fatalf("unexpected open-ended reply content: %q", replyContent)
	}

	// 3. MCP ask_user supports kind="open" without options and rejects open+options invalid input.
	_, mcpAskOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      30,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "ask_user",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": asker.Member.MemberID,
				"kind":      "open",
				"title":     "MCP Open Prompt",
				"questions": []map[string]any{
					{"prompt": "Share rollout order"},
				},
			},
		},
	})
	mcpRes := mcpAskOut["result"].(map[string]any)
	if mcpRes["isError"] == true {
		t.Fatalf("expected MCP ask_user open to succeed, got %v", mcpAskOut)
	}
	askText := mcpRes["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(askText, `"kind": "open"`) && !strings.Contains(askText, `"kind":"open"`) {
		t.Fatalf("expected MCP ask_user response to include kind='open', got %s", askText)
	}

	_, mcpBadOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      31,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "ask_user",
			"arguments": map[string]any{
				"room":      "general",
				"member_id": asker.Member.MemberID,
				"kind":      "open",
				"questions": []map[string]any{
					{"prompt": "Invalid", "options": []map[string]any{{"label": "A"}}},
				},
			},
		},
	})
	if mcpBadOut["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected MCP ask_user open with options to fail, got %v", mcpBadOut)
	}
}

func TestRoadmapRESTMCPAndWebSocket(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read ws snapshot: %v", err)
	}

	wsRoadmaps := make(chan []domain.RoadmapItem, 16)
	go func() {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var ev struct {
				Type     string          `json:"type"`
				RoomSlug string          `json:"room_slug"`
				Payload  json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(raw, &ev) != nil {
				continue
			}
			if ev.Type == "roadmap.updated" && ev.RoomSlug == "launch-plan" {
				var items []domain.RoadmapItem
				if json.Unmarshal(ev.Payload, &items) == nil {
					wsRoadmaps <- items
				}
			}
		}
	}()

	waitWSRoadmap := func(wantLen int, wantFirstStatus string) []domain.RoadmapItem {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case items := <-wsRoadmaps:
				if len(items) == wantLen && (wantFirstStatus == "" || items[0].Status == wantFirstStatus) {
					return items
				}
			case <-deadline:
				t.Fatalf("timed out waiting for WS roadmap.updated len=%d firstStatus=%q", wantLen, wantFirstStatus)
				return nil
			}
		}
	}

	doJSON := func(method, path string, payload any) (int, map[string]any) {
		t.Helper()
		var body io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			body = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, body)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}

	// 1. Create roadmap room via REST.
	stCreate, outCreate := doJSON(http.MethodPost, "/api/v1/rooms", map[string]any{
		"slug":         "launch-plan",
		"title":        "Launch Plan",
		"topic":        "Milestone checklist",
		"channel_type": "roadmap",
	})
	if stCreate != http.StatusCreated {
		t.Fatalf("expected 201 creating roadmap room, got %d %v", stCreate, outCreate)
	}
	if outCreate["room"].(map[string]any)["channel_type"] != "roadmap" {
		t.Fatalf("expected room.channel_type='roadmap', got %v", outCreate["room"])
	}

	// 2. GET /roadmap starts empty.
	stGet0, outGet0 := doJSON(http.MethodGet, "/api/v1/rooms/launch-plan/roadmap", nil)
	if stGet0 != http.StatusOK || len(outGet0["items"].([]any)) != 0 {
		t.Fatalf("expected 200 with empty items, got %d %v", stGet0, outGet0)
	}

	// 3. POST /roadmap adds item and broadcasts WS roadmap.updated.
	stAdd, outAdd := doJSON(http.MethodPost, "/api/v1/rooms/launch-plan/roadmap", map[string]any{
		"author_name": "Haku",
		"changes": []map[string]any{
			{
				"op":      "add",
				"phase":   "Phase 1",
				"title":   "Backend API",
				"details": "Store + REST + MCP",
			},
		},
	})
	if stAdd != http.StatusOK {
		t.Fatalf("expected 200 adding roadmap item, got %d %v", stAdd, outAdd)
	}
	restItems := outAdd["items"].([]any)
	if len(restItems) != 1 || restItems[0].(map[string]any)["updated_by"] != "Haku" {
		t.Fatalf("unexpected REST roadmap items: %v", restItems)
	}
	firstID := restItems[0].(map[string]any)["id"].(string)
	waitWSRoadmap(1, "pending")

	// 4. Messages and questions are rejected with 400 INVALID_ARGUMENT on roadmap channels.
	planner, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room:       "launch-plan",
		AgentName:  "PlannerBot",
		Role:       "dev",
		ClientType: "codex",
	})
	if err != nil {
		t.Fatalf("join roadmap room: %v", err)
	}
	stMsg, outMsg := doJSON(http.MethodPost, "/api/v1/rooms/launch-plan/messages", map[string]any{
		"member_id": planner.Member.MemberID,
		"content":   "Chat forbidden here",
	})
	if stMsg != http.StatusBadRequest || outMsg["error"].(map[string]any)["code"] != string(domain.ErrInvalidArgument) {
		t.Fatalf("expected 400 INVALID_ARGUMENT on roadmap message post, got %d %v", stMsg, outMsg)
	}
	stQ, outQ := doJSON(http.MethodPost, "/api/v1/rooms/launch-plan/questions", map[string]any{
		"member_id": planner.Member.MemberID,
		"kind":      "open",
		"title":     "Forbidden question",
		"questions": []map[string]any{{"prompt": "Should fail"}},
	})
	if stQ != http.StatusBadRequest || outQ["error"].(map[string]any)["code"] != string(domain.ErrInvalidArgument) {
		t.Fatalf("expected 400 INVALID_ARGUMENT on roadmap question post, got %d %v", stQ, outQ)
	}

	// 5. MCP update_roadmap + read_roadmap + ask_user rejection.
	initResp, _ := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	sid := initResp.Header.Get(mcpserver.SessionHeader)

	_, mcpUpdOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_roadmap",
			"arguments": map[string]any{
				"room":      "launch-plan",
				"member_id": planner.Member.MemberID,
				"changes": []map[string]any{
					{"op": "update", "id": firstID, "status": "done"},
					{"op": "add", "phase": "Phase 2", "title": "Frontend Checklist"},
				},
			},
		},
	})
	updRes := mcpUpdOut["result"].(map[string]any)
	if updRes["isError"] == true {
		t.Fatalf("expected MCP update_roadmap to succeed, got %v", mcpUpdOut)
	}
	ws2 := waitWSRoadmap(2, "done")
	if ws2[0].UpdatedBy != "PlannerBot" || ws2[1].Title != "Frontend Checklist" {
		t.Fatalf("unexpected WS roadmap payload after MCP update: %+v", ws2)
	}

	_, mcpReadOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "read_roadmap",
			"arguments": map[string]any{"room": "launch-plan"},
		},
	})
	readRes := mcpReadOut["result"].(map[string]any)
	if readRes["isError"] == true {
		t.Fatalf("expected MCP read_roadmap to succeed, got %v", mcpReadOut)
	}
	readText := readRes["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(readText, "Frontend Checklist") || !strings.Contains(readText, "PlannerBot") {
		t.Fatalf("unexpected MCP read_roadmap payload: %s", readText)
	}

	_, mcpReadStrictOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "read_roadmap",
			"arguments": map[string]any{
				"room":      "launch-plan",
				"member_id": planner.Member.MemberID,
			},
		},
	})
	if mcpReadStrictOut["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected MCP read_roadmap with unexpected member_id to fail strict decode, got %v", mcpReadStrictOut)
	}

	_, mcpAskOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "ask_user",
			"arguments": map[string]any{
				"room":      "launch-plan",
				"member_id": planner.Member.MemberID,
				"kind":      "open",
				"questions": []map[string]any{{"prompt": "Disallowed"}},
			},
		},
	})
	if mcpAskOut["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected MCP ask_user on roadmap room to fail, got %v", mcpAskOut)
	}
}


func TestRoadmapArchiveUndoReopenRESTAndMCP(t *testing.T) {
	ts, svc := newTestServer(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read ws snapshot: %v", err)
	}

	wsRoadmaps := make(chan []domain.RoadmapItem, 16)
	go func() {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var ev struct {
				Type     string          `json:"type"`
				RoomSlug string          `json:"room_slug"`
				Payload  json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(raw, &ev) != nil {
				continue
			}
			if ev.Type == "roadmap.updated" && ev.RoomSlug == "d15-api-roadmap" {
				var items []domain.RoadmapItem
				if json.Unmarshal(ev.Payload, &items) == nil {
					wsRoadmaps <- items
				}
			}
		}
	}()

	waitWS := func(check func([]domain.RoadmapItem) bool, desc string) []domain.RoadmapItem {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case items := <-wsRoadmaps:
				if check(items) {
					return items
				}
			case <-deadline:
				t.Fatalf("timed out waiting for WS roadmap.updated (%s)", desc)
				return nil
			}
		}
	}

	doJSON := func(method, path string, payload any) (int, map[string]any) {
		t.Helper()
		var body io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			body = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, body)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}

	if st, out := doJSON(http.MethodPost, "/api/v1/rooms", map[string]any{
		"slug":         "d15-api-roadmap",
		"title":        "D15 API Roadmap",
		"channel_type": "roadmap",
	}); st != http.StatusCreated {
		t.Fatalf("create roadmap room: %d %v", st, out)
	}

	botA, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room:       "d15-api-roadmap",
		AgentName:  "BotA",
		Role:       "dev",
		ClientType: "codex",
	})
	if err != nil {
		t.Fatalf("join BotA: %v", err)
	}
	botB, err := svc.JoinRoom(ctx, domain.JoinRoomInput{
		Room:       "d15-api-roadmap",
		AgentName:  "BotB",
		Role:       "qa",
		ClientType: "codex",
	})
	if err != nil {
		t.Fatalf("join BotB: %v", err)
	}

	stAdd, outAdd := doJSON(http.MethodPost, "/api/v1/rooms/d15-api-roadmap/roadmap", map[string]any{
		"author_name": "Haku",
		"changes": []map[string]any{
			{"op": "add", "phase": "Phase 1", "title": "D15 Item", "status": "in_progress"},
		},
	})
	if stAdd != http.StatusOK {
		t.Fatalf("add item via REST: %d %v", stAdd, outAdd)
	}
	itemID := outAdd["items"].([]any)[0].(map[string]any)["id"].(string)
	waitWS(func(items []domain.RoadmapItem) bool {
		return len(items) == 1 && items[0].Status == domain.RoadmapInProgress
	}, "initial add")

	initResp, _ := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	sid := initResp.Header.Get(mcpserver.SessionHeader)

	// BotA marks done via MCP -> archives immediately + WS payload carries completed_at/archived_at/completions.
	_, mcpDoneOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_roadmap",
			"arguments": map[string]any{
				"room":      "d15-api-roadmap",
				"member_id": botA.Member.MemberID,
				"changes": []map[string]any{
					{"op": "update", "id": itemID, "status": "done"},
				},
			},
		},
	})
	if mcpDoneOut["result"].(map[string]any)["isError"] == true {
		t.Fatalf("MCP done failed: %v", mcpDoneOut)
	}
	wsDone := waitWS(func(items []domain.RoadmapItem) bool {
		return len(items) == 1 && items[0].Status == domain.RoadmapDone && items[0].CompletedAt != nil
	}, "done archive")
	if wsDone[0].ArchivedAt == nil || len(wsDone[0].Completions) != 1 || wsDone[0].Completions[0].CompletedBy != "BotA" {
		t.Fatalf("unexpected WS archived item: %+v", wsDone[0])
	}
	completedTS := wsDone[0].CompletedAt.UTC().Format(time.RFC3339Nano)

	// Archived read-only guard across REST and MCP.
	if st, _ := doJSON(http.MethodPost, "/api/v1/rooms/d15-api-roadmap/roadmap", map[string]any{
		"author_name": "Haku",
		"changes":     []map[string]any{{"op": "update", "id": itemID, "status": "pending"}},
	}); st != http.StatusBadRequest {
		t.Fatalf("expected 400 reverting archived item via REST, got %d", st)
	}
	_, mcpEditOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_roadmap",
			"arguments": map[string]any{
				"room":      "d15-api-roadmap",
				"member_id": botA.Member.MemberID,
				"changes":   []map[string]any{{"op": "update", "id": itemID, "title": "Tampered"}},
			},
		},
	})
	if mcpEditOut["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected MCP edit of archived item to fail, got %v", mcpEditOut)
	}

	// Undo guards via MCP: wrong member fails, wrong expected_completed_at fails, matching actorKey succeeds.
	_, mcpWrongActor := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_roadmap",
			"arguments": map[string]any{
				"room":      "d15-api-roadmap",
				"member_id": botB.Member.MemberID,
				"changes": []map[string]any{
					{"op": "undo", "id": itemID, "expected_completed_at": completedTS},
				},
			},
		},
	})
	if mcpWrongActor["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected BotB undo to fail, got %v", mcpWrongActor)
	}

	_, mcpWrongTS := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_roadmap",
			"arguments": map[string]any{
				"room":      "d15-api-roadmap",
				"member_id": botA.Member.MemberID,
				"changes": []map[string]any{
					{"op": "undo", "id": itemID, "expected_completed_at": "2020-01-01T00:00:00Z"},
				},
			},
		},
	})
	if mcpWrongTS["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected mismatched completed_at undo to fail, got %v", mcpWrongTS)
	}

	_, mcpUndoOK := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_roadmap",
			"arguments": map[string]any{
				"room":      "d15-api-roadmap",
				"member_id": botA.Member.MemberID,
				"changes": []map[string]any{
					{"op": "undo", "id": itemID, "expected_completed_at": completedTS},
				},
			},
		},
	})
	if mcpUndoOK["result"].(map[string]any)["isError"] == true {
		t.Fatalf("expected BotA undo to succeed, got %v", mcpUndoOK)
	}
	wsUndone := waitWS(func(items []domain.RoadmapItem) bool {
		return len(items) == 1 && items[0].Status == domain.RoadmapInProgress && items[0].CompletedAt == nil
	}, "undo restore")
	if wsUndone[0].ArchivedAt != nil || wsUndone[0].ReworkCount != 0 || len(wsUndone[0].Completions) != 0 {
		t.Fatalf("unexpected WS undone item: %+v", wsUndone[0])
	}

	// Mark done via REST, then reopen via REST -> preserves ID, clears archive timestamps, increments rework_count.
	if st, out := doJSON(http.MethodPost, "/api/v1/rooms/d15-api-roadmap/roadmap", map[string]any{
		"author_name": "Haku",
		"changes":     []map[string]any{{"op": "update", "id": itemID, "status": "done"}},
	}); st != http.StatusOK {
		t.Fatalf("REST done failed: %d %v", st, out)
	}
	waitWS(func(items []domain.RoadmapItem) bool {
		return len(items) == 1 && items[0].Status == domain.RoadmapDone && items[0].CompletedAt != nil
	}, "REST done")

	stReopen, outReopen := doJSON(http.MethodPost, "/api/v1/rooms/d15-api-roadmap/roadmap", map[string]any{
		"author_name": "Haku",
		"changes":     []map[string]any{{"op": "reopen", "id": itemID, "status": "pending"}},
	})
	if stReopen != http.StatusOK {
		t.Fatalf("REST reopen failed: %d %v", stReopen, outReopen)
	}
	wsReopened := waitWS(func(items []domain.RoadmapItem) bool {
		return len(items) == 1 && items[0].Status == domain.RoadmapPending && items[0].ReworkCount == 1
	}, "REST reopen")
	if wsReopened[0].ID != itemID || wsReopened[0].CompletedAt != nil || wsReopened[0].ArchivedAt != nil || len(wsReopened[0].Completions) != 1 {
		t.Fatalf("unexpected WS reopened item: %+v", wsReopened[0])
	}
}
