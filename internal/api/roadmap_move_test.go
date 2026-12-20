package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/mcpserver"
	"github.com/coder/websocket"
)

func TestRoadmapMoveRESTMCPWebSocketAndConflict(t *testing.T) {
	ts, _ := newTestServer(t, "")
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
			if ev.Type == "roadmap.updated" && ev.RoomSlug == "move-plan" {
				var items []domain.RoadmapItem
				if json.Unmarshal(ev.Payload, &items) == nil {
					wsRoadmaps <- items
				}
			}
		}
	}()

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

	st, out := doJSON(http.MethodPost, "/api/v1/rooms", map[string]any{
		"slug":         "move-plan",
		"title":        "Move Plan",
		"channel_type": "roadmap",
	})
	if st != http.StatusCreated {
		t.Fatalf("create room: %d %v", st, out)
	}

	st, out = doJSON(http.MethodPost, "/api/v1/rooms/move-plan/roadmap", map[string]any{
		"author_name": "Haku",
		"changes": []map[string]any{
			{"op": "add", "phase": "Phase 1", "title": "First"},
			{"op": "add", "phase": "Phase 1", "title": "Second"},
			{"op": "add", "phase": "Phase 2", "title": "Third"},
		},
	})
	if st != http.StatusOK {
		t.Fatalf("seed roadmap: %d %v", st, out)
	}
	rawItems := out["items"].([]any)
	first := rawItems[0].(map[string]any)
	second := rawItems[1].(map[string]any)
	third := rawItems[2].(map[string]any)

	// Stale expected_updated_at must return HTTP 409 Conflict.
	st409, out409 := doJSON(http.MethodPost, "/api/v1/rooms/move-plan/roadmap", map[string]any{
		"author_name": "Haku",
		"changes": []map[string]any{
			{
				"op":                  "move",
				"id":                  second["id"],
				"before_id":           first["id"],
				"expected_updated_at": "2020-01-01T00:00:00Z",
			},
		},
	})
	if st409 != http.StatusConflict {
		t.Fatalf("expected 409 on stale move, got %d %v", st409, out409)
	}

	// Stale expected_order must return HTTP 409 Conflict even when expected_updated_at matches.
	stOrder409, outOrder409 := doJSON(http.MethodPost, "/api/v1/rooms/move-plan/roadmap", map[string]any{
		"author_name": "Haku",
		"changes": []map[string]any{
			{
				"op":                  "move",
				"id":                  second["id"],
				"phase":               "Phase 1",
				"before_id":           first["id"],
				"expected_updated_at": second["updated_at"],
				"expected_order":      []string{second["id"].(string), first["id"].(string), third["id"].(string)},
			},
		},
	})
	if stOrder409 != http.StatusConflict {
		t.Fatalf("expected 409 on stale expected_order, got %d %v", stOrder409, outOrder409)
	}

	// REST move broadcasts updated order over WebSocket.
	stMove, outMove := doJSON(http.MethodPost, "/api/v1/rooms/move-plan/roadmap", map[string]any{
		"author_name": "Haku",
		"changes": []map[string]any{
			{
				"op":                  "move",
				"id":                  third["id"],
				"phase":               "Phase 1",
				"before_id":           first["id"],
				"expected_updated_at": third["updated_at"],
				"expected_order":      []string{first["id"].(string), second["id"].(string), third["id"].(string)},
			},
		},
	})
	if stMove != http.StatusOK {
		t.Fatalf("REST move failed: %d %v", stMove, outMove)
	}
	var gotWS []domain.RoadmapItem
	deadline := time.After(3 * time.Second)
	for {
		select {
		case items := <-wsRoadmaps:
			if len(items) == 3 && items[0].ID == third["id"].(string) && items[0].Phase == "Phase 1" {
				gotWS = items
			}
		case <-deadline:
			t.Fatalf("timed out waiting for WS roadmap.updated after move")
		}
		if gotWS != nil {
			break
		}
	}

	// REST move with phase="" (General) and before_id="" (end of phase) + expected_order succeeds.
	stGen, outGen := doJSON(http.MethodPost, "/api/v1/rooms/move-plan/roadmap", map[string]any{
		"author_name": "Haku",
		"changes": []map[string]any{
			{
				"op":             "move",
				"id":             first["id"],
				"phase":          "",
				"before_id":      "",
				"expected_order": []string{third["id"].(string), first["id"].(string), second["id"].(string)},
			},
		},
	})
	if stGen != http.StatusOK {
		t.Fatalf("REST General move failed: %d %v", stGen, outGen)
	}
	genItems := outGen["items"].([]any)
	lastGen := genItems[len(genItems)-1].(map[string]any)
	if lastGen["id"] != first["id"] || lastGen["phase"] != "" {
		t.Fatalf("expected %s at end with empty General phase, got %v", first["id"], lastGen)
	}

	// MCP update_roadmap supports op=move with before_id="" and expected_order.
	initResp, initOut := mcpCall(t, ts.URL, "", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	sid := initResp.Header.Get(mcpserver.SessionHeader)
	if sid == "" || initOut["error"] != nil {
		t.Fatalf("initialize failed: sid=%q out=%v", sid, initOut)
	}
	_, mcpOut := mcpCall(t, ts.URL, sid, map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_roadmap",
			"arguments": map[string]any{
				"room": "move-plan",
				"changes": []map[string]any{
					{
						"op":             "move",
						"id":             second["id"],
						"phase":          "Phase 2",
						"before_id":      "",
						"expected_order": []string{third["id"].(string), second["id"].(string), first["id"].(string)},
					},
				},
			},
		},
	})
	resText := mcpOut["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var mcpPayload struct {
		Items []domain.RoadmapItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(resText), &mcpPayload); err != nil {
		t.Fatalf("decode MCP roadmap response: %v (%s)", err, resText)
	}
	if len(mcpPayload.Items) != 3 || mcpPayload.Items[2].ID != second["id"].(string) || mcpPayload.Items[2].Phase != "Phase 2" {
		t.Fatalf("unexpected MCP move result: %+v", mcpPayload.Items)
	}
}
