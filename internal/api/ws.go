package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/hub"
)

const wsMaxBurstCoalesce = 64

func (h *Handlers) WebSocket(w http.ResponseWriter, r *http.Request) {
	opts := &websocket.AcceptOptions{
		OriginPatterns:  []string{"127.0.0.1:*", "localhost:*", "[::1]:*"},
		CompressionMode: websocket.CompressionContextTakeover,
	}
	if h.meta.AllowNonLoopback {
		if len(h.meta.AllowedOrigins) == 0 {
			opts.InsecureSkipVerify = true
		} else {
			if origin := r.Header.Get("Origin"); origin != "" && !isLoopbackOrigin(origin) && !IsOriginAllowed(origin, h.meta.AllowedOrigins) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
			patterns, skipVerify := NormalizeWSOriginPatterns(h.meta.AllowedOrigins)
			opts.OriginPatterns = patterns
			opts.InsecureSkipVerify = skipVerify
		}
	}

	conn, err := websocket.Accept(w, r, opts)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	// Drain client read frames in background so close/pong frames are processed cleanly.
	readCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		defer cancel()
		for {
			if _, _, err := conn.Read(readCtx); err != nil {
				return
			}
		}
	}()

	writeEvent := func(ev domain.WSEvent) error {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		wCtx, wCancel := context.WithTimeout(readCtx, 5*time.Second)
		defer wCancel()
		return conn.Write(wCtx, websocket.MessageText, b)
	}

	clientBootID := strings.TrimSpace(r.URL.Query().Get("boot_id"))
	afterRaw := strings.TrimSpace(r.URL.Query().Get("after_event_seq"))
	var (
		afterEventSeq uint64
		resumeBootID  string
	)
	if clientBootID != "" && afterRaw != "" {
		if parsedSeq, parseErr := strconv.ParseUint(afterRaw, 10, 64); parseErr == nil {
			resumeBootID = clientBootID
			afterEventSeq = parsedSeq
		}
	}

	// Subscribe atomically BEFORE snapshot/replay so zero events are missed across connect boundaries.
	resume := h.svc.Broker().SubscribeEventsFrom(resumeBootID, afterEventSeq)
	sub := resume.Subscription
	defer func() { sub.Close() }()

	if resume.Resumed {
		replayed := coalescePendingEvents(resume.Replay)
		for _, ev := range replayed {
			if err := writeEvent(ev); err != nil {
				return
			}
		}
		if err := writeEvent(domain.WSEvent{
			Type: "resumed",
			TS:   time.Now().UTC(),
			Payload: map[string]any{
				"boot_id":   resume.BootID,
				"event_seq": resume.CurrentSeq,
				"replayed":  len(replayed),
			},
		}); err != nil {
			return
		}
	} else {
		rooms, err := h.svc.ListRooms(readCtx, true)
		if err == nil {
			if err := writeEvent(domain.WSEvent{
				Type: "snapshot",
				TS:   time.Now().UTC(),
				Payload: map[string]any{
					"rooms":     rooms,
					"boot_id":   resume.BootID,
					"event_seq": resume.CurrentSeq,
					"resync":    clientBootID != "",
				},
			}); err != nil {
				return
			}
		}
	}

	sendResyncSnapshot := func() error {
		sub.Close()
		fresh := h.svc.Broker().SubscribeEventsFrom("", 0)
		sub = fresh.Subscription
		rooms, err := h.svc.ListRooms(readCtx, true)
		if err != nil {
			return nil
		}
		return writeEvent(domain.WSEvent{
			Type: "snapshot",
			TS:   time.Now().UTC(),
			Payload: map[string]any{
				"rooms":     rooms,
				"boot_id":   fresh.BootID,
				"event_seq": fresh.CurrentSeq,
				"resync":    true,
			},
		})
	}

	pingTicker := time.NewTicker(25 * time.Second)
	defer pingTicker.Stop()

	for {
		if sub.TakeOverflow() {
			if err := sendResyncSnapshot(); err != nil {
				return
			}
			continue
		}

		select {
		case <-readCtx.Done():
			return
		case <-pingTicker.C:
			pCtx, pCancel := context.WithTimeout(readCtx, 5*time.Second)
			err := conn.Ping(pCtx)
			pCancel()
			if err != nil {
				return
			}
		case <-sub.OverflowNotify():
			if sub.TakeOverflow() {
				if err := sendResyncSnapshot(); err != nil {
					return
				}
			}
		case first, ok := <-sub.Events():
			if !ok {
				return
			}
			batch := make([]domain.WSEvent, 1, 8)
			batch[0] = first
		drainLoop:
			for len(batch) < wsMaxBurstCoalesce {
				select {
				case nextEv, ok := <-sub.Events():
					if !ok {
						break drainLoop
					}
					batch = append(batch, nextEv)
				default:
					break drainLoop
				}
			}
			if sub.TakeOverflow() {
				if err := sendResyncSnapshot(); err != nil {
					return
				}
				continue
			}
			for _, ev := range coalescePendingEvents(batch) {
				if err := writeEvent(ev); err != nil {
					return
				}
			}
		}
	}
}

// CoalescePendingEvents collapses redundant idempotent state snapshots within a single queued
// WebSocket burst while preserving chronological ordering and never dropping critical events.
func CoalescePendingEvents(events []domain.WSEvent) []domain.WSEvent {
	return coalescePendingEvents(events)
}

func coalescePendingEvents(events []domain.WSEvent) []domain.WSEvent {
	if len(events) <= 1 {
		return events
	}
	keep := make([]bool, len(events))
	seen := make(map[string]struct{}, len(events))
	dropped := false

	for i := len(events) - 1; i >= 0; i-- {
		key, coalescible := eventCoalesceKey(events[i])
		if !coalescible {
			keep[i] = true
			continue
		}
		if _, exists := seen[key]; exists {
			dropped = true
			continue
		}
		seen[key] = struct{}{}
		keep[i] = true
	}

	if !dropped {
		return events
	}

	out := make([]domain.WSEvent, 0, len(events))
	for i, ev := range events {
		if keep[i] {
			out = append(out, ev)
		}
	}
	return out
}

func eventCoalesceKey(ev domain.WSEvent) (string, bool) {
	switch ev.Type {
	case "member.typing":
		id := extractEntityKey(ev.Payload, "member_id")
		if id == "" {
			return "", false
		}
		return "member.typing\x00" + ev.RoomSlug + "\x00" + id, true
	case "member.updated":
		id := extractEntityKey(ev.Payload, "member_id")
		if id == "" {
			return "", false
		}
		return "member.updated\x00" + ev.RoomSlug + "\x00" + id, true
	case "room.updated":
		id := extractEntityKey(ev.Payload, "slug")
		if id == "" {
			id = ev.RoomSlug
		}
		if id == "" {
			return "", false
		}
		return "room.updated\x00" + id, true
	default:
		return "", false
	}
}

func extractEntityKey(payload any, field string) string {
	switch v := payload.(type) {
	case domain.Member:
		if field == "member_id" {
			return v.MemberID
		}
	case *domain.Member:
		if v != nil && field == "member_id" {
			return v.MemberID
		}
	case domain.TypingEvent:
		if field == "member_id" {
			return v.MemberID
		}
	case *domain.TypingEvent:
		if v != nil && field == "member_id" {
			return v.MemberID
		}
	case domain.Room:
		if field == "slug" {
			return v.Slug
		}
	case *domain.Room:
		if v != nil && field == "slug" {
			return v.Slug
		}
	case map[string]any:
		if s, ok := v[field].(string); ok {
			return s
		}
	}
	return ""
}

var _ = (*hub.EventSubscription)(nil)
