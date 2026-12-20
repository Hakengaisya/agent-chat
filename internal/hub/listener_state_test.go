package hub

import (
	"context"
	"testing"
	"time"

	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/store"
)

func TestDelayedListenerCompletionCannotChangeReplacement(t *testing.T) {
	s := &Service{broker: NewEventBroker(), listeners: map[string]*listenerState{}}
	m := domain.Member{MemberID: "writer", RoomSlug: "general", Status: domain.StatusOnline}
	key, events := s.Broker().SubscribeEvents()
	defer s.Broker().UnsubscribeEvents(key)
	pending := s.prepareListener(m.MemberID)
	if got := s.withListener(m); got.ListenerStarted || got.ListenerActive {
		t.Fatal("pending check counted as listening")
	}
	s.armListener(m.MemberID, pending, false)
	if len(s.listeners) != 0 {
		t.Fatal("failed check left an entry")
	}
	old := s.prepareListener(m.MemberID)
	if current, first := s.armListener(m.MemberID, old, true); !current || !first {
		t.Fatal("original wait did not start")
	}
	late := s.prepareListener(m.MemberID)
	s.dropListener(m.MemberID)
	fresh := s.prepareListener(m.MemberID)
	if current, first := s.armListener(m.MemberID, fresh, true); !current || !first {
		t.Fatal("replacement did not start")
	}
	if s.canSettleListener(m.MemberID, old) {
		t.Fatal("previous timeout may still settle the new listener")
	}
	if current, _ := s.armListener(m.MemberID, late, true); current {
		t.Fatal("delayed start reached new seat")
	}
	if s.listenerExit(m, old) || s.listenerExit(m, late) {
		t.Fatal("retired wait changed current seat")
	}
	s.resetListener(m.MemberID)
	if !s.withListener(m).ListenerActive {
		t.Fatal("old exit or same-seat join cleared the new wait")
	}
	other := s.prepareListener(m.MemberID)
	if current, first := s.armListener(m.MemberID, other, true); !current || first {
		t.Fatal("overlap counted as first wait")
	}
	s.listenerExit(m, other)
	select {
	case ev := <-events:
		t.Fatalf("premature exit: %+v", ev)
	default:
	}
	if !s.listenerExit(m, fresh) {
		t.Fatal("lost current listener")
	}
	select {
	case ev := <-events:
		if ev.Type != "member.listener" || ev.Payload.(map[string]any)["listener_active"] != false {
			t.Fatalf("unexpected transition: %+v", ev)
		}
	default:
		t.Fatal("no last-listener transition")
	}
	if got := s.withListener(m); got.ListenerActive || !got.ListenerStarted {
		t.Fatal("ordinary exit lost wait history")
	}
	s.resetListener(m.MemberID)
	if len(s.listeners) != 0 || s.canSettleListener(m.MemberID, fresh) {
		t.Fatal("rejoin retained wait history")
	}
}

func TestOfflineAndRemovalClearListenerState(t *testing.T) {
	for _, remove := range []bool{false, true} {
		name := "offline"
		if remove {
			name = "remove"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			st, err := store.Open(ctx, ":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			s := NewService(st)
			defer s.CloseWakeWorkers()
			join, err := s.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Finch", ConversationRef: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			id := join.Member.MemberID
			completed := make(chan error, 1)
			go func() {
				_, err := s.WaitForMessages(ctx, domain.WaitForMessagesInput{Room: "general", MemberID: id, TimeoutSec: 5})
				completed <- err
			}()
			for !s.withListener(join.Member).ListenerActive && ctx.Err() == nil {
				time.Sleep(2 * time.Millisecond)
			}
			if ctx.Err() != nil {
				t.Fatal("listener never armed")
			}
			key, events := s.Broker().SubscribeEvents()
			defer s.Broker().UnsubscribeEvents(key)
			if remove {
				_, err = s.RemoveMember(ctx, "general", id)
			} else {
				_, err = s.SetStatus(ctx, "general", id, domain.StatusOffline)
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-completed:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("wait not stopped")
			}
			s.waiterMu.Lock()
			_, retained := s.listeners[id]
			s.waiterMu.Unlock()
			if retained {
				t.Error("listener entry retained after disconnect")
			}
			for {
				select {
				case ev := <-events:
					if ev.Type == "member.listener" {
						t.Errorf("stale listener notice: %+v", ev.Payload)
					}
				default:
					return
				}
			}
		})
	}
}
