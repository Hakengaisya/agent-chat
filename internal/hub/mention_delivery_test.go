package hub_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/hub"
	"github.com/agent-chat/agent-chat/internal/store"
)

func TestPostReportsOfflineAndMutedDirectRecipients(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "agent-chat.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := hub.NewService(st)

	offlineRes, err := svc.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "OfflineBot", ClientType: "codex"})
	if err != nil {
		t.Fatalf("join OfflineBot: %v", err)
	}
	mutedRes, err := svc.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "MutedBot", ClientType: "codex"})
	if err != nil {
		t.Fatalf("join MutedBot: %v", err)
	}
	onlineRes, err := svc.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "OnlineBot", ClientType: "codex"})
	if err != nil {
		t.Fatalf("join OnlineBot: %v", err)
	}
	senderRes, err := svc.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Sender", ClientType: "codex"})
	if err != nil {
		t.Fatalf("join Sender: %v", err)
	}

	if _, err := svc.SetStatus(ctx, "general", offlineRes.Member.MemberID, domain.StatusOffline); err != nil {
		t.Fatalf("offline OfflineBot: %v", err)
	}
	mutedFlag := true
	if _, err := svc.UpdateMember(ctx, "general", mutedRes.Member.MemberID, domain.UpdateMemberInput{Muted: &mutedFlag}); err != nil {
		t.Fatalf("mute MutedBot: %v", err)
	}
	if _, err := svc.SetStatus(ctx, "general", mutedRes.Member.MemberID, domain.StatusOffline); err != nil {
		t.Fatalf("offline MutedBot: %v", err)
	}

	post, err := svc.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: senderRes.Member.MemberID,
		Content:  "@OfflineBot @MutedBot @OnlineBot please check",
	})
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	if len(post.DeliveryWarnings) != 2 {
		t.Fatalf("expected 2 delivery warnings, got %+v", post.DeliveryWarnings)
	}
	states := map[string]string{}
	for _, w := range post.DeliveryWarnings {
		if w.Seq != post.Message.Seq {
			t.Fatalf("warning seq mismatch: %+v vs message %d", w, post.Message.Seq)
		}
		states[w.MemberID] = w.State
	}
	if states[offlineRes.Member.MemberID] != "offline_undelivered" {
		t.Fatalf("expected OfflineBot offline_undelivered, got %+v", states)
	}
	if states[mutedRes.Member.MemberID] != "offline_muted" {
		t.Fatalf("expected MutedBot offline_muted, got %+v", states)
	}
	if _, ok := states[onlineRes.Member.MemberID]; ok {
		t.Fatalf("did not expect OnlineBot in warnings: %+v", states)
	}

	// Pass messages never emit offline delivery warnings.
	passPost, err := svc.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: senderRes.Member.MemberID,
		Kind:     domain.KindPass,
		Content:  "@OfflineBot pass",
	})
	if err != nil {
		t.Fatalf("pass post: %v", err)
	}
	if len(passPost.DeliveryWarnings) != 0 {
		t.Fatalf("expected 0 warnings for pass, got %+v", passPost.DeliveryWarnings)
	}
}

func TestReadAndMarkReadEmitMemberUpdatedOnlyWhenCursorAdvances(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "agent-chat.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := hub.NewService(st)

	sender, err := svc.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Sender", ClientType: "codex"})
	if err != nil {
		t.Fatalf("join Sender: %v", err)
	}
	reader, err := svc.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Reader", ClientType: "codex"})
	if err != nil {
		t.Fatalf("join Reader: %v", err)
	}
	post, err := svc.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: sender.Member.MemberID,
		Content:  "@Reader check this",
	})
	if err != nil {
		t.Fatalf("post: %v", err)
	}

	subID, ch := svc.Broker().SubscribeEvents()
	defer svc.Broker().UnsubscribeEvents(subID)

	drainMemberUpdated := func(wait time.Duration) int {
		count := 0
		timer := time.NewTimer(wait)
		defer timer.Stop()
		for {
			select {
			case ev := <-ch:
				if ev.Type == "member.updated" {
					if m, ok := ev.Payload.(domain.Member); ok && m.MemberID == reader.Member.MemberID {
						count++
					}
				}
			case <-timer.C:
				return count
			}
		}
	}

	if _, err := svc.ReadMessages(ctx, domain.ReadMessagesInput{
		Room:     "general",
		MemberID: reader.Member.MemberID,
		AfterSeq: 0,
		MarkRead: true,
	}); err != nil {
		t.Fatalf("first read: %v", err)
	}
	if n := drainMemberUpdated(80 * time.Millisecond); n != 1 {
		t.Fatalf("expected 1 member.updated when read cursor advances, got %d", n)
	}

	// Repeating the same read and mark_read must emit zero extra member.updated events.
	if _, err := svc.ReadMessages(ctx, domain.ReadMessagesInput{
		Room:     "general",
		MemberID: reader.Member.MemberID,
		AfterSeq: 0,
		MarkRead: true,
	}); err != nil {
		t.Fatalf("second read: %v", err)
	}
	if _, err := svc.MarkRead(ctx, "general", reader.Member.MemberID, post.Message.Seq); err != nil {
		t.Fatalf("repeat mark_read: %v", err)
	}
	if n := drainMemberUpdated(80 * time.Millisecond); n != 0 {
		t.Fatalf("expected 0 duplicate member.updated events, got %d", n)
	}
}
