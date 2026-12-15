package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agent-chat/agent-chat/internal/hub"
	"github.com/agent-chat/agent-chat/internal/mcpserver"
	"github.com/agent-chat/agent-chat/internal/store"
	"github.com/agent-chat/agent-chat/internal/updater"
)

func TestUpdateRoutesLoopbackAndErrors(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "updates.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := hub.NewService(st)
	mcp := mcpserver.NewServer(svc)
	mgr := updater.New(updater.Options{DBPath: dbPath})
	router := NewRouter(svc, mcp, ServerMeta{Version: "0.2.0", Addr: "127.0.0.1:0", DBPath: dbPath}, SecurityConfig{}, WithUpdater(mgr))

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47291/api/v1/updates", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/updates status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	var status updater.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.Supported {
		t.Fatalf("test binary should report Supported=false")
	}

	// Non-loopback RemoteAddr must be rejected with 403.
	remoteReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:47291/api/v1/updates", nil)
	remoteReq.RemoteAddr = "192.0.2.10:1234"
	remoteRec := httptest.NewRecorder()
	router.ServeHTTP(remoteRec, remoteReq)
	if remoteRec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback GET /api/v1/updates status = %d, want 403", remoteRec.Code)
	}

	// Non-loopback Host must be rejected with 403.
	hostReq := httptest.NewRequest(http.MethodGet, "http://evil.example/api/v1/updates", nil)
	hostReq.RemoteAddr = "127.0.0.1:54321"
	hostRec := httptest.NewRecorder()
	router.ServeHTTP(hostRec, hostReq)
	if hostRec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback Host status = %d, want 403", hostRec.Code)
	}

	// Check and Apply on unsupported build return 409 UPDATE_UNSUPPORTED.
	for _, path := range []string{"/api/v1/updates/check", "/api/v1/updates/apply"} {
		body := ""
		if strings.HasSuffix(path, "/apply") {
			body = `{"build_id":"` + strings.Repeat("a", 64) + `"}`
		}
		pReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47291"+path, strings.NewReader(body))
		pReq.RemoteAddr = "127.0.0.1:54321"
		pRec := httptest.NewRecorder()
		router.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusConflict || !strings.Contains(pRec.Body.String(), "UPDATE_UNSUPPORTED") {
			t.Fatalf("POST %s got %d body=%s", path, pRec.Code, pRec.Body.String())
		}
	}

	// Browser Origin on setup-handover must be rejected with 403.
	hoReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47291/api/v1/updates/setup-handover", strings.NewReader(`{"pid":1,"build_id":"`+strings.Repeat("a", 64)+`"}`))
	hoReq.RemoteAddr = "127.0.0.1:54321"
	hoReq.Header.Set("Origin", "http://127.0.0.1:47291")
	hoRec := httptest.NewRecorder()
	router.ServeHTTP(hoRec, hoReq)
	if hoRec.Code != http.StatusForbidden {
		t.Fatalf("Origin setup-handover got %d, want 403", hoRec.Code)
	}

	// Without Origin, stale setup-handover returns 409 UPDATE_STALE.
	hoReq2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:47291/api/v1/updates/setup-handover", strings.NewReader(`{"pid":1,"build_id":"`+strings.Repeat("a", 64)+`"}`))
	hoReq2.RemoteAddr = "127.0.0.1:54321"
	hoRec2 := httptest.NewRecorder()
	router.ServeHTTP(hoRec2, hoReq2)
	if hoRec2.Code != http.StatusConflict || !strings.Contains(hoRec2.Body.String(), "UPDATE_STALE") {
		t.Fatalf("stale setup-handover got %d body=%s", hoRec2.Code, hoRec2.Body.String())
	}
}
