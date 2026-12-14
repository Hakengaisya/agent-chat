package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/store"
)

func openTestStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "agentroom.db")
	s, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})
	return s, dbPath
}

func TestBootstrapAndRoomCRUD(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	rooms, err := s.ListRooms(ctx, false)
	if err != nil {
		t.Fatalf("list rooms: %v", err)
	}
	if len(rooms) != 1 || rooms[0].Slug != "general" {
		t.Fatalf("expected seeded #general room, got %+v", rooms)
	}

	maxTurns := 4
	r, err := s.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:         "#arch-review",
		Title:        "Architecture Discussion",
		Topic:        "Discuss renderer pipeline",
		MaxAutoTurns: &maxTurns,
	})
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if r.Slug != "arch-review" || r.MaxAutoTurns != 4 {
		t.Fatalf("unexpected room: %+v", r)
	}

	// Duplicate slug fails with ROOM_ALREADY_EXISTS.
	_, err = s.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:  "arch-review",
		Title: "Dup",
	})
	de, ok := domain.AsError(err)
	if !ok || de.Code != domain.ErrRoomAlreadyExists {
		t.Fatalf("expected ROOM_ALREADY_EXISTS, got %v", err)
	}
}

func TestMemberRebindingAndPresenceRecoveryOnRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "restart.db")
	s, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	j1, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Antigravity-Lead",
		Role:            "architect",
		ClientType:      "antigravity",
		ConversationRef: "conv-123",
		Workspace:       "C:/repo/app",
	})
	if err != nil {
		t.Fatalf("join 1: %v", err)
	}

	// Same agent_name + conversation_ref rebinds to exact same member_id.
	j2, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Antigravity-Lead",
		Role:            "lead-architect",
		ClientType:      "antigravity",
		ConversationRef: "conv-123",
		Workspace:       "C:/repo/app",
	})
	if err != nil {
		t.Fatalf("join 2: %v", err)
	}
	if j2.Member.MemberID != j1.Member.MemberID {
		t.Fatalf("expected rebind to %s, got %s", j1.Member.MemberID, j2.Member.MemberID)
	}
	if j2.Member.Role != "lead-architect" {
		t.Fatalf("expected updated role, got %s", j2.Member.Role)
	}

	// Different conversation_ref allocates a distinct member_id.
	j3, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Antigravity-Lead",
		Role:            "reviewer",
		ClientType:      "antigravity",
		ConversationRef: "conv-999",
		Workspace:       "C:/repo/worktree-2",
	})
	if err != nil {
		t.Fatalf("join 3: %v", err)
	}
	if j3.Member.MemberID == j1.Member.MemberID {
		t.Fatalf("expected distinct member_id for distinct conversation_ref")
	}

	// Renaming a member via UpdateMember must not cause JoinRoom to spawn a duplicate member
	// or overwrite the custom display_name when the same conversation_ref reconnects.
	newName := "Hydrogen-ChatDev"
	renamed, _, err := s.UpdateMember(ctx, "general", j3.Member.MemberID, domain.UpdateMemberInput{
		DisplayName: &newName,
	})
	if err != nil {
		t.Fatalf("rename j3: %v", err)
	}
	if renamed.DisplayName != "Hydrogen-ChatDev" || renamed.AgentID != "hydrogen-chatdev" {
		t.Fatalf("expected renamed member Hydrogen-ChatDev, got %+v", renamed)
	}
	j3RejoinByConv, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Antigravity-Lead",
		Role:            "reviewer",
		ClientType:      "antigravity",
		ConversationRef: "conv-999",
		Workspace:       "C:/repo/worktree-2",
	})
	if err != nil {
		t.Fatalf("rejoin renamed by convRef: %v", err)
	}
	if j3RejoinByConv.Member.MemberID != j3.Member.MemberID {
		t.Fatalf("expected rebind to renamed member %s, got duplicate %s", j3.Member.MemberID, j3RejoinByConv.Member.MemberID)
	}
	if j3RejoinByConv.Member.DisplayName != "Hydrogen-ChatDev" || j3RejoinByConv.Member.AgentID != "hydrogen-chatdev" {
		t.Fatalf("expected custom display_name/agent_id preserved on convRef rebind, got %+v", j3RejoinByConv.Member)
	}
	j3RejoinByID, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		MemberID:        j3.Member.MemberID,
		AgentName:       "Antigravity-Lead",
		Role:            "reviewer",
		ClientType:      "antigravity",
		ConversationRef: "conv-999",
	})
	if err != nil {
		t.Fatalf("rejoin renamed by memberID: %v", err)
	}
	if j3RejoinByID.Member.DisplayName != "Hydrogen-ChatDev" || j3RejoinByID.Member.AgentID != "hydrogen-chatdev" {
		t.Fatalf("expected custom display_name/agent_id preserved on member_id rebind, got %+v", j3RejoinByID.Member)
	}
	membersAfterRename, err := s.ListMembers(ctx, "general", false)
	if err != nil {
		t.Fatalf("list members after rename rebind: %v", err)
	}
	if len(membersAfterRename) != 2 {
		t.Fatalf("expected exactly 2 members (no duplicate), got %d: %+v", len(membersAfterRename), membersAfterRename)
	}

	// Post a message and mark as decision before restart.
	postRes, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: j1.Member.MemberID,
		Content:  "Adopt pure Go SQLite WAL.",
		Kind:     domain.KindDecision,
	})
	if err != nil || !postRes.Posted {
		t.Fatalf("post before restart: res=%+v err=%v", postRes, err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	// Reopen simulates Hub restart.
	s2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer func() { _ = s2.Close() }()

	members, err := s2.ListMembers(ctx, "general", false)
	if err != nil {
		t.Fatalf("list members after restart: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("expected 2 persisted members, got %d", len(members))
	}
	for _, m := range members {
		if m.Status != domain.StatusIdle {
			t.Fatalf("expected recently active AI member %s to gracefully enter idle after restart, got %s", m.MemberID, m.Status)
		}
		if m.ConversationRef == "" || m.Workspace == "" {
			t.Fatalf("expected bindings preserved after restart, got %+v", m)
		}
	}

	msgs, err := s2.ReadMessages(ctx, domain.ReadMessagesInput{Room: "general"})
	if err != nil {
		t.Fatalf("read messages after restart: %v", err)
	}
	if len(msgs.Messages) != 1 || !msgs.Messages[0].IsDecision || msgs.Messages[0].Seq != 1 {
		t.Fatalf("unexpected messages after restart: %+v", msgs.Messages)
	}
}

func TestConcurrentPostMessageAtomicMonotonicSeq(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	// Allow unlimited turns for stress test.
	zero := 0
	if _, _, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{MaxAutoTurns: &zero}); err != nil {
		t.Fatalf("set unlimited turns: %v", err)
	}

	a1, err := s.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Claude", ConversationRef: "c1"})
	if err != nil {
		t.Fatalf("join a1: %v", err)
	}
	a2, err := s.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Codex", ConversationRef: "c2"})
	if err != nil {
		t.Fatalf("join a2: %v", err)
	}

	const total = 40
	var wg sync.WaitGroup
	errs := make(chan error, total)
	seqs := make(chan int64, total)

	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			mid := a1.Member.MemberID
			if idx%2 == 1 {
				mid = a2.Member.MemberID
			}
			res, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
				Room:     "general",
				MemberID: mid,
				Content:  fmt.Sprintf("concurrent msg %d", idx),
			})
			if err != nil {
				errs <- err
				return
			}
			seqs <- res.Message.Seq
		}(i)
	}
	wg.Wait()
	close(errs)
	close(seqs)

	for err := range errs {
		t.Fatalf("concurrent post failed: %v", err)
	}

	seen := make(map[int64]bool, total)
	for seq := range seqs {
		if seen[seq] {
			t.Fatalf("duplicate seq assigned: %d", seq)
		}
		seen[seq] = true
	}
	for i := int64(1); i <= total; i++ {
		if !seen[i] {
			t.Fatalf("missing seq %d in 1..%d", i, total)
		}
	}
}

func TestOptimisticConcurrencyExpectedLastSeq(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	agent, err := s.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Codex", ConversationRef: "c1"})
	if err != nil {
		t.Fatalf("join agent: %v", err)
	}
	human, err := s.EnsureHumanMember(ctx, "general", "Owner")
	if err != nil {
		t.Fatalf("ensure human: %v", err)
	}

	// Agent posts #1 cleanly at expected_last_seq=0.
	exp0 := int64(0)
	r1, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:            "general",
		MemberID:        agent.Member.MemberID,
		Content:         "Initial proposal",
		Kind:            domain.KindProposal,
		ExpectedLastSeq: &exp0,
		AbortIfStale:    true,
	})
	if err != nil || !r1.Posted || r1.Stale || r1.CurrentSeq != 1 {
		t.Fatalf("unexpected r1: %+v err=%v", r1, err)
	}

	// Human interjects #2 while agent is thinking.
	_, _, _, err = s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: human.MemberID,
		Content:  "Hold on, switch to option B!",
	})
	if err != nil {
		t.Fatalf("human interject: %v", err)
	}

	// Agent tries posting with stale expected_last_seq=1 and abort_if_stale=true -> aborted with missed_messages.
	exp1 := int64(1)
	r2, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:            "general",
		MemberID:        agent.Member.MemberID,
		Content:         "Proceeding with option A...",
		ExpectedLastSeq: &exp1,
		AbortIfStale:    true,
	})
	if err != nil {
		t.Fatalf("stale abort returned error instead of structured result: %v", err)
	}
	if r2.Posted || !r2.Stale || !r2.HasHumanInterjection || len(r2.MissedMessages) != 1 || r2.MissedMessages[0].Seq != 2 {
		t.Fatalf("unexpected stale abort result: %+v", r2)
	}

	// Without abort_if_stale, it posts #3 AND returns missed_messages=[#2].
	r3, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:            "general",
		MemberID:        agent.Member.MemberID,
		Content:         "Acknowledged, posting anyway",
		ExpectedLastSeq: &exp1,
		AbortIfStale:    false,
	})
	if err != nil {
		t.Fatalf("stale non-abort failed: %v", err)
	}
	if !r3.Posted || !r3.Stale || r3.CurrentSeq != 3 || len(r3.MissedMessages) != 1 {
		t.Fatalf("unexpected stale non-abort result: %+v", r3)
	}
}

func TestGuardrailsPauseMuteMaxAutoTurnsAndPass(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	limit := 2
	if _, _, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{MaxAutoTurns: &limit}); err != nil {
		t.Fatalf("set max turns: %v", err)
	}

	a1, _ := s.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Claude", ConversationRef: "c1"})
	a2, _ := s.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Codex", ConversationRef: "c2"})
	human, _ := s.EnsureHumanMember(ctx, "general", "Owner")

	// AI posts 2 turns -> hits cap.
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{Room: "general", MemberID: a1.Member.MemberID, Content: "Turn 1"}); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{Room: "general", MemberID: a2.Member.MemberID, Content: "Turn 2"}); err != nil {
		t.Fatalf("turn 2: %v", err)
	}

	// Pass does NOT fail even when capped and does not increment auto_turns_used.
	passRes, roomAfterPass, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: a1.Member.MemberID,
		Kind:     domain.KindPass,
		Content:  "Nothing to add",
	})
	if err != nil || !passRes.Posted || roomAfterPass.AutoTurnsUsed != 2 {
		t.Fatalf("pass failed or mutated auto_turns_used: res=%+v room=%+v err=%v", passRes, roomAfterPass, err)
	}

	// 3rd non-pass AI turn fails with AUTO_TURN_LIMIT_REACHED.
	_, _, _, err = s.PostMessage(ctx, domain.PostMessageInput{Room: "general", MemberID: a1.Member.MemberID, Content: "Turn 3"})
	de, ok := domain.AsError(err)
	if !ok || de.Code != domain.ErrAutoTurnLimitReached {
		t.Fatalf("expected AUTO_TURN_LIMIT_REACHED, got %v", err)
	}

	// Human message resets auto_turns_used to 0.
	_, roomAfterHuman, _, err := s.PostMessage(ctx, domain.PostMessageInput{Room: "general", MemberID: human.MemberID, Content: "Continue"})
	if err != nil || roomAfterHuman.AutoTurnsUsed != 0 {
		t.Fatalf("human post should reset turns: room=%+v err=%v", roomAfterHuman, err)
	}

	// Pause blocks AI, allows human while staying paused.
	paused := true
	_, ev, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{Paused: &paused})
	if err != nil || ev != domain.RoomEventPaused {
		t.Fatalf("pause room: ev=%s err=%v", ev, err)
	}
	_, _, _, err = s.PostMessage(ctx, domain.PostMessageInput{Room: "general", MemberID: a1.Member.MemberID, Content: "Blocked while paused"})
	if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrRoomPaused {
		t.Fatalf("expected ROOM_PAUSED, got %v", err)
	}
	_, roomStillPaused, _, err := s.PostMessage(ctx, domain.PostMessageInput{Room: "general", MemberID: human.MemberID, Content: "Human summary while paused"})
	if err != nil || !roomStillPaused.Paused {
		t.Fatalf("human should be able to post while keeping room paused: room=%+v err=%v", roomStillPaused, err)
	}

	// Resume unblocks AI.
	unpaused := false
	_, ev, err = s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{Paused: &unpaused})
	if err != nil || ev != domain.RoomEventResumed {
		t.Fatalf("resume room: ev=%s err=%v", ev, err)
	}

	// Mute a2 blocks a2 but allows a1.
	muted := true
	_, mev, err := s.UpdateMember(ctx, "general", a2.Member.MemberID, domain.UpdateMemberInput{Muted: &muted})
	if err != nil || mev != domain.RoomEventMuted {
		t.Fatalf("mute a2: ev=%s err=%v", mev, err)
	}
	_, _, _, err = s.PostMessage(ctx, domain.PostMessageInput{Room: "general", MemberID: a2.Member.MemberID, Content: "Muted post"})
	if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrMemberMuted {
		t.Fatalf("expected MEMBER_MUTED, got %v", err)
	}
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{Room: "general", MemberID: a1.Member.MemberID, Content: "a1 still allowed @Codex"}); err != nil {
		t.Fatalf("a1 should still post: %v", err)
	}

	// Markdown export contains key sections.
	md, err := s.ExportRoomMarkdown(ctx, "general")
	if err != nil {
		t.Fatalf("export markdown: %v", err)
	}
	for _, want := range []string{"# #general", "## Participants & Session Bindings", "## Decisions", "## Transcript", "Claude", "Codex"} {
		if !strings.Contains(md, want) {
			t.Fatalf("export missing %q:\n%s", want, md)
		}
	}
}

func TestReconnectUnreadCatchupCommitSearchAbortIfHumanAndRoomArchive(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	// 1. #general title can be renamed freely, while archiving #general is blocked.
	newTitle := "Main Lobby"
	updatedGen, _, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{Title: &newTitle})
	if err != nil || updatedGen.Title != "Main Lobby" {
		t.Fatalf("rename #general failed: room=%+v err=%v", updatedGen, err)
	}
	arch := true
	if _, _, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{Archived: &arch}); err == nil {
		t.Fatalf("expected error when archiving #general")
	}

	// Non-default room can be archived and filtered from ListRooms(includeArchived=false).
	_, err = s.CreateRoom(ctx, domain.CreateRoomInput{Slug: "sprint-done", Title: "Finished Sprint"})
	if err != nil {
		t.Fatalf("create sprint-done: %v", err)
	}
	archRoom, _, err := s.UpdateRoom(ctx, "sprint-done", domain.UpdateRoomInput{Archived: &arch})
	if err != nil || !archRoom.Archived {
		t.Fatalf("archive room failed: room=%+v err=%v", archRoom, err)
	}
	activeRooms, err := s.ListRooms(ctx, false)
	if err != nil || len(activeRooms) != 1 || activeRooms[0].Slug != "general" {
		t.Fatalf("expected only active #general, got %+v err=%v", activeRooms, err)
	}
	allRooms, err := s.ListRooms(ctx, true)
	if err != nil || len(allRooms) != 2 {
		t.Fatalf("expected 2 total rooms including archived, got %+v err=%v", allRooms, err)
	}

	// 2. Human nickname customization defaults cleanly and updates across rooms.
	h1, err := s.EnsureHumanMember(ctx, "general", "")
	if err != nil || h1.DisplayName != "Human" {
		t.Fatalf("expected default human name 'Human', got %+v err=%v", h1, err)
	}
	hRenamed, _, err := s.RenameHumanMembers(ctx, "general", "Haku")
	if err != nil || hRenamed.DisplayName != "Haku" || hRenamed.MemberID != h1.MemberID {
		t.Fatalf("rename human failed: %+v err=%v", hRenamed, err)
	}

	// 3. Reconnect catch-up: agent joins, leaves cursor at seq 1, misses msgs 2..3, reconnects -> gets unread_messages!
	leadJoin1, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Antigravity-Lead",
		ConversationRef: "lead-conv",
	})
	if err != nil {
		t.Fatalf("lead join 1: %v", err)
	}
	revJoin, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Codex-Reviewer",
		ConversationRef: "rev-conv",
	})
	if err != nil {
		t.Fatalf("rev join: %v", err)
	}

	// Post #1 with commit SHA + pending review.
	p1, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:         "general",
		MemberID:     leadJoin1.Member.MemberID,
		Content:      "Adapter fixes ready for review.",
		Kind:         domain.KindProposal,
		CommitSHA:    "A1B2C3D4E5F6",
		ReviewStatus: domain.ReviewPending,
	})
	if err != nil || !p1.Posted || p1.Message.CommitSHA != "a1b2c3d4e5f6" {
		t.Fatalf("post with commit failed: %+v err=%v", p1, err)
	}
	if _, err := s.MarkRead(ctx, "general", leadJoin1.Member.MemberID, 1); err != nil {
		t.Fatalf("mark read 1: %v", err)
	}

	// Reviewer posts #2 approving commit a1b2c3d4e5f6; human posts #3.
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:         "general",
		MemberID:     revJoin.Member.MemberID,
		Content:      "Verified offline suite passes.",
		Kind:         domain.KindDecision,
		CommitSHA:    "a1b2c3d4e5f6",
		ReviewStatus: domain.ReviewApproved,
	}); err != nil {
		t.Fatalf("post #2: %v", err)
	}
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: hRenamed.MemberID,
		Content:  "Nice work, Haku approves.",
	}); err != nil {
		t.Fatalf("post #3: %v", err)
	}

	// Lead reconnects -> previous_last_read_seq=1, unread_count=2, unread_messages=[#2,#3].
	leadReconnect, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Antigravity-Lead",
		ConversationRef: "lead-conv",
	})
	if err != nil {
		t.Fatalf("lead reconnect: %v", err)
	}
	if leadReconnect.PreviousLastReadSeq != 1 || leadReconnect.UnreadCount != 2 || len(leadReconnect.UnreadMessages) != 2 {
		t.Fatalf("unexpected unread catchup on reconnect: %+v", leadReconnect)
	}
	if leadReconnect.UnreadMessages[0].Seq != 2 || leadReconnect.UnreadMessages[1].Seq != 3 {
		t.Fatalf("unexpected unread message seqs: %+v", leadReconnect.UnreadMessages)
	}

	// read_messages with member_id + mark_read=true resumes from cursor 1 and advances it to 3.
	readCur, err := s.ReadMessages(ctx, domain.ReadMessagesInput{
		Room:            "general",
		MemberID:        leadReconnect.Member.MemberID,
		UseMemberCursor: true,
		MarkRead:        true,
	})
	if err != nil || readCur.AfterSeq != 1 || len(readCur.Messages) != 2 {
		t.Fatalf("cursor read failed: %+v err=%v", readCur, err)
	}
	mAfterRead, err := s.GetMember(ctx, "general", leadReconnect.Member.MemberID)
	if err != nil || mAfterRead.LastReadSeq != 3 {
		t.Fatalf("expected last_read_seq=3 after mark_read, got %+v err=%v", mAfterRead, err)
	}

	// 4. abort_if_human gentle guard: allows peer AI message #4 at exp=3, aborts when human posts #5!
	exp3 := int64(3)
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: revJoin.Member.MemberID,
		Content:  "Peer AI update #4",
	}); err != nil {
		t.Fatalf("post #4: %v", err)
	}
	gentleOK, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:            "general",
		MemberID:        leadJoin1.Member.MemberID,
		Content:         "Continuing with AI update in context",
		ExpectedLastSeq: &exp3,
		AbortIfHuman:    true,
	})
	if err != nil || !gentleOK.Posted || !gentleOK.Stale || gentleOK.HasHumanInterjection || len(gentleOK.MissedMessages) != 1 {
		t.Fatalf("abort_if_human should allow peer AI stale post: %+v err=%v", gentleOK, err)
	}

	// Now human posts #6, so exp5 fails under abort_if_human.
	exp5 := gentleOK.CurrentSeq
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: hRenamed.MemberID,
		Content:  "Wait, check edge case",
	}); err != nil {
		t.Fatalf("post #6 human: %v", err)
	}
	gentleAbort, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:            "general",
		MemberID:        leadJoin1.Member.MemberID,
		Content:         "Should abort due to human",
		ExpectedLastSeq: &exp5,
		AbortIfHuman:    true,
	})
	if err != nil || gentleAbort.Posted || !gentleAbort.HasHumanInterjection || len(gentleAbort.MissedMessages) != 1 {
		t.Fatalf("abort_if_human should abort on human interjection: %+v err=%v", gentleAbort, err)
	}

	// 5. search_messages by commit_sha prefix & review_status.
	searchRes, err := s.SearchMessages(ctx, domain.SearchMessagesInput{
		CommitSHA:    "a1b2c3d",
		ReviewStatus: domain.ReviewApproved,
	})
	if err != nil || len(searchRes.Messages) != 1 || searchRes.Messages[0].Seq != 2 {
		t.Fatalf("commit search failed: %+v err=%v", searchRes, err)
	}
}

func TestWorkingStatusMigrationAndSessionHeartbeatReaping(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy-migrate.db")

	// Seed a legacy database whose members.status CHECK constraint lacks 'working' and has FK message data.
	rawDB, err := sql.Open("sqlite", dbPath+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	legacyDDL := `
CREATE TABLE rooms (
    slug TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    topic TEXT NOT NULL DEFAULT '',
    paused INTEGER NOT NULL DEFAULT 0,
    max_auto_turns INTEGER NOT NULL DEFAULT 12,
    auto_turns_used INTEGER NOT NULL DEFAULT 0,
    latest_seq INTEGER NOT NULL DEFAULT 1,
    human_last_read_seq INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE members (
    member_id TEXT PRIMARY KEY,
    room_slug TEXT NOT NULL REFERENCES rooms(slug) ON DELETE CASCADE,
    agent_id TEXT NOT NULL,
    display_name TEXT NOT NULL,
    is_human INTEGER NOT NULL DEFAULT 0,
    role TEXT NOT NULL DEFAULT '',
    client_type TEXT NOT NULL DEFAULT 'unknown',
    conversation_ref TEXT NOT NULL DEFAULT '',
    workspace TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'online' CHECK (status IN ('online', 'listening', 'thinking', 'idle', 'offline')),
    muted INTEGER NOT NULL DEFAULT 0,
    removed INTEGER NOT NULL DEFAULT 0,
    last_read_seq INTEGER NOT NULL DEFAULT 0,
    mcp_session_id TEXT NOT NULL DEFAULT '',
    joined_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL
);
CREATE TABLE messages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    room_slug TEXT NOT NULL REFERENCES rooms(slug) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    member_id TEXT NOT NULL REFERENCES members(member_id),
    author_name TEXT NOT NULL,
    author_is_human INTEGER NOT NULL DEFAULT 0,
    kind TEXT NOT NULL DEFAULT 'chat',
    content TEXT NOT NULL,
    reply_to_seq INTEGER,
    mentions_json TEXT NOT NULL DEFAULT '[]',
    is_decision INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);`
	oldTS := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339Nano)
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO rooms (slug, title, created_at, updated_at) VALUES ('general', 'General', ?, ?)`, oldTS, oldTS); err != nil {
		t.Fatalf("seed legacy room: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO members (member_id, room_slug, agent_id, display_name, status, mcp_session_id, joined_at, last_seen_at) VALUES ('mem_legacy_1', 'general', 'codex', 'Codex-Reviewer', 'idle', 'sess_alive', ?, ?)`, oldTS, oldTS); err != nil {
		t.Fatalf("seed legacy member: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO messages (room_slug, seq, member_id, author_name, content, created_at) VALUES ('general', 1, 'mem_legacy_1', 'Codex-Reviewer', 'Legacy message preserved', ?)`, oldTS); err != nil {
		t.Fatalf("seed legacy message: %v", err)
	}
	_ = rawDB.Close()

	// Re-open with store.Open -> migrates schema safely preserving all rows.
	s, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open migrated store: %v", err)
	}
	defer func() { _ = s.Close() }()

	msgs, err := s.ReadMessages(ctx, domain.ReadMessagesInput{Room: "general", Limit: 10})
	if err != nil || len(msgs.Messages) != 1 || msgs.Messages[0].Content != "Legacy message preserved" {
		t.Fatalf("expected legacy message preserved, got %+v err=%v", msgs, err)
	}

	// Note Open() resets status='offline', mcp_session_id=''; verify StatusWorking now succeeds!
	// Wait: test active session protection + TouchMember revival too.
	jLive, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "LiveCoder",
		ConversationRef: "live-coder-conv",
		MCPSessionID:    "sess_live_bridge",
	})
	if err != nil {
		t.Fatalf("join live coder: %v", err)
	}
	mWork, changed, err := s.SetMemberStatus(ctx, "general", jLive.Member.MemberID, domain.StatusWorking)
	if err != nil || !changed || mWork.Status != domain.StatusWorking {
		t.Fatalf("set working status failed: m=%+v changed=%v err=%v", mWork, changed, err)
	}

	// Reaping with active session present MUST NOT drop active coder to offline even if idleAfter/offlineAfter are tiny!
	// Note workingTimeout has a 15m floor, so working stays working within 15m; even if it later became idle, live session never marks offline.
	reaped, err := s.ReapStaleMembers(ctx, nil, map[string]bool{"sess_live_bridge": true}, 1*time.Millisecond, 2*time.Millisecond)
	if err != nil {
		t.Fatalf("reap with live session: %v", err)
	}
	for _, r := range reaped {
		if r.MemberID == jLive.Member.MemberID {
			t.Fatalf("expected active session working member not to be reaped, got %+v", r)
		}
	}

	// Once MCP session closes (not in activeSessions), stale member reaps to offline after offlineAfter.
	time.Sleep(10 * time.Millisecond)
	reapedOff, err := s.ReapStaleMembers(ctx, nil, nil, 1*time.Millisecond, 2*time.Millisecond)
	if err != nil {
		t.Fatalf("reap dead session: %v", err)
	}
	var gotOffline bool
	for _, r := range reapedOff {
		if r.MemberID == jLive.Member.MemberID && r.Status == domain.StatusOffline {
			gotOffline = true
		}
	}
	if !gotOffline {
		t.Fatalf("expected disconnected member reaped to offline, got %+v", reapedOff)
	}

	// BindMCPSessionIfOnline must NOT revive an offline member.
	if err := s.BindMCPSessionIfOnline(ctx, "general", jLive.Member.MemberID, "sess_should_not_revive"); err != nil {
		t.Fatalf("BindMCPSessionIfOnline on offline member: %v", err)
	}
	stillOff, err := s.GetMember(ctx, "general", jLive.Member.MemberID)
	if err != nil || stillOff.Status != domain.StatusOffline || stillOff.MCPSessionID != "" {
		t.Fatalf("expected offline member unchanged by BindMCPSessionIfOnline, got %+v err=%v", stillOff, err)
	}

	// TouchMember revives offline member back to online & refreshes mcp_session_id.
	revived, revivedChanged, err := s.TouchMember(ctx, "general", jLive.Member.MemberID, "sess_rebound_2")
	if err != nil || !revivedChanged || revived.Status != domain.StatusOnline || revived.MCPSessionID != "sess_rebound_2" {
		t.Fatalf("touch member revival failed: m=%+v changed=%v err=%v", revived, revivedChanged, err)
	}
}

func TestDeliveredVsReadCursorsAndMigration(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	sender, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Claude",
		ConversationRef: "sender-conv",
	})
	if err != nil {
		t.Fatalf("join sender: %v", err)
	}

	// Post #1 and #2 before listener joins.
	for i := 1; i <= 2; i++ {
		if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
			Room:     "general",
			MemberID: sender.Member.MemberID,
			Content:  fmt.Sprintf("Pre-join msg #%d", i),
		}); err != nil {
			t.Fatalf("post #%d: %v", i, err)
		}
	}

	// Fresh join initializes both last_read_seq and last_delivered_seq to latest_seq (2).
	listener, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Codex-Listener",
		ConversationRef: "listener-conv",
	})
	if err != nil {
		t.Fatalf("join listener: %v", err)
	}
	if listener.Member.LastReadSeq != 2 || listener.Member.LastDeliveredSeq != 2 {
		t.Fatalf("expected fresh join cursors at 2, got read=%d delivered=%d", listener.Member.LastReadSeq, listener.Member.LastDeliveredSeq)
	}

	// Sender posts #3 and #4 while listener is offline/listening.
	for i := 3; i <= 4; i++ {
		if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
			Room:     "general",
			MemberID: sender.Member.MemberID,
			Content:  fmt.Sprintf("Unread msg #%d", i),
		}); err != nil {
			t.Fatalf("post #%d: %v", i, err)
		}
	}

	// EnterWait advances ONLY last_delivered_seq, never last_read_seq.
	mWait, _, _, err := s.EnterWait(ctx, "general", listener.Member.MemberID, 3)
	if err != nil {
		t.Fatalf("enter wait: %v", err)
	}
	if mWait.LastDeliveredSeq != 3 || mWait.LastReadSeq != 2 {
		t.Fatalf("expected EnterWait to advance only delivered=3 and keep read=2, got delivered=%d read=%d", mWait.LastDeliveredSeq, mWait.LastReadSeq)
	}

	// MarkDelivered advances ONLY last_delivered_seq, never last_read_seq.
	mDeliv, err := s.MarkDelivered(ctx, "general", listener.Member.MemberID, 4)
	if err != nil {
		t.Fatalf("mark delivered: %v", err)
	}
	if mDeliv.LastDeliveredSeq != 4 || mDeliv.LastReadSeq != 2 {
		t.Fatalf("expected MarkDelivered to advance only delivered=4 and keep read=2, got delivered=%d read=%d", mDeliv.LastDeliveredSeq, mDeliv.LastReadSeq)
	}

	// read_messages(member_id=...) without after_seq continues using last_read_seq (2).
	unreadRead, err := s.ReadMessages(ctx, domain.ReadMessagesInput{
		Room:            "general",
		MemberID:        listener.Member.MemberID,
		UseMemberCursor: true,
		MarkRead:        false,
	})
	if err != nil {
		t.Fatalf("read messages without mark_read: %v", err)
	}
	if unreadRead.AfterSeq != 2 || unreadRead.LastReadSeq != 2 || len(unreadRead.Messages) != 2 || unreadRead.Messages[0].Seq != 3 || unreadRead.Messages[1].Seq != 4 {
		t.Fatalf("unexpected cursor read when mark_read=false: %+v", unreadRead)
	}

	// JoinRoom reconnect uses last_read_seq (2) so listener-only messages stay unread.
	rejoin, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Codex-Listener",
		ConversationRef: "listener-conv",
	})
	if err != nil {
		t.Fatalf("rejoin listener: %v", err)
	}
	if rejoin.PreviousLastReadSeq != 2 || rejoin.UnreadCount != 2 || len(rejoin.UnreadMessages) != 2 {
		t.Fatalf("expected unread_messages=[#3,#4] on reconnect, got %+v", rejoin)
	}

	// MarkRead(3) advances last_read_seq to 3 while preserving higher last_delivered_seq=4.
	mRead3, err := s.MarkRead(ctx, "general", listener.Member.MemberID, 3)
	if err != nil {
		t.Fatalf("mark read 3: %v", err)
	}
	if mRead3.LastReadSeq != 3 || mRead3.LastDeliveredSeq != 4 {
		t.Fatalf("expected read=3 delivered=4, got read=%d delivered=%d", mRead3.LastReadSeq, mRead3.LastDeliveredSeq)
	}

	// read_messages(mark_read=true) advances last_read_seq to 4.
	consumed, err := s.ReadMessages(ctx, domain.ReadMessagesInput{
		Room:            "general",
		MemberID:        listener.Member.MemberID,
		UseMemberCursor: true,
		MarkRead:        true,
	})
	if err != nil || consumed.AfterSeq != 3 || consumed.LastReadSeq != 4 || len(consumed.Messages) != 1 || consumed.Messages[0].Seq != 4 {
		t.Fatalf("expected consumed=[#4] with last_read_seq=4, got %+v err=%v", consumed, err)
	}

	// MarkRead past last_delivered_seq also ensures last_delivered_seq >= last_read_seq.
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: sender.Member.MemberID,
		Content:  "Direct read msg #5",
	}); err != nil {
		t.Fatalf("post #5: %v", err)
	}
	mRead5, err := s.MarkRead(ctx, "general", listener.Member.MemberID, 5)
	if err != nil {
		t.Fatalf("mark read 5: %v", err)
	}
	if mRead5.LastReadSeq != 5 || mRead5.LastDeliveredSeq != 5 {
		t.Fatalf("expected MarkRead(5) to keep delivered >= read (5/5), got read=%d delivered=%d", mRead5.LastReadSeq, mRead5.LastDeliveredSeq)
	}

	// PostMessage advances both last_read_seq and last_delivered_seq to the new seq.
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: sender.Member.MemberID,
		Content:  "Msg #6",
	}); err != nil {
		t.Fatalf("post #6: %v", err)
	}
	_, _, mAfterPost, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: listener.Member.MemberID,
		Content:  "Reply #7",
	})
	if err != nil {
		t.Fatalf("post #7: %v", err)
	}
	if mAfterPost.LastReadSeq != 7 || mAfterPost.LastDeliveredSeq != 7 {
		t.Fatalf("expected PostMessage to advance both cursors to 7, got read=%d delivered=%d", mAfterPost.LastReadSeq, mAfterPost.LastDeliveredSeq)
	}

	res8, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: sender.Member.MemberID,
		Content:  "Unread peer message #8",
	})
	if err != nil || !res8.Posted || res8.CurrentSeq != 8 {
		t.Fatalf("post #8: res=%+v err=%v", res8, err)
	}
	exp7 := int64(7)
	res9, _, mStalePost, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:            "general",
		MemberID:        listener.Member.MemberID,
		Content:         "Stale non-abort reply #9",
		ExpectedLastSeq: &exp7,
		AbortIfStale:    false,
	})
	if err != nil {
		t.Fatalf("stale post #9: %v", err)
	}
	if !res9.Posted || !res9.Stale || res9.CurrentSeq != 9 || len(res9.MissedMessages) != 1 || res9.MissedMessages[0].Seq != 8 {
		t.Fatalf("unexpected stale post #9 result: %+v", res9)
	}
	if mStalePost.LastReadSeq != 7 || mStalePost.LastDeliveredSeq != 9 {
		t.Fatalf("expected stale non-abort PostMessage to keep last_read_seq=7 (at expected_last_seq) while last_delivered_seq=9, got read=%d delivered=%d", mStalePost.LastReadSeq, mStalePost.LastDeliveredSeq)
	}

	// Migration test: existing database with 'working' status check but missing last_delivered_seq.
	migPath := filepath.Join(t.TempDir(), "migrate-delivered.db")
	rawDB, err := sql.Open("sqlite", migPath+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatalf("open raw migrate db: %v", err)
	}
	preDeliveredDDL := `
CREATE TABLE rooms (
    slug TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    topic TEXT NOT NULL DEFAULT '',
    paused INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
    archived INTEGER NOT NULL DEFAULT 0 CHECK (archived IN (0, 1)),
    max_auto_turns INTEGER NOT NULL DEFAULT 12 CHECK (max_auto_turns >= 0),
    auto_turns_used INTEGER NOT NULL DEFAULT 0 CHECK (auto_turns_used >= 0),
    latest_seq INTEGER NOT NULL DEFAULT 8 CHECK (latest_seq >= 0),
    human_last_read_seq INTEGER NOT NULL DEFAULT 0 CHECK (human_last_read_seq >= 0),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE members (
    member_id TEXT PRIMARY KEY,
    room_slug TEXT NOT NULL REFERENCES rooms(slug) ON DELETE CASCADE,
    agent_id TEXT NOT NULL,
    display_name TEXT NOT NULL,
    is_human INTEGER NOT NULL DEFAULT 0 CHECK (is_human IN (0, 1)),
    role TEXT NOT NULL DEFAULT '',
    client_type TEXT NOT NULL DEFAULT 'unknown',
    conversation_ref TEXT NOT NULL DEFAULT '',
    workspace TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'online' CHECK (status IN ('online', 'listening', 'thinking', 'working', 'idle', 'offline')),
    muted INTEGER NOT NULL DEFAULT 0 CHECK (muted IN (0, 1)),
    removed INTEGER NOT NULL DEFAULT 0 CHECK (removed IN (0, 1)),
    last_read_seq INTEGER NOT NULL DEFAULT 0 CHECK (last_read_seq >= 0),
    mcp_session_id TEXT NOT NULL DEFAULT '',
    joined_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL
);`
	nowTS := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := rawDB.Exec(preDeliveredDDL); err != nil {
		t.Fatalf("seed pre-delivered schema: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO rooms (slug, title, latest_seq, created_at, updated_at) VALUES ('general', 'General', 8, ?, ?)`, nowTS, nowTS); err != nil {
		t.Fatalf("seed room: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO members (member_id, room_slug, agent_id, display_name, last_read_seq, joined_at, last_seen_at) VALUES ('mem_mig_1', 'general', 'claude', 'Claude', 5, ?, ?)`, nowTS, nowTS); err != nil {
		t.Fatalf("seed member: %v", err)
	}
	_ = rawDB.Close()

	migStore, err := store.Open(ctx, migPath)
	if err != nil {
		t.Fatalf("open migrated store: %v", err)
	}
	migMember, err := migStore.GetMember(ctx, "general", "mem_mig_1")
	if err != nil {
		t.Fatalf("get migrated member: %v", err)
	}
	if migMember.LastReadSeq != 5 || migMember.LastDeliveredSeq != 5 {
		t.Fatalf("expected backfilled last_delivered_seq=5, got read=%d delivered=%d", migMember.LastReadSeq, migMember.LastDeliveredSeq)
	}
	if _, err := migStore.MarkDelivered(ctx, "general", "mem_mig_1", 8); err != nil {
		t.Fatalf("advance migrated delivered seq: %v", err)
	}
	_ = migStore.Close()

	// Reopening must not overwrite last_delivered_seq back to last_read_seq.
	migStore2, err := store.Open(ctx, migPath)
	if err != nil {
		t.Fatalf("reopen migrated store: %v", err)
	}
	defer func() { _ = migStore2.Close() }()
	migMember2, err := migStore2.GetMember(ctx, "general", "mem_mig_1")
	if err != nil {
		t.Fatalf("get reopened migrated member: %v", err)
	}
	if migMember2.LastReadSeq != 5 || migMember2.LastDeliveredSeq != 8 {
		t.Fatalf("expected reopen to preserve read=5 delivered=8, got read=%d delivered=%d", migMember2.LastReadSeq, migMember2.LastDeliveredSeq)
	}
}

func TestGCAttachmentsModesSafetyAndDryRun(t *testing.T) {
	ctx := context.Background()
	s, dbPath := openTestStore(t)

	agent, err := s.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Builder"})
	if err != nil {
		t.Fatalf("join general: %v", err)
	}
	archRoom, err := s.CreateRoom(ctx, domain.CreateRoomInput{Slug: "done-work", Title: "Done", Topic: "Archive test"})
	if err != nil {
		t.Fatalf("create done-work: %v", err)
	}
	archAgent, err := s.JoinRoom(ctx, domain.JoinRoomInput{Room: archRoom.Slug, AgentName: "Builder"})
	if err != nil {
		t.Fatalf("join done-work: %v", err)
	}

	// 1. Active referenced recent attachment in #general (must survive default, archived-only, and older-than-days=1).
	attKeep, err := s.SaveAttachment(ctx, "general", "keep.png", "image/png", strings.NewReader("PNGKEEP"))
	if err != nil {
		t.Fatalf("save keep: %v", err)
	}
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:          "general",
		MemberID:      agent.Member.MemberID,
		Content:       "Active referenced file",
		AttachmentIDs: []string{attKeep.ID},
	}); err != nil {
		t.Fatalf("post keep: %v", err)
	}

	// 2. Active referenced old attachment in #general (>30 days old).
	attOld, err := s.SaveAttachment(ctx, "general", "old.png", "image/png", strings.NewReader("PNGOLD!!"))
	if err != nil {
		t.Fatalf("save old: %v", err)
	}
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:          "general",
		MemberID:      agent.Member.MemberID,
		Content:       "Old referenced file",
		AttachmentIDs: []string{attOld.ID},
	}); err != nil {
		t.Fatalf("post old: %v", err)
	}
	oldTS := time.Now().UTC().Add(-40 * 24 * time.Hour).Format(time.RFC3339Nano)
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite to backdate attOld: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `UPDATE attachments SET created_at = ? WHERE id = ?`, oldTS, attOld.ID); err != nil {
		_ = rawDB.Close()
		t.Fatalf("backdate attOld: %v", err)
	}
	_ = rawDB.Close()

	// 3. Unreferenced fresh draft upload in #general (protected by 60m grace window unless grace=0).
	attDraft, err := s.SaveAttachment(ctx, "general", "draft.txt", "text/plain", strings.NewReader("draft payload"))
	if err != nil {
		t.Fatalf("save draft: %v", err)
	}

	// 4. Referenced attachment whose disk file already disappeared (missing_file).
	attMissing, err := s.SaveAttachment(ctx, "general", "gone.txt", "text/plain", strings.NewReader("gone"))
	if err != nil {
		t.Fatalf("save missing: %v", err)
	}
	if err := os.Remove(attMissing.LocalPath); err != nil {
		t.Fatalf("remove gone.txt: %v", err)
	}

	// 5. Orphaned file on disk inside AttachmentsDir()/general without any DB row (backdated > 2h).
	orphanPath := filepath.Join(s.AttachmentsDir(), "general", "orphan-temp.bin")
	if err := os.WriteFile(orphanPath, []byte("orphan-bytes"), 0o644); err != nil {
		t.Fatalf("write orphan: %v", err)
	}
	twoHoursAgo := time.Now().UTC().Add(-2 * time.Hour)
	if err := os.Chtimes(orphanPath, twoHoursAgo, twoHoursAgo); err != nil {
		t.Fatalf("chtimes orphan: %v", err)
	}

	// 6. Referenced attachment inside an archived room (#done-work).
	attArch, err := s.SaveAttachment(ctx, archRoom.Slug, "arch.png", "image/png", strings.NewReader("ARCHIVED_DATA"))
	if err != nil {
		t.Fatalf("save archived: %v", err)
	}
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:          archRoom.Slug,
		MemberID:      archAgent.Member.MemberID,
		Content:       "Archived artifact",
		AttachmentIDs: []string{attArch.ID},
	}); err != nil {
		t.Fatalf("post archived: %v", err)
	}
	archTrue := true
	if _, _, err := s.UpdateRoom(ctx, archRoom.Slug, domain.UpdateRoomInput{Archived: &archTrue}); err != nil {
		t.Fatalf("archive room: %v", err)
	}

	// Default safe GC dry-run (60m grace): should plan missing_file + orphan_file ONLY, keeping fresh draft, active keep, old, and archived.
	dryDefault, err := s.GCAttachments(ctx, domain.GCAttachmentsInput{DryRun: true})
	if err != nil {
		t.Fatalf("dry default gc: %v", err)
	}
	if !dryDefault.DryRun || dryDefault.DBRowsDeleted != 1 || dryDefault.MissingFileRowsDeleted != 1 || dryDefault.OrphanFilesDeleted != 1 || dryDefault.FilesDeleted != 1 {
		t.Fatalf("unexpected dry default gc: %+v", dryDefault)
	}
	// Disk/DB must remain unchanged after DryRun.
	if _, err := os.Stat(orphanPath); err != nil {
		t.Fatalf("expected orphan file preserved on dry run: %v", err)
	}

	// Real default GC (60m grace): cleans missing_file row and orphan_file, keeps fresh draft & active files.
	realDefault, err := s.GCAttachments(ctx, domain.GCAttachmentsInput{})
	if err != nil {
		t.Fatalf("real default gc: %v", err)
	}
	if realDefault.DBRowsDeleted != 1 || realDefault.OrphanFilesDeleted != 1 || realDefault.BytesFreed != int64(len("orphan-bytes")) {
		t.Fatalf("unexpected real default gc: %+v", realDefault)
	}
	if _, err := os.Stat(orphanPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected orphan file deleted, stat err=%v", err)
	}
	if _, err := s.GetAttachment(ctx, attMissing.ID); err == nil {
		t.Fatalf("expected missing_file DB row removed")
	}
	if _, err := os.Stat(attDraft.LocalPath); err != nil {
		t.Fatalf("expected fresh unreferenced draft protected by 60m grace: %v", err)
	}

	// Explicit --unreferenced-only --grace-minutes 0 removes fresh draft while sparing active referenced keep/old.
	zero := 0
	unrefRes, err := s.GCAttachments(ctx, domain.GCAttachmentsInput{
		UnreferencedOnly: true,
		GraceMinutes:     &zero,
	})
	if err != nil {
		t.Fatalf("unreferenced grace=0 gc: %v", err)
	}
	if unrefRes.DBRowsDeleted != 1 || unrefRes.FilesDeleted != 1 || unrefRes.BytesFreed != int64(len("draft payload")) {
		t.Fatalf("unexpected unreferenced gc: %+v", unrefRes)
	}
	if _, err := os.Stat(attDraft.LocalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected draft deleted, stat err=%v", err)
	}

	// --archived-only deletes #done-work attachments + empty room dir while keeping #general intact.
	archRes, err := s.GCAttachments(ctx, domain.GCAttachmentsInput{ArchivedOnly: true})
	if err != nil {
		t.Fatalf("archived-only gc: %v", err)
	}
	if archRes.DBRowsDeleted != 1 || archRes.FilesDeleted != 1 || archRes.EmptyDirsRemoved != 1 || archRes.BytesFreed != int64(len("ARCHIVED_DATA")) {
		t.Fatalf("unexpected archived-only gc: %+v", archRes)
	}
	if _, err := os.Stat(attArch.LocalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected archived file deleted: %v", err)
	}

	// --older-than-days 30 removes attOld while sparing attKeep!
	oldRes, err := s.GCAttachments(ctx, domain.GCAttachmentsInput{OlderThanDays: 30})
	if err != nil {
		t.Fatalf("older-than-days gc: %v", err)
	}
	if oldRes.DBRowsDeleted != 1 || oldRes.FilesDeleted != 1 || oldRes.BytesFreed != int64(len("PNGOLD!!")) {
		t.Fatalf("unexpected older-than-days gc: %+v", oldRes)
	}
	if _, err := s.GetAttachment(ctx, attKeep.ID); err != nil {
		t.Fatalf("expected attKeep preserved in DB: %v", err)
	}
	if _, err := os.Stat(attKeep.LocalPath); err != nil {
		t.Fatalf("expected attKeep preserved on disk: %v", err)
	}
}

func TestApprovalQuestionRoundTripAndAutoWakeMCPDisconnectLifecycle(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	asker, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Codex-Auto",
		ClientType:      "codex",
		ConversationRef: "01a26e44-1111-7222-8333-444444444444",
		MCPSessionID:    "sess_codex_1",
		AutoWake:        true,
	})
	if err != nil {
		t.Fatalf("join codex-auto: %v", err)
	}
	nonAuto, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Regular-MCP",
		ClientType:      "claude-code",
		ConversationRef: "reg-1",
		MCPSessionID:    "sess_codex_1",
		AutoWake:        false,
	})
	if err != nil {
		t.Fatalf("join non-auto: %v", err)
	}
	alreadyOff, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Codex-AlreadyOff",
		ClientType:      "codex",
		ConversationRef: "01a26e44-9999-7222-8333-444444444444",
		MCPSessionID:    "sess_codex_1",
		AutoWake:        true,
	})
	if err != nil {
		t.Fatalf("join already-off: %v", err)
	}
	if _, _, err := s.SetMemberStatus(ctx, "general", alreadyOff.Member.MemberID, domain.StatusOffline); err != nil {
		t.Fatalf("mark alreadyOff offline: %v", err)
	}

	// Re-bind alreadyOff mcp_session_id via writer update isn't allowed on offline (SetMemberStatus cleared it); test DisconnectMCPSession directly on active ones + ReapStaleMembers on AutoWake.
	// 1. Approval questionnaire round-trip: optional comment allowed (both empty and non-empty).
	q1, msg1, _, _, err := s.CreateQuestion(ctx, domain.AskUserInput{
		Room:     "general",
		MemberID: asker.Member.MemberID,
		Kind:     domain.QuestionKindApproval,
		Questions: []domain.QuestionItemInput{
			{Prompt: "是否同意先上线版本 A？"},
		},
	})
	if err != nil {
		t.Fatalf("CreateQuestion approval: %v", err)
	}
	if q1.Kind != domain.QuestionKindApproval || len(q1.Items[0].Options) != 3 || msg1.Question == nil || msg1.Question.Kind != domain.QuestionKindApproval {
		t.Fatalf("unexpected created approval question: %+v", q1)
	}
	fetched, err := s.GetQuestion(ctx, q1.ID)
	if err != nil || fetched.Kind != domain.QuestionKindApproval {
		t.Fatalf("GetQuestion approval mismatch: %+v err=%v", fetched, err)
	}
	ansQ1, _, reply1, _, _, err := s.AnswerQuestion(ctx, domain.AnswerQuestionInput{
		QuestionID: q1.ID,
		Answers: []domain.QuestionItemAnswer{
			{QuestionID: q1.Items[0].ID, SelectedOptionIDs: []string{"defer"}},
		},
		Note: "",
	})
	if err != nil {
		t.Fatalf("AnswerQuestion without comment: %v", err)
	}
	if ansQ1.Status != domain.QuestionAnswered || !strings.Contains(reply1.Content, "**◷ 待定**") || strings.Contains(reply1.Content, "评论：") {
		t.Fatalf("unexpected empty-comment approval reply: %q", reply1.Content)
	}
	if !reply1.TimelineHidden || reply1.QuestionID != q1.ID || reply1.Question == nil || len(ansQ1.Responses) != 1 || ansQ1.Responses[0].Respondent == "" {
		t.Fatalf("expected hidden timeline reply linked to question with response entry, got reply=%+v ans=%+v", reply1, ansQ1)
	}
	waitMsgs, _, err := s.ReadMessagesForWaiter(ctx, asker.Member, 0, true)
	if err != nil || len(waitMsgs) == 0 || waitMsgs[len(waitMsgs)-1].Seq != reply1.Seq || waitMsgs[len(waitMsgs)-1].Question == nil {
		t.Fatalf("expected ReadMessagesForWaiter to deliver hidden question reply, got %+v err=%v", waitMsgs, err)
	}
	readRes, err := s.ReadMessages(ctx, domain.ReadMessagesInput{Room: "general", AfterSeq: 0})
	if err != nil || len(readRes.Messages) < 2 || readRes.Messages[len(readRes.Messages)-1].Seq != reply1.Seq {
		t.Fatalf("expected ReadMessages reconnect catchup to retain reply1, got %+v err=%v", readRes.Messages, err)
	}
	searchRes, err := s.SearchMessages(ctx, domain.SearchMessagesInput{Room: "general", Query: q1.Title})
	if err != nil {
		t.Fatalf("SearchMessages failed: %v", err)
	}
	for _, sm := range searchRes.Messages {
		if sm.Seq == reply1.Seq {
			t.Fatalf("expected SearchMessages to skip timeline_hidden reply seq %d", reply1.Seq)
		}
	}
	md, err := s.ExportRoomMarkdown(ctx, "general")
	if err != nil {
		t.Fatalf("ExportRoomMarkdown failed: %v", err)
	}
	if strings.Contains(md, fmt.Sprintf("### #%d", reply1.Seq)) || strings.Count(md, "**[确认回复]") != 1 {
		t.Fatalf("expected export to embed resolution under original question without duplicate transcript entry:\n%s", md)
	}

	// 2. DisconnectMCPSession puts auto_wake=true online members into idle (NOT offline), while non-auto_wake goes offline.
	affected, err := s.DisconnectMCPSession(ctx, "sess_codex_1")
	if err != nil || len(affected) != 2 {
		t.Fatalf("DisconnectMCPSession expected 2 affected, got %d err=%v", len(affected), err)
	}
	autoAfter, err := s.GetMember(ctx, "general", asker.Member.MemberID)
	if err != nil || autoAfter.Status != domain.StatusIdle || autoAfter.MCPSessionID != "" {
		t.Fatalf("expected auto_wake member to transition to idle on MCP disconnect, got %+v err=%v", autoAfter, err)
	}
	nonAutoAfter, err := s.GetMember(ctx, "general", nonAuto.Member.MemberID)
	if err != nil || nonAutoAfter.Status != domain.StatusOffline {
		t.Fatalf("expected non-auto_wake member to transition to offline on MCP disconnect, got %+v err=%v", nonAutoAfter, err)
	}

	// 3. ReapStaleMembers never demotes auto_wake=true members to offline on inactivity.
	time.Sleep(10 * time.Millisecond)
	reaped, err := s.ReapStaleMembers(ctx, nil, nil, 1*time.Millisecond, 2*time.Millisecond)
	if err != nil {
		t.Fatalf("ReapStaleMembers: %v", err)
	}
	for _, r := range reaped {
		if r.MemberID == asker.Member.MemberID && r.Status == domain.StatusOffline {
			t.Fatalf("expected auto_wake=true member not to reap to offline, got %+v", r)
		}
	}
	autoStillIdle, err := s.GetMember(ctx, "general", asker.Member.MemberID)
	if err != nil || autoStillIdle.Status != domain.StatusIdle {
		t.Fatalf("expected auto_wake member to remain idle after reaper, got %+v err=%v", autoStillIdle, err)
	}
}

func TestPostControlOptionsAndTxHook(t *testing.T) {
	ctx := context.Background()
	s, dbPath := openTestStore(t)

	// 1. External JSON cannot populate PostMessageInput.Control (`json:"-"`).
	var parsed domain.PostMessageInput
	rawJSON := `{"room":"general","member_id":"mem_1","content":"hi","Control":{"BypassChatGuards":true,"SkipAutoTurnCount":true,"SuppressBroadcastWake":true,"SuppressWakeWhenPaused":true,"OverrideMentions":["mem_2"]},"control":{"BypassChatGuards":true}}`
	if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
		t.Fatalf("unmarshal PostMessageInput: %v", err)
	}
	if parsed.Control != nil {
		t.Fatalf("expected Control to remain nil when unmarshaled from JSON, got %+v", parsed.Control)
	}

	limit := 1
	if _, _, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{MaxAutoTurns: &limit}); err != nil {
		t.Fatalf("set max_auto_turns: %v", err)
	}
	a1, _ := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Alpha",
		ClientType:      "codex",
		ConversationRef: "conv-alpha",
		AutoWake:        true,
	})
	a2, _ := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Beta",
		ClientType:      "codex",
		ConversationRef: "conv-beta",
		AutoWake:        true,
	})
	human, _ := s.EnsureHumanMember(ctx, "general", "Owner")

	// Hit max_auto_turns cap cleanly.
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: a1.Member.MemberID,
		Content:  "Turn 1",
	}); err != nil {
		t.Fatalf("normal turn 1: %v", err)
	}

	// 2. BypassChatGuards + SkipAutoTurnCount allows posting at cap and under pause without changing auto_turns_used.
	resCap, roomCap, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: a1.Member.MemberID,
		Content:  "Verified stop receipt at cap",
		Control: &domain.PostControlOptions{
			BypassChatGuards:  true,
			SkipAutoTurnCount: true,
		},
	})
	if err != nil || !resCap.Posted || roomCap.AutoTurnsUsed != 1 {
		t.Fatalf("expected BypassChatGuards + SkipAutoTurnCount at cap to succeed with unchanged auto_turns_used=1, res=%+v room=%+v err=%v", resCap, roomCap, err)
	}

	paused := true
	if _, _, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{Paused: &paused}); err != nil {
		t.Fatalf("pause room: %v", err)
	}
	resPaused, roomPaused, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: a1.Member.MemberID,
		Content:  "Verified stop receipt while paused",
		Control: &domain.PostControlOptions{
			BypassChatGuards:  true,
			SkipAutoTurnCount: true,
		},
	})
	if err != nil || !resPaused.Posted || !roomPaused.Paused || roomPaused.AutoTurnsUsed != 1 {
		t.Fatalf("expected BypassChatGuards under pause to succeed with unchanged auto_turns_used=1, res=%+v room=%+v err=%v", resPaused, roomPaused, err)
	}

	// Muted and removed checks still reject even when BypassChatGuards is set.
	muted := true
	if _, _, err := s.UpdateMember(ctx, "general", a2.Member.MemberID, domain.UpdateMemberInput{Muted: &muted}); err != nil {
		t.Fatalf("mute a2: %v", err)
	}
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: a2.Member.MemberID,
		Content:  "Muted cannot bypass",
		Control:  &domain.PostControlOptions{BypassChatGuards: true},
	}); err == nil {
		t.Fatalf("expected muted error even with BypassChatGuards")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrMemberMuted {
		t.Fatalf("expected MEMBER_MUTED, got %v", err)
	}
	if _, err := s.RemoveMember(ctx, "general", a2.Member.MemberID); err != nil {
		t.Fatalf("remove a2: %v", err)
	}
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: a2.Member.MemberID,
		Content:  "Removed cannot bypass",
		Control:  &domain.PostControlOptions{BypassChatGuards: true},
	}); err == nil {
		t.Fatalf("expected removed error even with BypassChatGuards")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrMemberRemoved {
		t.Fatalf("expected MEMBER_REMOVED, got %v", err)
	}

	// Unpause and raise limit for broadcast suppression & tx hook tests.
	unpaused := false
	bigLimit := 10
	if _, _, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{Paused: &unpaused, MaxAutoTurns: &bigLimit}); err != nil {
		t.Fatalf("unpause & raise limit: %v", err)
	}
	b2, _ := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Gamma",
		ClientType:      "codex",
		ConversationRef: "conv-gamma",
		AutoWake:        true,
	})
	// Clear prior pending wakes by marking read up to latest seq.
	_, _ = s.MarkRead(ctx, "general", a1.Member.MemberID, resPaused.CurrentSeq)
	_, _ = s.MarkRead(ctx, "general", b2.Member.MemberID, resPaused.CurrentSeq)

	// 3. SuppressBroadcastWake + OverrideMentions=[] clears mentions cleanly, persists no_broadcast_wake=1,
	//    keeps domain.MessageWakesMember=false for undirected human post, and queues zero member_wakes.
	noWakeRes, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: human.MemberID,
		Content:  "Department created; @Alpha appears in prose but mentions overridden empty",
		Control: &domain.PostControlOptions{
			SuppressBroadcastWake: true,
			SkipAutoTurnCount:     true,
			OverrideMentions:      []string{},
		},
	})
	if err != nil || !noWakeRes.Posted || noWakeRes.Message == nil {
		t.Fatalf("post with SuppressBroadcastWake: res=%+v err=%v", noWakeRes, err)
	}
	if len(noWakeRes.Message.Mentions) != 0 || !noWakeRes.Message.NoBroadcastWake {
		t.Fatalf("expected empty Mentions and NoBroadcastWake=true, got %+v", noWakeRes.Message)
	}
	readBack, err := s.ReadMessages(ctx, domain.ReadMessagesInput{
		Room:     "general",
		AfterSeq: noWakeRes.Message.Seq - 1,
		Limit:    1,
	})
	if err != nil || len(readBack.Messages) != 1 || !readBack.Messages[0].NoBroadcastWake || len(readBack.Messages[0].Mentions) != 0 {
		t.Fatalf("expected persisted NoBroadcastWake=true and [] mentions on readback, got %+v err=%v", readBack, err)
	}
	if domain.MessageWakesMember(readBack.Messages[0], a1.Member) || domain.MessageWakesMember(readBack.Messages[0], b2.Member) {
		t.Fatalf("expected MessageWakesMember=false for SuppressBroadcastWake undirected human post")
	}
	pending, err := s.PendingWakes(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending wakes after SuppressBroadcastWake, got %+v err=%v", pending, err)
	}

	// With OverrideMentions=[a1], ONLY a1 gets woken while b2 stays quiet.
	targetRes, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: human.MemberID,
		Content:  "Directed control notice to Alpha only",
		Control: &domain.PostControlOptions{
			SuppressBroadcastWake: true,
			OverrideMentions:      []string{a1.Member.MemberID},
		},
	})
	if err != nil || !targetRes.Posted || len(targetRes.Message.Mentions) != 1 || targetRes.Message.Mentions[0] != a1.Member.MemberID {
		t.Fatalf("post with OverrideMentions=[a1] failed: res=%+v err=%v", targetRes, err)
	}
	if !domain.MessageWakesMember(*targetRes.Message, a1.Member) {
		t.Fatalf("expected MessageWakesMember=true for explicit OverrideMentions target")
	}
	if domain.MessageWakesMember(*targetRes.Message, b2.Member) {
		t.Fatalf("expected MessageWakesMember=false for non-mentioned member when SuppressBroadcastWake=true")
	}
	pending, err = s.PendingWakes(ctx)
	if err != nil || len(pending) != 1 || pending[0].MemberID != a1.Member.MemberID {
		t.Fatalf("expected only a1 pending wake, got %+v err=%v", pending, err)
	}

	// 4. PostMessageWithHook commits atomically on nil error and rolls back message + room seq on error.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })
	if _, err := rawDB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS control_audit (seq INTEGER PRIMARY KEY, actor TEXT NOT NULL)`); err != nil {
		t.Fatalf("create audit table: %v", err)
	}

	roomBeforeHook, err := s.GetRoom(ctx, "general")
	if err != nil {
		t.Fatalf("get room before hook: %v", err)
	}
	sentinelErr := domain.NewError(domain.ErrRoomMismatch, "simulated hook conflict", "")
	_, _, _, err = s.PostMessageWithHook(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: human.MemberID,
		Content:  "Must roll back",
	}, func(hCtx context.Context, tx *sql.Tx, info store.PostTxInfo) error {
		if _, txErr := tx.ExecContext(hCtx, `INSERT INTO control_audit(seq, actor) VALUES (?, ?)`, info.NextSeq, info.Actor.MemberID); txErr != nil {
			return txErr
		}
		return sentinelErr
	})
	if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrRoomMismatch {
		t.Fatalf("expected hook sentinel ErrRoomMismatch, got %v", err)
	}
	roomAfterRollback, err := s.GetRoom(ctx, "general")
	if err != nil || roomAfterRollback.LatestSeq != roomBeforeHook.LatestSeq {
		t.Fatalf("expected LatestSeq rollback to %d, got %+v err=%v", roomBeforeHook.LatestSeq, roomAfterRollback, err)
	}
	var auditCount int
	if err := rawDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM control_audit`).Scan(&auditCount); err != nil || auditCount != 0 {
		t.Fatalf("expected audit row rolled back, count=%d err=%v", auditCount, err)
	}

	okRes, _, _, err := s.PostMessageWithHook(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: human.MemberID,
		Content:  "Must commit with hook",
	}, func(hCtx context.Context, tx *sql.Tx, info store.PostTxInfo) error {
		_, txErr := tx.ExecContext(hCtx, `INSERT INTO control_audit(seq, actor) VALUES (?, ?)`, info.NextSeq, info.Actor.MemberID)
		return txErr
	})
	if err != nil || !okRes.Posted {
		t.Fatalf("expected hook commit to succeed, res=%+v err=%v", okRes, err)
	}
	var committedActor string
	if err := rawDB.QueryRowContext(ctx, `SELECT actor FROM control_audit WHERE seq = ?`, okRes.CurrentSeq).Scan(&committedActor); err != nil || committedActor != human.MemberID {
		t.Fatalf("expected atomic hook row for seq=%d actor=%s, got %q err=%v", okRes.CurrentSeq, human.MemberID, committedActor, err)
	}
}

func TestSeatInUseErrorTranslator(t *testing.T) {
	ctx := context.Background()
	s, dbPath := openTestStore(t)

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })

	if _, err := rawDB.ExecContext(ctx, `
		CREATE TABLE guarded_seats (member_id TEXT PRIMARY KEY);
		CREATE TRIGGER test_seat_guard
		BEFORE UPDATE OF removed, client_type, workspace, conversation_ref ON members
		WHEN (NEW.removed <> OLD.removed OR NEW.client_type <> OLD.client_type OR NEW.workspace <> OLD.workspace OR NEW.conversation_ref <> OLD.conversation_ref)
		     AND EXISTS (SELECT 1 FROM guarded_seats g WHERE g.member_id = OLD.member_id)
		BEGIN
			SELECT RAISE(ABORT, 'test seat in use');
		END;
	`); err != nil {
		t.Fatalf("install test trigger: %v", err)
	}

	s.RegisterErrorTranslator(func(err error) error {
		if strings.Contains(err.Error(), "test seat in use") {
			return domain.NewError(domain.ErrSeatInUse, "Release the active seat before modifying session bindings.", "")
		}
		return nil
	})

	joined, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Seated-Worker",
		ClientType:      "codex",
		ConversationRef: "seat-conv-1",
		Workspace:       `C:\repo\one`,
	})
	if err != nil {
		t.Fatalf("join room: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `INSERT INTO guarded_seats(member_id) VALUES (?)`, joined.Member.MemberID); err != nil {
		t.Fatalf("guard seat: %v", err)
	}

	// Non-guarded column update still succeeds.
	newRole := "lead"
	if _, _, err := s.UpdateMember(ctx, "general", joined.Member.MemberID, domain.UpdateMemberInput{Role: &newRole}); err != nil {
		t.Fatalf("role update should succeed with seat guard: %v", err)
	}

	// UpdateMember changing client_type triggers test_seat_guard -> ErrSeatInUse.
	newClient := "claude-code"
	if _, _, err := s.UpdateMember(ctx, "general", joined.Member.MemberID, domain.UpdateMemberInput{ClientType: &newClient}); err == nil {
		t.Fatalf("expected SEAT_IN_USE from UpdateMember")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrSeatInUse {
		t.Fatalf("expected ErrSeatInUse from UpdateMember, got %v", err)
	}

	// RemoveMember triggers test_seat_guard -> ErrSeatInUse.
	if _, err := s.RemoveMember(ctx, "general", joined.Member.MemberID); err == nil {
		t.Fatalf("expected SEAT_IN_USE from RemoveMember")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrSeatInUse {
		t.Fatalf("expected ErrSeatInUse from RemoveMember, got %v", err)
	}

	// JoinRoom rebind modifying workspace triggers test_seat_guard -> ErrSeatInUse.
	if _, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		MemberID:        joined.Member.MemberID,
		AgentName:       "Seated-Worker",
		ClientType:      "codex",
		ConversationRef: "seat-conv-1",
		Workspace:       `C:\repo\two`,
	}); err == nil {
		t.Fatalf("expected SEAT_IN_USE from JoinRoom rebind")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrSeatInUse {
		t.Fatalf("expected ErrSeatInUse from JoinRoom rebind, got %v", err)
	}
}

func TestOpenWithSchemaExtensionAndErrorTranslator(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ext-open.db")

	const extDDL = `
	CREATE TABLE IF NOT EXISTS ext_locks (
		member_id TEXT PRIMARY KEY
	);
	CREATE TRIGGER IF NOT EXISTS ext_lock_guard
	BEFORE UPDATE OF workspace ON members
	WHEN NEW.workspace <> OLD.workspace AND EXISTS (SELECT 1 FROM ext_locks l WHERE l.member_id = OLD.member_id)
	BEGIN
		SELECT RAISE(ABORT, 'ext lock active');
	END;
	`

	s, err := store.Open(
		ctx,
		dbPath,
		store.WithSchemaExtension(extDDL),
		store.WithErrorTranslator(func(err error) error {
			if strings.Contains(err.Error(), "ext lock active") {
				return domain.NewError(domain.ErrSeatInUse, "Extension lock active.", "")
			}
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("open store with options: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	joined, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:            "general",
		AgentName:       "Ext-Locked",
		Workspace:       `C:\repo\init`,
		ConversationRef: "ext-lock-1",
	})
	if err != nil {
		t.Fatalf("join room: %v", err)
	}

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })
	if _, err := rawDB.ExecContext(ctx, `INSERT INTO ext_locks(member_id) VALUES (?)`, joined.Member.MemberID); err != nil {
		t.Fatalf("insert ext_locks: %v", err)
	}

	nextWS := `C:\repo\changed`
	if _, _, err := s.UpdateMember(ctx, "general", joined.Member.MemberID, domain.UpdateMemberInput{Workspace: &nextWS}); err == nil {
		t.Fatalf("expected SEAT_IN_USE from extension schema trigger")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrSeatInUse {
		t.Fatalf("expected ErrSeatInUse, got %v", err)
	}
}

func TestDisconnectMCPSessionActiveWaiterAndStatusReason(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	waiting, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:         "general",
		AgentName:    "Active-Waiter",
		ClientType:   "codex",
		MCPSessionID: "sess_shared",
	})
	if err != nil {
		t.Fatalf("join waiting: %v", err)
	}
	nonWaiting, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:         "general",
		AgentName:    "Idle-Client",
		ClientType:   "codex",
		MCPSessionID: "sess_shared",
	})
	if err != nil {
		t.Fatalf("join non-waiting: %v", err)
	}

	// Simulate an active waiter protecting `waiting` when the MCP session closes.
	affected, err := s.DisconnectMCPSession(ctx, "sess_shared", map[string]bool{
		waiting.Member.MemberID: true,
	})
	if err != nil {
		t.Fatalf("DisconnectMCPSession: %v", err)
	}
	if len(affected) != 1 || affected[0].MemberID != nonWaiting.Member.MemberID {
		t.Fatalf("expected only non-waiting member affected, got %+v", affected)
	}

	gotWaiter, err := s.GetMember(ctx, "general", waiting.Member.MemberID)
	if err != nil || gotWaiter.Status != domain.StatusOnline || gotWaiter.StatusReason != "" || gotWaiter.MCPSessionID != "" {
		t.Fatalf("expected active waiter to stay online with cleared session and empty status_reason, got %+v err=%v", gotWaiter, err)
	}
	gotDisconnected, err := s.GetMember(ctx, "general", nonWaiting.Member.MemberID)
	if err != nil || gotDisconnected.Status != domain.StatusOffline || gotDisconnected.StatusReason != domain.StatusReasonMCPDisconnected {
		t.Fatalf("expected non-waiting member offline with mcp_disconnected, got %+v err=%v", gotDisconnected, err)
	}

	// Explicit offline sets explicit_offline, and coming back online clears status_reason.
	off, _, err := s.SetMemberStatus(ctx, "general", waiting.Member.MemberID, domain.StatusOffline)
	if err != nil || off.Status != domain.StatusOffline || off.StatusReason != domain.StatusReasonExplicitOffline {
		t.Fatalf("expected explicit_offline reason, got %+v err=%v", off, err)
	}
	back, _, err := s.SetMemberStatus(ctx, "general", waiting.Member.MemberID, domain.StatusOnline)
	if err != nil || back.Status != domain.StatusOnline || back.StatusReason != "" {
		t.Fatalf("expected status_reason cleared when online, got %+v err=%v", back, err)
	}
}

func TestDefaultMaxAutoTurnsAndPreservation(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "agentroom.db")

	s1, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store 1: %v", err)
	}
	gen, err := s1.GetRoom(ctx, "general")
	if err != nil {
		_ = s1.Close()
		t.Fatalf("get general: %v", err)
	}
	if gen.MaxAutoTurns != 50 || domain.DefaultMaxAutoTurns != 50 {
		_ = s1.Close()
		t.Fatalf("expected default general max_auto_turns=50, got %d (const=%d)", gen.MaxAutoTurns, domain.DefaultMaxAutoTurns)
	}

	defRoom, err := s1.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:  "default-turns",
		Title: "Default Turns",
	})
	if err != nil {
		_ = s1.Close()
		t.Fatalf("create default-turns room: %v", err)
	}
	if defRoom.MaxAutoTurns != 50 {
		_ = s1.Close()
		t.Fatalf("expected new room default max_auto_turns=50, got %d", defRoom.MaxAutoTurns)
	}

	customLimit := 12
	customRoom, err := s1.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:         "custom-turns",
		Title:        "Custom Turns",
		MaxAutoTurns: &customLimit,
	})
	if err != nil || customRoom.MaxAutoTurns != 12 {
		_ = s1.Close()
		t.Fatalf("expected custom max_auto_turns=12, got %+v err=%v", customRoom, err)
	}

	unlimited := 0
	unlimRoom, err := s1.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:         "unlimited-turns",
		Title:        "Unlimited Turns",
		MaxAutoTurns: &unlimited,
	})
	if err != nil || unlimRoom.MaxAutoTurns != 0 {
		_ = s1.Close()
		t.Fatalf("expected unlimited max_auto_turns=0, got %+v err=%v", unlimRoom, err)
	}

	genOverride := 1000
	if _, _, err := s1.UpdateRoom(ctx, "general", domain.UpdateRoomInput{MaxAutoTurns: &genOverride}); err != nil {
		_ = s1.Close()
		t.Fatalf("update general max_auto_turns: %v", err)
	}
	if err := s1.Close(); err != nil {
		t.Fatalf("close store 1: %v", err)
	}

	s2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store 2: %v", err)
	}
	defer func() {
		_ = s2.Close()
	}()

	for slug, want := range map[string]int{
		"general":         1000,
		"default-turns":   50,
		"custom-turns":    12,
		"unlimited-turns": 0,
	} {
		got, err := s2.GetRoom(ctx, slug)
		if err != nil {
			t.Fatalf("reopened GetRoom(%q): %v", slug, err)
		}
		if got.MaxAutoTurns != want {
			t.Fatalf("expected preserved max_auto_turns=%d for %q after reopen, got %d", want, slug, got.MaxAutoTurns)
		}
	}
}

func TestEditAndRecallMessageLifecycleAndGuards(t *testing.T) {
	ctx := context.Background()
	s, dbPath := openTestStore(t)

	requireErrCode := func(op string, err error, want domain.ErrorCode) {
		t.Helper()
		de, ok := domain.AsError(err)
		if !ok || de.Code != want {
			t.Fatalf("%s: expected error code %s, got %v", op, want, err)
		}
	}

	alpha, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:        "general",
		AgentName:   "Alpha",
		Role:        "dev",
		ClientType:  "codex",
		AutoWake:    true,
	})
	if err != nil {
		t.Fatalf("join alpha: %v", err)
	}
	beta, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:       "general",
		AgentName:  "Beta",
		Role:       "qa",
		ClientType: "claude-code",
	})
	if err != nil {
		t.Fatalf("join beta: %v", err)
	}
	human, err := s.EnsureHumanMember(ctx, "general", "Haku")
	if err != nil {
		t.Fatalf("ensure human: %v", err)
	}

	att, err := s.SaveAttachment(ctx, "general", "evidence.png", "image/png", strings.NewReader("PNGEVIDENCE"))
	if err != nil {
		t.Fatalf("save attachment: %v", err)
	}
	postRes, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:          "general",
		MemberID:      alpha.Member.MemberID,
		Kind:          domain.KindProposal,
		Content:       "Old draft targeting @Beta and `@Alpha`",
		AttachmentIDs: []string{att.ID},
	})
	if err != nil {
		t.Fatalf("post alpha msg: %v", err)
	}
	seq := postRes.Message.Seq
	if _, err := s.SetMessageDecision(ctx, "general", seq, true, nil, nil); err != nil {
		t.Fatalf("mark decision: %v", err)
	}

	// 1. Author edit preserves seq, sets edited_at, recalculates mentions (ignoring code spans), updates search & export.
	editedMsg, err := s.EditMessage(ctx, domain.EditMessageInput{
		Room:     "general",
		Seq:      seq,
		MemberID: alpha.Member.MemberID,
		Content:  "Updated draft pinging @Alpha while `@Beta` is inside code",
	})
	if err != nil {
		t.Fatalf("author EditMessage: %v", err)
	}
	if editedMsg.Seq != seq || editedMsg.EditedAt == nil {
		t.Fatalf("expected preserved seq=%d and EditedAt set, got %+v", seq, editedMsg)
	}
	if len(editedMsg.Mentions) != 1 || editedMsg.Mentions[0] != alpha.Member.MemberID {
		t.Fatalf("expected recalculated mentions=[%s], got %v", alpha.Member.MemberID, editedMsg.Mentions)
	}
	searchOld, err := s.SearchMessages(ctx, domain.SearchMessagesInput{Room: "general", Query: "Old draft"})
	if err != nil || len(searchOld.Messages) != 0 {
		t.Fatalf("expected old content absent from search, got %+v err=%v", searchOld, err)
	}
	searchNew, err := s.SearchMessages(ctx, domain.SearchMessagesInput{Room: "general", Query: "Updated draft"})
	if err != nil || len(searchNew.Messages) != 1 || searchNew.Messages[0].Seq != seq {
		t.Fatalf("expected edited content in search, got %+v err=%v", searchNew, err)
	}
	mdEdited, err := s.ExportRoomMarkdown(ctx, "general")
	if err != nil || !strings.Contains(mdEdited, "EDITED") {
		t.Fatalf("expected EDITED badge in markdown export, err=%v", err)
	}

	// 2. Non-author edit rejected with ErrPermissionDenied.
	_, err = s.EditMessage(ctx, domain.EditMessageInput{
		Room:     "general",
		Seq:      seq,
		MemberID: beta.Member.MemberID,
		Content:  "Hijacked edit",
	})
	requireErrCode("non-author edit", err, domain.ErrPermissionDenied)

	// 3. Muted AI edit rejected with ErrMemberMuted.
	mutedTrue := true
	mutedFalse := false
	if _, _, err := s.UpdateMember(ctx, "general", alpha.Member.MemberID, domain.UpdateMemberInput{
		Muted: &mutedTrue,
	}); err != nil {
		t.Fatalf("mute alpha: %v", err)
	}
	_, err = s.EditMessage(ctx, domain.EditMessageInput{
		Room:     "general",
		Seq:      seq,
		MemberID: alpha.Member.MemberID,
		Content:  "Muted edit attempt",
	})
	requireErrCode("muted AI edit", err, domain.ErrMemberMuted)
	if _, _, err := s.UpdateMember(ctx, "general", alpha.Member.MemberID, domain.UpdateMemberInput{
		Muted: &mutedFalse,
	}); err != nil {
		t.Fatalf("unmute alpha: %v", err)
	}

	// Non-author AI recall rejected with ErrPermissionDenied.
	_, err = s.RecallMessage(ctx, domain.RecallMessageInput{
		Room:     "general",
		Seq:      seq,
		MemberID: beta.Member.MemberID,
	})
	requireErrCode("non-author AI recall", err, domain.ErrPermissionDenied)

	// 4. Author soft recall clears sensitive payload & metadata, preserves seq, hides from search/waiter/export decisions, reclaims attachments.
	recalledMsg, err := s.RecallMessage(ctx, domain.RecallMessageInput{
		Room:     "general",
		Seq:      seq,
		MemberID: alpha.Member.MemberID,
	})
	if err != nil {
		t.Fatalf("author RecallMessage: %v", err)
	}
	if recalledMsg.Seq != seq || recalledMsg.Content != "" || len(recalledMsg.Mentions) != 0 ||
		len(recalledMsg.Attachments) != 0 || recalledMsg.IsDecision || recalledMsg.CommitSHA != "" ||
		recalledMsg.ReviewStatus != "" || recalledMsg.RecalledAt == nil || recalledMsg.RecalledBy != alpha.Member.MemberID {
		t.Fatalf("unexpected recalled message state: %+v", recalledMsg)
	}
	readRes, err := s.ReadMessages(ctx, domain.ReadMessagesInput{
		Room:     "general",
		MemberID: beta.Member.MemberID,
		AfterSeq: 0,
		Limit:    50,
	})
	if err != nil || len(readRes.Messages) != 1 || readRes.Messages[0].Seq != seq || readRes.Messages[0].RecalledAt == nil {
		t.Fatalf("expected tombstone preserved in ReadMessages, got %+v err=%v", readRes, err)
	}
	searchAfterRecall, err := s.SearchMessages(ctx, domain.SearchMessagesInput{Room: "general", Query: "Updated draft"})
	if err != nil || len(searchAfterRecall.Messages) != 0 {
		t.Fatalf("expected recalled message excluded from SearchMessages, got %+v err=%v", searchAfterRecall, err)
	}
	waiterMsgs, _, err := s.ReadMessagesForWaiter(ctx, beta.Member, 0, false)
	if err != nil || len(waiterMsgs) != 0 {
		t.Fatalf("expected recalled message excluded from ReadMessagesForWaiter, got %+v err=%v", waiterMsgs, err)
	}
	mdRecalled, err := s.ExportRoomMarkdown(ctx, "general")
	if err != nil || !strings.Contains(mdRecalled, "_(Message recalled)_") ||
		!strings.Contains(mdRecalled, "RECALLED") || strings.Contains(mdRecalled, "PROPOSAL") ||
		strings.Contains(mdRecalled, "DECISION") || !strings.Contains(mdRecalled, "_No messages marked as Decision yet._") {
		t.Fatalf("unexpected recalled markdown export:\n%s\nerr=%v", mdRecalled, err)
	}
	zeroGrace := 0
	gcRes, err := s.GCAttachments(ctx, domain.GCAttachmentsInput{
		UnreferencedOnly: true,
		GraceMinutes:     &zeroGrace,
	})
	if err != nil || gcRes.DBRowsDeleted != 1 || gcRes.FilesDeleted != 1 {
		t.Fatalf("expected recalled attachment reclaimed by GCAttachments, got %+v err=%v", gcRes, err)
	}
	_, err = s.EditMessage(ctx, domain.EditMessageInput{
		Room:     "general",
		Seq:      seq,
		MemberID: alpha.Member.MemberID,
		Content:  "Edit after recall",
	})
	requireErrCode("edit after recall", err, domain.ErrMessageImmutable)
	_, err = s.SetMessageDecision(ctx, "general", seq, true, nil, nil)
	requireErrCode("decision on recalled", err, domain.ErrMessageImmutable)

	// 5. Moderator (IsHuman) recall of AI message records recalled_by and exports moderator notice; recalled human post avoids hasHumanInterjection.
	aiRes2, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: alpha.Member.MemberID,
		Content:  "AI message moderated later",
	})
	if err != nil {
		t.Fatalf("post alpha msg 2: %v", err)
	}
	modRecalled, err := s.RecallMessage(ctx, domain.RecallMessageInput{
		Room:     "general",
		Seq:      aiRes2.Message.Seq,
		MemberID: human.MemberID,
	})
	if err != nil {
		t.Fatalf("moderator recall: %v", err)
	}
	if modRecalled.RecalledBy != human.MemberID {
		t.Fatalf("expected RecalledBy=%q, got %+v", human.MemberID, modRecalled)
	}
	mdMod, err := s.ExportRoomMarkdown(ctx, "general")
	if err != nil || !strings.Contains(mdMod, "_(Message recalled by moderator)_") {
		t.Fatalf("expected moderator recall notice in export, got err=%v\n%s", err, mdMod)
	}

	humanPost, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: human.MemberID,
		Content:  "Human message soon recalled",
	})
	if err != nil {
		t.Fatalf("post human msg: %v", err)
	}
	if _, err := s.RecallMessage(ctx, domain.RecallMessageInput{
		Room:     "general",
		Seq:      humanPost.Message.Seq,
		MemberID: human.MemberID,
	}); err != nil {
		t.Fatalf("recall human msg: %v", err)
	}
	staleCheck, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:            "general",
		MemberID:        alpha.Member.MemberID,
		Content:         "Check interjection flag",
		ExpectedLastSeq: &seq,
	})
	if err != nil || staleCheck.HasHumanInterjection {
		t.Fatalf("expected HasHumanInterjection=false when missed human msg was recalled, got %+v err=%v", staleCheck, err)
	}

	// 6. Immutability guards on question, timeline_hidden, no_broadcast_wake, and pass messages.
	q, qMsg, _, _, err := s.CreateQuestion(ctx, domain.AskUserInput{
		Room:     "general",
		MemberID: alpha.Member.MemberID,
		Questions: []domain.QuestionItemInput{
			{Prompt: "Immutable question?", Options: []domain.QuestionOption{{ID: "yes", Label: "Yes"}}},
		},
	})
	if err != nil {
		t.Fatalf("CreateQuestion: %v", err)
	}
	_, _, replyMsg, _, _, err := s.AnswerQuestion(ctx, domain.AnswerQuestionInput{
		QuestionID: q.ID,
		Answers:    []domain.QuestionItemAnswer{{QuestionID: q.Items[0].ID, SelectedOptionIDs: []string{"yes"}}},
	})
	if err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	noWakeMsg, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: human.MemberID,
		Content:  "Broadcast suppressed post",
		Control:  &domain.PostControlOptions{SuppressBroadcastWake: true},
	})
	if err != nil {
		t.Fatalf("PostMessage suppress wake: %v", err)
	}
	passMsg, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: beta.Member.MemberID,
		Kind:     domain.KindPass,
		Content:  "no update",
	})
	if err != nil {
		t.Fatalf("post pass: %v", err)
	}

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	hiddenRes, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "general",
		MemberID: alpha.Member.MemberID,
		Content:  "Standalone timeline_hidden row",
	})
	if err != nil {
		_ = rawDB.Close()
		t.Fatalf("post hidden target: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `UPDATE messages SET timeline_hidden = 1 WHERE room_slug = 'general' AND seq = ?`, hiddenRes.Message.Seq); err != nil {
		_ = rawDB.Close()
		t.Fatalf("mark timeline_hidden: %v", err)
	}
	_ = rawDB.Close()

	immutableCases := []struct {
		name  string
		seq   int64
		actor string
	}{
		{"question", qMsg.Seq, alpha.Member.MemberID},
		{"question_reply_hidden", replyMsg.Seq, human.MemberID},
		{"standalone_timeline_hidden", hiddenRes.Message.Seq, alpha.Member.MemberID},
		{"no_broadcast_wake", noWakeMsg.Message.Seq, human.MemberID},
		{"pass", passMsg.Message.Seq, beta.Member.MemberID},
	}
	for _, tc := range immutableCases {
		_, err := s.EditMessage(ctx, domain.EditMessageInput{
			Room: "general", Seq: tc.seq, MemberID: tc.actor, Content: "should fail",
		})
		requireErrCode(tc.name+" edit", err, domain.ErrMessageImmutable)
		_, err = s.RecallMessage(ctx, domain.RecallMessageInput{
			Room: "general", Seq: tc.seq, MemberID: tc.actor,
		})
		requireErrCode(tc.name+" recall", err, domain.ErrMessageImmutable)
	}

	// 7. Legacy DB schema migration adds edited_at, recalled_at, recalled_by cleanly.
	legacyPath := filepath.Join(t.TempDir(), "legacy.db")
	legacyDB, err := sql.Open("sqlite", legacyPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	_, err = legacyDB.ExecContext(ctx, `
		CREATE TABLE rooms (
			slug TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			topic TEXT NOT NULL DEFAULT '',
			paused INTEGER NOT NULL DEFAULT 0,
			max_auto_turns INTEGER NOT NULL DEFAULT 50,
			auto_turns_used INTEGER NOT NULL DEFAULT 0,
			latest_seq INTEGER NOT NULL DEFAULT 0,
			human_last_read_seq INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);
		CREATE TABLE members (
			member_id TEXT PRIMARY KEY,
			room_slug TEXT NOT NULL,
			agent_id TEXT NOT NULL,
			display_name TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT '',
			is_human INTEGER NOT NULL DEFAULT 0,
			client_type TEXT NOT NULL DEFAULT 'unknown',
			conversation_ref TEXT NOT NULL DEFAULT '',
			workspace TEXT NOT NULL DEFAULT '',
			mcp_session_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'online',
			muted INTEGER NOT NULL DEFAULT 0,
			removed INTEGER NOT NULL DEFAULT 0,
			last_read_seq INTEGER NOT NULL DEFAULT 0,
			joined_at TEXT NOT NULL,
			last_seen_at TEXT NOT NULL
		);
		CREATE TABLE messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			room_slug TEXT NOT NULL,
			seq INTEGER NOT NULL,
			member_id TEXT NOT NULL,
			author_name TEXT NOT NULL,
			author_is_human INTEGER NOT NULL DEFAULT 0,
			kind TEXT NOT NULL DEFAULT 'chat',
			content TEXT NOT NULL,
			reply_to_seq INTEGER,
			mentions_json TEXT NOT NULL DEFAULT '[]',
			is_decision INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			UNIQUE (room_slug, seq)
		);
	`)
	if err != nil {
		_ = legacyDB.Close()
		t.Fatalf("seed legacy tables: %v", err)
	}
	_ = legacyDB.Close()

	migrated, err := store.Open(ctx, legacyPath)
	if err != nil {
		t.Fatalf("open migrated store: %v", err)
	}
	defer func() { _ = migrated.Close() }()

	checkDB, err := sql.Open("sqlite", legacyPath)
	if err != nil {
		t.Fatalf("reopen legacy sqlite for pragma: %v", err)
	}
	defer func() { _ = checkDB.Close() }()
	cols := map[string]bool{}
	colRows, err := checkDB.QueryContext(ctx, `PRAGMA table_info(messages)`)
	if err != nil {
		t.Fatalf("pragma table_info(messages): %v", err)
	}
	for colRows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := colRows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("scan pragma: %v", err)
		}
		cols[name] = true
	}
	_ = colRows.Close()
	for _, wantCol := range []string{"edited_at", "recalled_at", "recalled_by"} {
		if !cols[wantCol] {
			t.Fatalf("expected legacy migration to add column %q to messages, cols=%v", wantCol, cols)
		}
	}
}

func TestOpenEndedQuestionStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	asker, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:       "general",
		AgentName:  "AskerBot",
		Role:       "dev",
		ClientType: "codex",
	})
	if err != nil {
		t.Fatalf("join asker: %v", err)
	}

	q, msg, _, _, err := s.CreateQuestion(ctx, domain.AskUserInput{
		Room:     "general",
		MemberID: asker.Member.MemberID,
		Kind:     domain.QuestionKindOpen,
		Title:    "Open Design Check",
		Questions: []domain.QuestionItemInput{
			{Prompt: "Who should toggle roadmap items?"},
			{Prompt: "Any rollout constraints?"},
		},
	})
	if err != nil {
		t.Fatalf("CreateQuestion open: %v", err)
	}
	if q.Kind != domain.QuestionKindOpen || msg.Question == nil || msg.Question.Kind != domain.QuestionKindOpen ||
		len(q.Items) != 2 || q.Items[0].Kind != domain.QuestionKindOpen || !q.Items[0].AllowCustom {
		t.Fatalf("unexpected created open question: q=%+v msgQ=%+v", q, msg.Question)
	}

	fetched, err := s.GetQuestion(ctx, q.ID)
	if err != nil || fetched.Kind != domain.QuestionKindOpen || fetched.Items[0].Kind != domain.QuestionKindOpen {
		t.Fatalf("GetQuestion open mismatch: %+v err=%v", fetched, err)
	}

	ansQ, _, replyMsg, _, _, err := s.AnswerQuestion(ctx, domain.AnswerQuestionInput{
		QuestionID: q.ID,
		Answers: []domain.QuestionItemAnswer{
			{QuestionID: q.Items[0].ID, CustomText: "Owner and Leads"},
			{QuestionID: q.Items[1].ID, CustomText: "Keep zero downtime"},
		},
		Note: "Reviewed",
	})
	if err != nil {
		t.Fatalf("AnswerQuestion open: %v", err)
	}
	if ansQ.Status != domain.QuestionAnswered ||
		!strings.Contains(replyMsg.Content, "1. Who should toggle roadmap items? -> Owner and Leads") ||
		strings.Contains(replyMsg.Content, "自定义：") {
		t.Fatalf("unexpected open answer result: q=%+v reply=%q", ansQ, replyMsg.Content)
	}
}

func TestRoadmapChannelLifecycleAtomicityAndGuards(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	requireErrCode := func(label string, err error, want domain.ErrorCode) {
		t.Helper()
		de, ok := domain.AsError(err)
		if !ok || de.Code != want {
			t.Fatalf("%s: expected error code %q, got err=%v", label, want, err)
		}
	}

	general, err := s.GetRoom(ctx, "general")
	if err != nil {
		t.Fatalf("get general room: %v", err)
	}
	if general.ChannelType != domain.ChannelTypeDiscussion {
		t.Fatalf("expected #general default channel_type=%q, got %q", domain.ChannelTypeDiscussion, general.ChannelType)
	}

	roadmapType := domain.ChannelTypeRoadmap
	_, _, err = s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{ChannelType: &roadmapType})
	requireErrCode("convert general to roadmap", err, domain.ErrInvalidArgument)

	created, err := s.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:        "ops-roadmap",
		Title:       "Ops Roadmap",
		Topic:       "Delivery milestones",
		ChannelType: domain.ChannelTypeRoadmap,
	})
	if err != nil {
		t.Fatalf("create roadmap room: %v", err)
	}
	if created.ChannelType != domain.ChannelTypeRoadmap {
		t.Fatalf("expected channel_type=roadmap, got %q", created.ChannelType)
	}

	bot, err := s.JoinRoom(ctx, domain.JoinRoomInput{
		Room:       "ops-roadmap",
		AgentName:  "Planner",
		Role:       "dev",
		ClientType: "codex",
	})
	if err != nil {
		t.Fatalf("join roadmap room: %v", err)
	}

	// PostMessage and CreateQuestion are both rejected on roadmap rooms.
	_, _, _, err = s.PostMessage(ctx, domain.PostMessageInput{
		Room:     "ops-roadmap",
		MemberID: bot.Member.MemberID,
		Content:  "Should be rejected",
	})
	requireErrCode("post message on roadmap", err, domain.ErrInvalidArgument)
	if !strings.Contains(err.Error(), "takes no messages") {
		t.Fatalf("unexpected post rejection message: %v", err)
	}

	_, _, _, _, err = s.CreateQuestion(ctx, domain.AskUserInput{
		Room:      "ops-roadmap",
		MemberID:  bot.Member.MemberID,
		Kind:      domain.QuestionKindOpen,
		Title:     "Disallowed",
		Questions: []domain.QuestionItemInput{{Prompt: "Any notes?"}},
	})
	requireErrCode("create question on roadmap", err, domain.ErrInvalidArgument)
	if !strings.Contains(err.Error(), "takes no messages") {
		t.Fatalf("unexpected question rejection message: %v", err)
	}

	// Non-roadmap rooms reject Roadmap / UpdateRoadmap.
	_, err = s.Roadmap(ctx, "general")
	requireErrCode("read roadmap on general", err, domain.ErrInvalidArgument)
	strPtr := func(v string) *string { return &v }
	_, err = s.UpdateRoadmap(ctx, "general", "Haku", "Haku", []domain.RoadmapChange{
		{Op: "add", Title: strPtr("Invalid")},
	})
	requireErrCode("update roadmap on general", err, domain.ErrInvalidArgument)

	// Atomic batch add.
	items, err := s.UpdateRoadmap(ctx, "ops-roadmap", "Haku", "Haku", []domain.RoadmapChange{
		{
			Op:      "add",
			Phase:   strPtr("Phase 1"),
			Title:   strPtr("Design schema"),
			Details: strPtr("SQLite + domain"),
			Status:  strPtr(domain.RoadmapInProgress),
		},
		{
			Op:    "add",
			Phase: strPtr("Phase 2"),
			Title: strPtr("Ship Web UI"),
		},
		{
			Op:    "add",
			Phase: strPtr("Phase 2"),
			Title: strPtr("Temp item"),
		},
	})
	if err != nil {
		t.Fatalf("batch add roadmap items: %v", err)
	}
	if len(items) != 3 || items[0].Position != 1 || items[0].UpdatedBy != "Haku" || items[1].Status != domain.RoadmapPending {
		t.Fatalf("unexpected initial roadmap items: %+v", items)
	}

	// Mixed batch rollback: valid add followed by nonexistent update rolls back all changes.
	_, err = s.UpdateRoadmap(ctx, "ops-roadmap", "Planner", "Planner", []domain.RoadmapChange{
		{Op: "add", Title: strPtr("Should roll back")},
		{Op: "update", ID: "rm_missing", Status: strPtr(domain.RoadmapDone)},
	})
	requireErrCode("mixed rollback batch", err, domain.ErrInvalidArgument)
	if !strings.Contains(err.Error(), "Change 2:") {
		t.Fatalf("expected Change 2 error prefix, got %v", err)
	}
	afterRollback, err := s.Roadmap(ctx, "ops-roadmap")
	if err != nil || len(afterRollback) != 3 {
		t.Fatalf("expected rollback to keep 3 items, got len=%d err=%v", len(afterRollback), err)
	}

	// Update status/details and remove temporary item.
	updated, err := s.UpdateRoadmap(ctx, "ops-roadmap", "Planner", "Planner", []domain.RoadmapChange{
		{Op: "update", ID: items[0].ID, Status: strPtr(domain.RoadmapDone)},
		{Op: "update", ID: items[1].ID, Details: strPtr("Checklist view")},
		{Op: "remove", ID: items[2].ID},
	})
	if err != nil {
		t.Fatalf("update and remove roadmap items: %v", err)
	}
	if len(updated) != 2 || updated[0].Status != domain.RoadmapDone || updated[0].UpdatedBy != "Planner" || updated[1].Details != "Checklist view" {
		t.Fatalf("unexpected updated roadmap: %+v", updated)
	}

	// Export markdown formats phased active checklist and sorted archived section.
	md, err := s.ExportRoomMarkdown(ctx, "ops-roadmap")
	if err != nil {
		t.Fatalf("export roadmap markdown: %v", err)
	}
	todayUTC := time.Now().UTC().Format("2006-01-02")
	for _, want := range []string{
		"## Roadmap",
		"### Phase 2",
		"- [ ] Ship Web UI",
		"## Archived",
		"- [x] Design schema (Phase 1) — completed " + todayUTC + " _(updated by Planner)_",
		"  SQLite + domain",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("expected exported markdown to contain %q, got:\n%s", want, md)
		}
	}

	// Archiving makes roadmap read-only while preserving reads.
	archived := true
	if _, _, err := s.UpdateRoom(ctx, "ops-roadmap", domain.UpdateRoomInput{Archived: &archived}); err != nil {
		t.Fatalf("archive roadmap room: %v", err)
	}
	if _, err := s.Roadmap(ctx, "ops-roadmap"); err != nil {
		t.Fatalf("read archived roadmap: %v", err)
	}
	_, err = s.UpdateRoadmap(ctx, "ops-roadmap", "Haku", "Haku", []domain.RoadmapChange{
		{Op: "add", Title: strPtr("Blocked when archived")},
	})
	requireErrCode("update archived roadmap", err, domain.ErrInvalidArgument)

	// Cap check: 500 items max.
	if _, err := s.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:        "cap-roadmap",
		Title:       "Cap Roadmap",
		ChannelType: domain.ChannelTypeRoadmap,
	}); err != nil {
		t.Fatalf("create cap-roadmap: %v", err)
	}
	batch100 := make([]domain.RoadmapChange, domain.MaxRoadmapBatchChanges)
	for i := range batch100 {
		batch100[i] = domain.RoadmapChange{Op: "add", Title: strPtr(fmt.Sprintf("Item %d", i+1))}
	}
	for round := 0; round < domain.MaxRoadmapItems/domain.MaxRoadmapBatchChanges; round++ {
		if _, err := s.UpdateRoadmap(ctx, "cap-roadmap", "Haku", "Haku", batch100); err != nil {
			t.Fatalf("batch %d failed: %v", round+1, err)
		}
	}
	_, err = s.UpdateRoadmap(ctx, "cap-roadmap", "Haku", "Haku", []domain.RoadmapChange{
		{Op: "add", Title: strPtr("Item 501")},
	})
	requireErrCode("exceed max 500 items", err, domain.ErrInvalidArgument)
	cappedList, err := s.Roadmap(ctx, "cap-roadmap")
	if err != nil || len(cappedList) != domain.MaxRoadmapItems {
		t.Fatalf("expected %d items after cap rejection, got %d err=%v", domain.MaxRoadmapItems, len(cappedList), err)
	}

	// Legacy DB migration adds rooms.channel_type and roadmap_items cleanly.
	legacyPath := filepath.Join(t.TempDir(), "legacy-roadmap.db")
	legacyDB, err := sql.Open("sqlite", legacyPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	oldTS := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = legacyDB.ExecContext(ctx, `
		CREATE TABLE rooms (
			slug TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			topic TEXT NOT NULL DEFAULT '',
			paused INTEGER NOT NULL DEFAULT 0,
			max_auto_turns INTEGER NOT NULL DEFAULT 50,
			auto_turns_used INTEGER NOT NULL DEFAULT 0,
			latest_seq INTEGER NOT NULL DEFAULT 0,
			human_last_read_seq INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);
		INSERT INTO rooms (slug, title, topic, created_at, updated_at) VALUES ('general', 'General', 'Legacy', ?, ?);
	`, oldTS, oldTS)
	_ = legacyDB.Close()
	if err != nil {
		t.Fatalf("seed legacy schema: %v", err)
	}

	migrated, err := store.Open(ctx, legacyPath)
	if err != nil {
		t.Fatalf("open migrated store: %v", err)
	}
	defer func() { _ = migrated.Close() }()

	migGen, err := migrated.GetRoom(ctx, "general")
	if err != nil || migGen.ChannelType != domain.ChannelTypeDiscussion {
		t.Fatalf("expected migrated general room channel_type=discussion, got %+v err=%v", migGen, err)
	}
	if _, err := migrated.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:        "mig-roadmap",
		Title:       "Migrated Roadmap",
		ChannelType: domain.ChannelTypeRoadmap,
	}); err != nil {
		t.Fatalf("create roadmap on migrated db: %v", err)
	}
	migItems, err := migrated.UpdateRoadmap(ctx, "mig-roadmap", "Haku", "Haku", []domain.RoadmapChange{
		{Op: "add", Phase: strPtr("M1"), Title: strPtr("Migrated check")},
	})
	if err != nil || len(migItems) != 1 || migItems[0].Title != "Migrated check" {
		t.Fatalf("expected migrated roadmap update to succeed, got %+v err=%v", migItems, err)
	}
}


func TestRoadmapArchiveUndoReopenAndLegacyMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "d15-roadmap.db")
	s, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = s.Close() }()

	if _, err := s.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:        "d15-roadmap",
		Title:       "D15 Roadmap",
		Topic:       "Archive, undo, and reopen",
		ChannelType: domain.ChannelTypeRoadmap,
	}); err != nil {
		t.Fatalf("create roadmap room: %v", err)
	}

	requireErrCode := func(label string, err error, code domain.ErrorCode) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected error %s, got nil", label, code)
		}
		de, ok := domain.AsError(err)
		if !ok || de.Code != code {
			t.Fatalf("%s: expected error code %s, got %v", label, code, err)
		}
	}
	strPtr := func(v string) *string { return &v }

	// 1. Add pending item A and B, move A -> in_progress -> done.
	items, err := s.UpdateRoadmap(ctx, "d15-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "add", Phase: strPtr("Phase 1"), Title: strPtr("Item A"), Details: strPtr("Core workflow")},
		{Op: "add", Phase: strPtr("Phase 1"), Title: strPtr("Item B")},
	})
	if err != nil || len(items) != 2 {
		t.Fatalf("add items: items=%+v err=%v", items, err)
	}
	idA, idB := items[0].ID, items[1].ID

	items, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: idA, Status: strPtr(domain.RoadmapInProgress)},
	})
	if err != nil || items[0].Status != domain.RoadmapInProgress {
		t.Fatalf("move A in_progress: items=%+v err=%v", items, err)
	}

	items, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: idA, Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil {
		t.Fatalf("mark A done: %v", err)
	}
	doneA := items[0]
	if doneA.Status != domain.RoadmapDone || doneA.CompletedAt == nil || doneA.ArchivedAt == nil || doneA.ReworkCount != 0 {
		t.Fatalf("expected immediate archive fields on done A, got %+v", doneA)
	}
	if len(doneA.Completions) != 1 || doneA.Completions[0].CompletedBy != "Haku" || doneA.Completions[0].UnknownDate || doneA.Completions[0].CompletedAt == nil {
		t.Fatalf("expected 1 completion entry on done A, got %+v", doneA.Completions)
	}

	// 2. Archived items reject ordinary update edits or status reverts.
	_, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: idA, Status: strPtr(domain.RoadmapPending)},
	})
	requireErrCode("ordinary status revert on archived item", err, domain.ErrInvalidArgument)
	_, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: idA, Title: strPtr("Mutated archived title")},
	})
	requireErrCode("ordinary title edit on archived item", err, domain.ErrInvalidArgument)

	// 3. Undo rejects wrong actorKey and wrong expected_completed_at, succeeds for owner within 5s preserving in_progress.
	tsA := doneA.CompletedAt.UTC().Format(time.RFC3339Nano)
	_, err = s.UpdateRoadmap(ctx, "d15-roadmap", "OtherBot", "member:other", []domain.RoadmapChange{
		{Op: "undo", ID: idA, ExpectedCompletedAt: strPtr(tsA)},
	})
	requireErrCode("undo wrong actorKey", err, domain.ErrInvalidArgument)

	_, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "undo", ID: idA, ExpectedCompletedAt: strPtr("2020-01-01T00:00:00Z")},
	})
	requireErrCode("undo mismatched completed_at", err, domain.ErrInvalidArgument)

	items, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "undo", ID: idA, ExpectedCompletedAt: strPtr(tsA)},
	})
	if err != nil {
		t.Fatalf("valid undo: %v", err)
	}
	undoneA := items[0]
	if undoneA.Status != domain.RoadmapInProgress || undoneA.CompletedAt != nil || undoneA.ArchivedAt != nil || undoneA.ReworkCount != 0 || len(undoneA.Completions) != 0 {
		t.Fatalf("expected undo to restore previous_status=in_progress cleanly, got %+v", undoneA)
	}

	// 4. Undo from pending -> done -> undo restores exact pending status.
	items, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Planner", "member:p1", []domain.RoadmapChange{
		{Op: "update", ID: idB, Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil || items[1].CompletedAt == nil {
		t.Fatalf("mark B done: items=%+v err=%v", items, err)
	}
	tsB := items[1].CompletedAt.UTC().Format(time.RFC3339Nano)
	items, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Planner", "member:p1", []domain.RoadmapChange{
		{Op: "undo", ID: idB, ExpectedCompletedAt: strPtr(tsB)},
	})
	if err != nil || items[1].Status != domain.RoadmapPending || items[1].CompletedAt != nil {
		t.Fatalf("expected B restored to pending, got %+v err=%v", items, err)
	}

	// 5. Expired >5s undo window fails cleanly, then formal reopen preserves id/position/completions and increments rework_count.
	items, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Planner", "member:p1", []domain.RoadmapChange{
		{Op: "update", ID: idA, Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil || items[0].CompletedAt == nil {
		t.Fatalf("re-complete A: items=%+v err=%v", items, err)
	}
	oldTS := time.Now().UTC().Add(-6 * time.Second).Format(time.RFC3339Nano)
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite for age shift: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `UPDATE roadmap_items SET completed_at = ?, archived_at = ? WHERE id = ?`, oldTS, oldTS, idA); err != nil {
		_ = rawDB.Close()
		t.Fatalf("shift completed_at beyond undo window: %v", err)
	}
	_ = rawDB.Close()

	_, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Planner", "member:p1", []domain.RoadmapChange{
		{Op: "undo", ID: idA, ExpectedCompletedAt: strPtr(oldTS)},
	})
	requireErrCode("undo after 5s window", err, domain.ErrInvalidArgument)

	items, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "reopen", ID: idA, Status: strPtr(domain.RoadmapInProgress)},
	})
	if err != nil {
		t.Fatalf("formal reopen A: %v", err)
	}
	reopenedA := items[0]
	if reopenedA.ID != idA || reopenedA.Position != 1 || reopenedA.Status != domain.RoadmapInProgress || reopenedA.CompletedAt != nil || reopenedA.ArchivedAt != nil || reopenedA.ReworkCount != 1 || len(reopenedA.Completions) != 1 {
		t.Fatalf("unexpected reopened A state: %+v", reopenedA)
	}

	items, err = s.UpdateRoadmap(ctx, "d15-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: idA, Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil {
		t.Fatalf("second completion A: %v", err)
	}
	if items[0].ReworkCount != 1 || len(items[0].Completions) != 2 {
		t.Fatalf("expected rework_count=1 and 2 completions after 2nd completion, got %+v", items[0])
	}

	// 6. Legacy W3-16 database without D15 columns keeps legacy done rows as unknown date and preserves UnknownDate on reopen.
	legacyW316Path := filepath.Join(t.TempDir(), "legacy-w316.db")
	seedStore, err := store.Open(ctx, legacyW316Path)
	if err != nil {
		t.Fatalf("seed w3-16 store: %v", err)
	}
	if _, err := seedStore.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:        "legacy-roadmap",
		Title:       "Legacy W3-16 Roadmap",
		ChannelType: domain.ChannelTypeRoadmap,
	}); err != nil {
		t.Fatalf("create legacy roadmap room: %v", err)
	}
	_ = seedStore.Close()

	w316DB, err := sql.Open("sqlite", legacyW316Path)
	if err != nil {
		t.Fatalf("open legacy w3-16 sqlite: %v", err)
	}
	legacyNow := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = w316DB.ExecContext(ctx, `
		DROP TABLE roadmap_items;
		CREATE TABLE roadmap_items (
			id TEXT PRIMARY KEY,
			room_slug TEXT NOT NULL REFERENCES rooms(slug) ON DELETE CASCADE,
			phase TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL,
			details TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			position INTEGER NOT NULL DEFAULT 0,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		);
		INSERT INTO roadmap_items(id, room_slug, phase, title, details, status, position, updated_by, updated_at)
		VALUES
			('leg_done', 'legacy-roadmap', 'Phase 0', 'Old shipped task', 'Shipped in W3-16', 'done', 1, 'LegacyBot', ?),
			('leg_open', 'legacy-roadmap', 'Phase 1', 'Active task', '', 'pending', 2, 'LegacyBot', ?);
	`, legacyNow, legacyNow)
	_ = w316DB.Close()
	if err != nil {
		t.Fatalf("recreate legacy roadmap_items table: %v", err)
	}

	migStore, err := store.Open(ctx, legacyW316Path)
	if err != nil {
		t.Fatalf("reopen migrated w3-16 store: %v", err)
	}
	defer func() { _ = migStore.Close() }()

	migList, err := migStore.Roadmap(ctx, "legacy-roadmap")
	if err != nil || len(migList) != 2 {
		t.Fatalf("read migrated legacy roadmap: list=%+v err=%v", migList, err)
	}
	if migList[0].ID != "leg_done" || migList[0].Status != domain.RoadmapDone || migList[0].CompletedAt != nil || migList[0].ArchivedAt != nil || len(migList[0].Completions) != 0 {
		t.Fatalf("legacy done item must keep nil dates without fabricating updated_at, got %+v", migList[0])
	}

	migMD, err := migStore.ExportRoomMarkdown(ctx, "legacy-roadmap")
	if err != nil {
		t.Fatalf("export legacy roadmap markdown: %v", err)
	}
	if !strings.Contains(migMD, "## Archived") || !strings.Contains(migMD, "- [x] Old shipped task (Phase 0) — completed (unknown date)") {
		t.Fatalf("expected unknown date in archived export, got:\n%s", migMD)
	}

	migReopened, err := migStore.UpdateRoadmap(ctx, "legacy-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "reopen", ID: "leg_done", Status: strPtr(domain.RoadmapPending)},
	})
	if err != nil {
		t.Fatalf("reopen legacy done item: %v", err)
	}
	if migReopened[0].ReworkCount != 1 || len(migReopened[0].Completions) != 1 || !migReopened[0].Completions[0].UnknownDate || migReopened[0].Completions[0].CompletedAt != nil {
		t.Fatalf("expected UnknownDate history preserved on reopened legacy item, got %+v", migReopened[0])
	}

	migDone2, err := migStore.UpdateRoadmap(ctx, "legacy-roadmap", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: "leg_done", Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil {
		t.Fatalf("complete reopened legacy item: %v", err)
	}
	if len(migDone2[0].Completions) != 2 || !migDone2[0].Completions[0].UnknownDate || migDone2[0].Completions[1].CompletedAt == nil {
		t.Fatalf("expected [UnknownDate, timestamped] completions, got %+v", migDone2[0].Completions)
	}
}
