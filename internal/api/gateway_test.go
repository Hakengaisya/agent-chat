package api_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/agent-chat/agent-chat/internal/api"
	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/hub"
	"github.com/agent-chat/agent-chat/internal/mcpserver"
	"github.com/agent-chat/agent-chat/internal/store"
)

func newGatewayTestServer(t *testing.T, token string, allowNonLoopback bool, allowedOrigins []string) (*httptest.Server, *hub.Service) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "gateway.db")
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	svc := hub.NewService(st)
	mcp := mcpserver.NewServer(svc)
	ctx, cancel := context.WithCancel(context.Background())
	mcp.StartNotificationForwarder(ctx)

	router := api.NewRouter(svc, mcp, api.ServerMeta{
		Version:          "test",
		Addr:             "127.0.0.1:0",
		DBPath:           dbPath,
		TokenRequired:    token != "",
		AllowNonLoopback: allowNonLoopback,
		AllowedOrigins:   allowedOrigins,
	}, api.SecurityConfig{
		Token:            token,
		AllowNonLoopback: allowNonLoopback,
		AllowedOrigins:   allowedOrigins,
	})
	ts := httptest.NewServer(router)
	t.Cleanup(func() {
		cancel()
		ts.Close()
		_ = st.Close()
	})
	return ts, svc
}

func readRawHTTP(t *testing.T, method, url, acceptEncoding string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	// Disable Go stdlib transparent gzip decompression so we observe raw Content-Encoding & bytes.
	client := &http.Client{
		Transport: &http.Transport{DisableCompression: true},
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do request %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, body
}

func TestGzipMiddlewareCompressionAndBypass(t *testing.T) {
	ts, svc := newGatewayTestServer(t, "", false, nil)
	ctx := context.Background()

	// Seed large JSON payload (> 1 KiB).
	for i := 0; i < 20; i++ {
		if _, err := svc.PostHumanMessage(ctx, "general", "Haku", strings.Repeat("gateway-compress-check-", 10)+fmt.Sprintf(" #%d", i), domain.KindChat, nil, nil, "", domain.ReviewNone, nil); err != nil {
			t.Fatalf("seed message: %v", err)
		}
	}

	respGz, wireGz := readRawHTTP(t, http.MethodGet, ts.URL+"/api/v1/rooms/general/messages?tail=true&limit=50", "gzip")
	if respGz.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", respGz.StatusCode)
	}
	if gotEnc := respGz.Header.Get("Content-Encoding"); gotEnc != "gzip" {
		t.Fatalf("expected Content-Encoding=gzip, got %q", gotEnc)
	}
	if vary := strings.Join(respGz.Header.Values("Vary"), ", "); !strings.Contains(strings.ToLower(vary), "accept-encoding") {
		t.Fatalf("expected Vary to include Accept-Encoding, got %q", vary)
	}

	zr, err := gzip.NewReader(bytes.NewReader(wireGz))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	decoded, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil {
		t.Fatalf("gunzip read: %v", err)
	}
	if len(wireGz) >= len(decoded) {
		t.Fatalf("expected compressed wire (%d) < decoded (%d)", len(wireGz), len(decoded))
	}
	var parsed domain.ReadMessagesResult
	if err := json.Unmarshal(decoded, &parsed); err != nil || len(parsed.Messages) != 20 {
		t.Fatalf("unexpected decoded payload: err=%v len=%d", err, len(parsed.Messages))
	}

	// Small response (< 1 KiB) must stay uncompressed.
	respSmall, _ := readRawHTTP(t, http.MethodGet, ts.URL+"/healthz", "gzip")
	if enc := respSmall.Header.Get("Content-Encoding"); enc != "" {
		t.Fatalf("expected empty Content-Encoding on small /healthz, got %q", enc)
	}

	// Explicit gzip;q=0 must skip compression.
	respQ0, _ := readRawHTTP(t, http.MethodGet, ts.URL+"/api/v1/rooms/general/messages?tail=true&limit=50", "gzip;q=0")
	if enc := respQ0.Header.Get("Content-Encoding"); enc != "" {
		t.Fatalf("expected empty Content-Encoding for gzip;q=0, got %q", enc)
	}

	// Direct middleware tests for skipped paths and content types (/mcp, /attachments/, /wait, text/event-stream, binary).
	largePayload := strings.Repeat("A", 4096)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mcp", "/mcp/sse":
			w.Header().Set("Content-Type", "text/event-stream")
		case "/api/v1/rooms/general/attachments/att_1/file":
			w.Header().Set("Content-Type", "application/octet-stream")
		case "/api/v1/rooms/general/wait":
			w.Header().Set("Content-Type", "application/json")
		default:
			w.Header().Set("Content-Type", "text/event-stream")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(largePayload))
	})
	wrapped := httptest.NewServer(api.GzipMiddleware(inner))
	defer wrapped.Close()

	for _, skipPath := range []string{
		"/mcp",
		"/mcp/sse",
		"/api/v1/rooms/general/attachments/att_1/file",
		"/api/v1/rooms/general/wait",
		"/custom-sse",
	} {
		respSkip, rawSkip := readRawHTTP(t, http.MethodGet, wrapped.URL+skipPath, "gzip")
		if enc := respSkip.Header.Get("Content-Encoding"); enc != "" {
			t.Fatalf("expected no gzip for %s, got Content-Encoding=%q", skipPath, enc)
		}
		if string(rawSkip) != largePayload {
			t.Fatalf("unexpected body mutation on skipped path %s", skipPath)
		}
	}
}

func TestAllowedOriginsHTTPAndWS(t *testing.T) {
	ts, _ := newGatewayTestServer(t, "", true, []string{
		"https://app.example.com:443",
		"https://*.corp.example.com",
	})

	checkHTTP := func(origin string, wantCode int) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/rooms", nil)
		req.Header.Set("Origin", origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("http origin %s failed: %v", origin, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != wantCode {
			t.Fatalf("origin %s: got HTTP %d, want %d", origin, resp.StatusCode, wantCode)
		}
	}

	checkHTTP("https://app.example.com", http.StatusOK)
	checkHTTP("https://portal.corp.example.com", http.StatusOK)
	checkHTTP("http://app.example.com", http.StatusForbidden)
	checkHTTP("https://app.example.com:8443", http.StatusForbidden)
	checkHTTP("https://evil.example.com", http.StatusForbidden)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	_, badResp, badErr := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"https://evil.example.com"}},
	})
	if badErr == nil || (badResp != nil && badResp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected 403 WS rejection for disallowed origin, got err=%v resp=%v", badErr, badResp)
	}

	conn, _, okErr := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"https://app.example.com"}},
	})
	if okErr != nil {
		t.Fatalf("expected allowed origin WS dial success, got %v", okErr)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

func TestWebSocketReconnectReplayAndResync(t *testing.T) {
	ts, svc := newGatewayTestServer(t, "", false, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	conn1, _, err := websocket.Dial(ctx, wsBase, nil)
	if err != nil {
		t.Fatalf("dial 1: %v", err)
	}

	_, snapBytes, err := conn1.Read(ctx)
	if err != nil {
		t.Fatalf("read snap1: %v", err)
	}
	var snap1 struct {
		Type    string `json:"type"`
		Payload struct {
			BootID   string `json:"boot_id"`
			EventSeq uint64 `json:"event_seq"`
			Resync   bool   `json:"resync"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(snapBytes, &snap1); err != nil {
		t.Fatalf("unmarshal snap1: %v", err)
	}
	if snap1.Type != "snapshot" || snap1.Payload.BootID == "" || snap1.Payload.Resync {
		t.Fatalf("unexpected initial snapshot: %+v", snap1)
	}

	if _, err := svc.PostHumanMessage(ctx, "general", "Haku", "Online message 1", domain.KindChat, nil, nil, "", domain.ReviewNone, nil); err != nil {
		t.Fatalf("post m1: %v", err)
	}
	var cursorSeq uint64
	for i := 0; i < 6; i++ {
		_, b, err := conn1.Read(ctx)
		if err != nil {
			t.Fatalf("read ev1: %v", err)
		}
		var ev struct {
			Seq  uint64 `json:"seq"`
			Type string `json:"type"`
		}
		_ = json.Unmarshal(b, &ev)
		if ev.Seq > cursorSeq {
			cursorSeq = ev.Seq
		}
		if ev.Type == "message.created" {
			break
		}
	}
	_ = conn1.Close(websocket.StatusNormalClosure, "")

	// Post 2 messages while disconnected.
	if _, err := svc.PostHumanMessage(ctx, "general", "Haku", "Offline missed 1", domain.KindChat, nil, nil, "", domain.ReviewNone, nil); err != nil {
		t.Fatalf("post m2: %v", err)
	}
	if _, err := svc.PostHumanMessage(ctx, "general", "Haku", "Offline missed 2", domain.KindChat, nil, nil, "", domain.ReviewNone, nil); err != nil {
		t.Fatalf("post m3: %v", err)
	}

	conn2, _, err := websocket.Dial(ctx, fmt.Sprintf("%s?boot_id=%s&after_event_seq=%d", wsBase, snap1.Payload.BootID, cursorSeq), nil)
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	gotMsgs := 0
	var gotResumed *struct {
		BootID   string `json:"boot_id"`
		EventSeq uint64 `json:"event_seq"`
		Replayed int    `json:"replayed"`
	}
	for i := 0; i < 12; i++ {
		_, b, err := conn2.Read(ctx)
		if err != nil {
			t.Fatalf("read replayed frame: %v", err)
		}
		var ev struct {
			Seq     uint64          `json:"seq"`
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(b, &ev); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		if ev.Type == "resumed" {
			if gotMsgs != 2 {
				t.Fatalf("resumed arrived before all replayed messages (gotMsgs=%d)", gotMsgs)
			}
			var p struct {
				BootID   string `json:"boot_id"`
				EventSeq uint64 `json:"event_seq"`
				Replayed int    `json:"replayed"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				t.Fatalf("unmarshal resumed payload: %v", err)
			}
			gotResumed = &p
			break
		}
		if ev.Type == "message.created" {
			var p struct {
				Content string `json:"content"`
			}
			_ = json.Unmarshal(ev.Payload, &p)
			if strings.HasPrefix(p.Content, "Offline missed ") {
				gotMsgs++
			}
		}
	}
	_ = conn2.Close(websocket.StatusNormalClosure, "")
	if gotMsgs != 2 {
		t.Fatalf("expected 2 replayed missed messages before resumed, got %d", gotMsgs)
	}
	if gotResumed == nil || gotResumed.BootID != snap1.Payload.BootID || gotResumed.Replayed < 2 || gotResumed.EventSeq == 0 {
		t.Fatalf("expected trailing resumed payload with boot_id & replayed>=2, got %+v", gotResumed)
	}

	// Unknown boot_id or malformed after_event_seq must trigger snapshot resync=true.
	for _, badQS := range []string{
		"boot_id=boot_unknown&after_event_seq=1",
		fmt.Sprintf("boot_id=%s&after_event_seq=invalid", snap1.Payload.BootID),
	} {
		connBad, _, err := websocket.Dial(ctx, wsBase+"?"+badQS, nil)
		if err != nil {
			t.Fatalf("dial bad %s: %v", badQS, err)
		}
		_, b, err := connBad.Read(ctx)
		_ = connBad.Close(websocket.StatusNormalClosure, "")
		if err != nil {
			t.Fatalf("read bad %s: %v", badQS, err)
		}
		var ev struct {
			Type    string `json:"type"`
			Payload struct {
				Resync bool `json:"resync"`
			} `json:"payload"`
		}
		_ = json.Unmarshal(b, &ev)
		if ev.Type != "snapshot" || !ev.Payload.Resync {
			t.Fatalf("%s: expected snapshot(resync=true), got %s", badQS, string(b))
		}
	}
}

func TestCoalescePendingEventsPreservesCriticalEvents(t *testing.T) {
	in := []domain.WSEvent{
		{Seq: 1, Type: "member.typing", RoomSlug: "general", Payload: domain.TypingEvent{MemberID: "mem_1", Typing: true}},
		{Seq: 2, Type: "member.updated", RoomSlug: "general", Payload: domain.Member{MemberID: "mem_1", Status: domain.StatusWorking}},
		{Seq: 3, Type: "message.created", RoomSlug: "general", Payload: map[string]any{"seq": 10}},
		{Seq: 4, Type: "member.typing", RoomSlug: "general", Payload: domain.TypingEvent{MemberID: "mem_1", Typing: false}},
		{Seq: 5, Type: "member.updated", RoomSlug: "general", Payload: domain.Member{MemberID: "mem_1", Status: domain.StatusOnline}},
		{Seq: 6, Type: "question.created", RoomSlug: "general", Payload: map[string]any{"id": "q_1"}},
		{Seq: 7, Type: "roadmap.updated", RoomSlug: "roadmap", Payload: []domain.RoadmapItem{}},
		{Seq: 8, Type: "room.updated", RoomSlug: "general", Payload: domain.Room{Slug: "general", Title: "T1"}},
		{Seq: 9, Type: "member.wake_confirmed", RoomSlug: "general", Payload: map[string]any{"member_id": "mem_1"}},
		{Seq: 10, Type: "room.updated", RoomSlug: "general", Payload: domain.Room{Slug: "general", Title: "T2"}},
	}

	out := api.CoalescePendingEvents(in)
	wantSeqs := []uint64{3, 4, 5, 6, 7, 9, 10}
	if len(out) != len(wantSeqs) {
		t.Fatalf("expected %d events after coalesce, got %d (%+v)", len(wantSeqs), len(out), out)
	}
	for i, want := range wantSeqs {
		if out[i].Seq != want {
			t.Fatalf("out[%d].Seq = %d, want %d", i, out[i].Seq, want)
		}
	}
}

func TestWebSocketMidReplayDisconnectResumesWithoutGap(t *testing.T) {
	ts, svc := newGatewayTestServer(t, "", false, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	conn1, _, err := websocket.Dial(ctx, wsBase, nil)
	if err != nil {
		t.Fatalf("dial 1: %v", err)
	}
	_, snapBytes, err := conn1.Read(ctx)
	if err != nil {
		t.Fatalf("read snap1: %v", err)
	}
	var snap1 struct {
		Type    string `json:"type"`
		Payload struct {
			BootID string `json:"boot_id"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(snapBytes, &snap1); err != nil || snap1.Payload.BootID == "" {
		t.Fatalf("unexpected initial snapshot: err=%v body=%s", err, string(snapBytes))
	}

	if _, err := svc.PostHumanMessage(ctx, "general", "Haku", "Baseline M0", domain.KindChat, nil, nil, "", domain.ReviewNone, nil); err != nil {
		t.Fatalf("post m0: %v", err)
	}
	var cursorSeq uint64
	for i := 0; i < 6; i++ {
		_, b, err := conn1.Read(ctx)
		if err != nil {
			t.Fatalf("read m0 ev: %v", err)
		}
		var ev struct {
			Seq  uint64 `json:"seq"`
			Type string `json:"type"`
		}
		_ = json.Unmarshal(b, &ev)
		if ev.Seq > cursorSeq {
			cursorSeq = ev.Seq
		}
		if ev.Type == "message.created" {
			break
		}
	}
	_ = conn1.Close(websocket.StatusNormalClosure, "")

	for i := 1; i <= 5; i++ {
		if _, err := svc.PostHumanMessage(ctx, "general", "Haku", fmt.Sprintf("Offline-%d", i), domain.KindChat, nil, nil, "", domain.ReviewNone, nil); err != nil {
			t.Fatalf("post offline-%d: %v", i, err)
		}
	}

	// Simulate dropping mid-replay after reading only 2 of 5 missed messages.
	conn2, _, err := websocket.Dial(ctx, fmt.Sprintf("%s?boot_id=%s&after_event_seq=%d", wsBase, snap1.Payload.BootID, cursorSeq), nil)
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	var midSeq uint64
	var firstBatch []string
	for len(firstBatch) < 2 {
		_, b, err := conn2.Read(ctx)
		if err != nil {
			t.Fatalf("read partial replay: %v", err)
		}
		var ev struct {
			Seq     uint64          `json:"seq"`
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		_ = json.Unmarshal(b, &ev)
		if ev.Type == "resumed" {
			t.Fatalf("resumed must not be sent before all replay frames complete (firstBatch=%v)", firstBatch)
		}
		if ev.Seq > midSeq {
			midSeq = ev.Seq
		}
		if ev.Type == "message.created" {
			var p struct {
				Content string `json:"content"`
			}
			_ = json.Unmarshal(ev.Payload, &p)
			firstBatch = append(firstBatch, p.Content)
		}
	}
	_ = conn2.Close(websocket.StatusNormalClosure, "")
	if strings.Join(firstBatch, ",") != "Offline-1,Offline-2" {
		t.Fatalf("unexpected partial replay batch: %v", firstBatch)
	}

	// Reconnect using midSeq (last delivered frame seq): must replay Offline-3..Offline-5, then trailing resumed.
	conn3, _, err := websocket.Dial(ctx, fmt.Sprintf("%s?boot_id=%s&after_event_seq=%d", wsBase, snap1.Payload.BootID, midSeq), nil)
	if err != nil {
		t.Fatalf("dial 3: %v", err)
	}
	defer func() { _ = conn3.Close(websocket.StatusNormalClosure, "") }()

	var remaining []string
	var lastDeliveredSeq uint64
	var resumedSeq uint64
	sawResumed := false
	for i := 0; i < 16; i++ {
		_, b, err := conn3.Read(ctx)
		if err != nil {
			t.Fatalf("read conn3: %v", err)
		}
		var ev struct {
			Seq     uint64          `json:"seq"`
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		_ = json.Unmarshal(b, &ev)
		if ev.Type == "resumed" {
			var p struct {
				BootID   string `json:"boot_id"`
				EventSeq uint64 `json:"event_seq"`
				Replayed int    `json:"replayed"`
			}
			_ = json.Unmarshal(ev.Payload, &p)
			if p.BootID != snap1.Payload.BootID {
				t.Fatalf("unexpected boot_id in trailing resumed: %+v", p)
			}
			resumedSeq = p.EventSeq
			sawResumed = true
			break
		}
		if ev.Seq > lastDeliveredSeq {
			lastDeliveredSeq = ev.Seq
		}
		if ev.Type == "message.created" {
			var p struct {
				Content string `json:"content"`
			}
			_ = json.Unmarshal(ev.Payload, &p)
			remaining = append(remaining, p.Content)
		}
	}
	if !sawResumed {
		t.Fatalf("did not receive trailing resumed frame")
	}
	if strings.Join(remaining, ",") != "Offline-3,Offline-4,Offline-5" {
		t.Fatalf("expected Offline-3,Offline-4,Offline-5 after mid-replay resume, got %v", remaining)
	}
	if resumedSeq < lastDeliveredSeq {
		t.Fatalf("trailing resumed event_seq (%d) < lastDeliveredSeq (%d)", resumedSeq, lastDeliveredSeq)
	}
}

type headerSpyWriter struct {
	hdr         http.Header
	wroteHeader bool
	status      int
	body        bytes.Buffer
}

func newHeaderSpyWriter() *headerSpyWriter {
	return &headerSpyWriter{hdr: make(http.Header)}
}

func (s *headerSpyWriter) Header() http.Header { return s.hdr }
func (s *headerSpyWriter) WriteHeader(code int) {
	if !s.wroteHeader {
		s.wroteHeader = true
		s.status = code
	}
}
func (s *headerSpyWriter) Write(p []byte) (int, error) {
	if !s.wroteHeader {
		s.WriteHeader(http.StatusOK)
	}
	return s.body.Write(p)
}

func TestGzipMiddlewareSniffsSmallUnsetContentTypeAndSkipsEmptyClose(t *testing.T) {
	// 1. < 1 KiB payload without Content-Type preserves detected MIME type before WriteHeader.
	smallHandler := api.GzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<!doctype html><html><body>hi</body></html>"))
	}))
	req := httptest.NewRequest(http.MethodGet, "/small", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	spySmall := newHeaderSpyWriter()
	smallHandler.ServeHTTP(spySmall, req)
	if !spySmall.wroteHeader || spySmall.status != http.StatusOK {
		t.Fatalf("expected 200 status for small HTML response, got wrote=%v status=%d", spySmall.wroteHeader, spySmall.status)
	}
	if ct := spySmall.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("expected sniffed text/html Content-Type header, got %q", ct)
	}

	// 2. Handler panicking before calling WriteHeader or Write must not emit premature HTTP 200 on Close.
	panicHandler := api.GzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))
	spyPanic := newHeaderSpyWriter()
	func() {
		defer func() { _ = recover() }()
		reqP := httptest.NewRequest(http.MethodGet, "/panic", nil)
		reqP.Header.Set("Accept-Encoding", "gzip")
		panicHandler.ServeHTTP(spyPanic, reqP)
	}()
	if spyPanic.wroteHeader {
		t.Fatalf("expected Close() after panic before write not to emit HTTP status, got status=%d", spyPanic.status)
	}

	// 3. >= 1 KiB payload without preset Content-Type sets detected MIME header alongside gzip encoding.
	largeHTML := "<!doctype html><html><body>" + strings.Repeat("<span>x</span>", 120) + "</body></html>"
	largeHandler := api.GzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(largeHTML))
	}))
	reqLarge := httptest.NewRequest(http.MethodGet, "/large-html", nil)
	reqLarge.Header.Set("Accept-Encoding", "gzip")
	spyLarge := newHeaderSpyWriter()
	largeHandler.ServeHTTP(spyLarge, reqLarge)
	if spyLarge.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding=gzip on large unset-CT HTML, got %q", spyLarge.Header().Get("Content-Encoding"))
	}
	if ct := spyLarge.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("expected sniffed text/html Content-Type on compressed response, got %q", ct)
	}
}

func TestAllowedOriginsSymmetricDefaultPortsHTTPAndWS(t *testing.T) {
	ts, _ := newGatewayTestServer(t, "", true, []string{"https://app.example.com"})

	for _, origin := range []string{"https://app.example.com", "https://app.example.com:443"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/rooms", nil)
		req.Header.Set("Origin", origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("HTTP %s failed: %v", origin, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("origin %s: got HTTP %d, want 200", origin, resp.StatusCode)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
		conn, _, wsErr := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Origin": {origin}},
		})
		cancel()
		if wsErr != nil {
			t.Fatalf("origin %s: expected WS upgrade success, got %v", origin, wsErr)
		}
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}

	reqBad, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/rooms", nil)
	reqBad.Header.Set("Origin", "https://app.example.com:8443")
	respBad, err := http.DefaultClient.Do(reqBad)
	if err != nil {
		t.Fatalf("HTTP bad port failed: %v", err)
	}
	_ = respBad.Body.Close()
	if respBad.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for explicit non-default port :8443, got %d", respBad.StatusCode)
	}
}
