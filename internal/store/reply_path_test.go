package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/store"
)

// D45: a human message that mentions nobody follows the channel reply mode, and a human reply
// wakes only the agent it answers. Alpha and Beta reply to the same request; Gamma is an
// unrelated team in the same channel.
func TestHumanReplyPath(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	join := func(name string) domain.Member {
		res, err := s.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: name, ClientType: "codex", ConversationRef: "conv-" + name, AutoWake: true})
		if err != nil {
			t.Fatalf("join %s: %v", name, err)
		}
		return res.Member
	}
	alpha, beta, gamma := join("Alpha"), join("Beta"), join("Gamma")
	agents := []domain.Member{alpha, beta, gamma}
	owner, err := s.EnsureHumanMember(ctx, "general", "Owner")
	if err != nil {
		t.Fatalf("owner: %v", err)
	}

	var latest int64
	post := func(author domain.Member, content string, replyTo *int64) domain.Message {
		t.Helper()
		res, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{Room: "general", MemberID: author.MemberID, Content: content, ReplyToSeq: replyTo})
		if err != nil || !res.Posted {
			t.Fatalf("post %q: res=%+v err=%v", content, res, err)
		}
		latest = res.Message.Seq
		return *res.Message
	}
	// Names with a queued wake for the latest message; the queue is cleared afterwards.
	woken := func() []string {
		t.Helper()
		pending, err := s.PendingWakes(ctx)
		if err != nil {
			t.Fatalf("pending wakes: %v", err)
		}
		var names []string
		for _, p := range pending {
			for _, a := range agents {
				if a.MemberID == p.MemberID {
					names = append(names, a.DisplayName)
				}
			}
			if _, err := s.MarkRead(ctx, "general", p.MemberID, latest); err != nil {
				t.Fatalf("mark read: %v", err)
			}
		}
		slices.Sort(names)
		return names
	}
	expectWoken := func(step string, want ...string) {
		t.Helper()
		if got := woken(); !slices.Equal(got, want) {
			t.Fatalf("%s: woken %v, want %v", step, got, want)
		}
	}
	seq := func(m domain.Message) *int64 { return &m.Seq }

	room, err := s.GetRoom(ctx, "general")
	if err != nil || room.ReplyMode != domain.ReplyModeDuty {
		t.Fatalf("default reply mode: room=%+v err=%v", room, err)
	}

	// No duty member can be assigned yet, so a duty channel wakes every AI.
	request := post(owner, "Plan the release", nil)
	if len(request.Mentions) != 0 || request.MentionsOnly {
		t.Fatalf("unaddressed request stored as %+v", request)
	}
	expectWoken("unaddressed message", "Alpha", "Beta", "Gamma")

	// Two overlapping replies wake nobody.
	alphaReply := post(alpha, "I will take it", seq(request))
	betaReply := post(beta, "I will take it too", seq(request))
	expectWoken("agent replies")

	// The owner corrects Alpha by replying to Alpha's message: only Alpha wakes.
	correction := post(owner, "Not the installer, the release notes", seq(alphaReply))
	if !slices.Equal(correction.Mentions, []string{alpha.MemberID}) {
		t.Fatalf("correction mentions %v, want Alpha", correction.Mentions)
	}
	expectWoken("reply to Alpha", "Alpha")

	// An explicit mention outranks the reply target.
	post(owner, "@Gamma can you check this?", seq(betaReply))
	expectWoken("reply naming Gamma", "Gamma")

	// An agent's reply is not addressed to the agent it answers.
	if m := post(beta, "Alpha, I can review it", seq(alphaReply)); len(m.Mentions) != 0 {
		t.Fatalf("agent reply mentions %v, want none", m.Mentions)
	}
	expectWoken("agent reply")

	// Editing the correction keeps it addressed to Alpha.
	edited, err := s.EditMessage(ctx, domain.EditMessageInput{Room: "general", Seq: correction.Seq, MemberID: owner.MemberID, Content: "Not the installer: the release notes"})
	if err != nil || !slices.Equal(edited.Mentions, []string{alpha.MemberID}) {
		t.Fatalf("edited correction: %+v err=%v", edited, err)
	}

	bad := "nobody"
	if _, _, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{ReplyMode: &bad}); err == nil {
		t.Fatalf("expected an invalid reply mode to be rejected")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.ErrInvalidArgument {
		t.Fatalf("invalid reply mode error: %v", err)
	}
	mentionsMode := domain.ReplyModeMentions
	if room, _, err := s.UpdateRoom(ctx, "general", domain.UpdateRoomInput{ReplyMode: &mentionsMode}); err != nil || room.ReplyMode != domain.ReplyModeMentions {
		t.Fatalf("set mentions mode: room=%+v err=%v", room, err)
	}
	since := latest

	quiet := post(owner, "Anyone around?", nil)
	if !quiet.MentionsOnly || len(quiet.Mentions) != 0 {
		t.Fatalf("mentions-only message stored as %+v", quiet)
	}
	expectWoken("unaddressed message, mentions only")
	post(owner, "@all standup in five minutes", nil)
	expectWoken("@all, mentions only", "Alpha", "Beta", "Gamma")
	post(owner, "Use yesterday's draft", seq(alphaReply))
	expectWoken("reply to Alpha, mentions only", "Alpha")

	// Replying to a human message falls back to the channel reply mode (mentions_only here).
	if m := post(owner, "Self follow-up", seq(request)); !m.MentionsOnly || len(m.Mentions) != 0 {
		t.Fatalf("reply to human in mentions mode: %+v", m)
	}
	expectWoken("reply to human, mentions only")

	// Replying to a recalled agent message falls back to the channel reply mode.
	gammaReply := post(gamma, "Temporary note", seq(request))
	if _, err := s.RecallMessage(ctx, domain.RecallMessageInput{Room: "general", Seq: gammaReply.Seq, MemberID: gamma.MemberID}); err != nil {
		t.Fatalf("recall gamma reply: %v", err)
	}
	if m := post(owner, "Reply to recalled", seq(gammaReply)); !m.MentionsOnly || len(m.Mentions) != 0 {
		t.Fatalf("reply to recalled in mentions mode: %+v", m)
	}
	expectWoken("reply to recalled, mentions only")

	// Editing a quiet message to add @Beta clears mentions_only; removing it restores mentions_only.
	editedQuiet, err := s.EditMessage(ctx, domain.EditMessageInput{Room: "general", Seq: quiet.Seq, MemberID: owner.MemberID, Content: "@Beta can you check?"})
	if err != nil || editedQuiet.MentionsOnly || !slices.Equal(editedQuiet.Mentions, []string{beta.MemberID}) {
		t.Fatalf("edit quiet add mention: %+v err=%v", editedQuiet, err)
	}
	editedQuietBack, err := s.EditMessage(ctx, domain.EditMessageInput{Room: "general", Seq: quiet.Seq, MemberID: owner.MemberID, Content: "Never mind"})
	if err != nil || !editedQuietBack.MentionsOnly || len(editedQuietBack.Mentions) != 0 {
		t.Fatalf("edit quiet remove mention: %+v err=%v", editedQuietBack, err)
	}

	// Waiting seats see whether each message is addressed to them.
	// Since includes: quiet(edited back), @all, reply to Alpha, reply to human, recalled(filtered), reply to recalled.
	for _, tc := range []struct {
		seat domain.Member
		want []bool
	}{
		{alpha, []bool{false, true, true, false, false}},
		{beta, []bool{false, true, false, false, false}},
	} {
		msgs, _, err := s.ReadMessagesForWaiter(ctx, tc.seat, since, false)
		if err != nil || len(msgs) != len(tc.want) {
			t.Fatalf("%s waiter read: %d messages, err=%v", tc.seat.DisplayName, len(msgs), err)
		}
		for i, m := range msgs {
			if m.WakesMe == nil || *m.WakesMe != tc.want[i] {
				t.Fatalf("%s #%d wakes_me=%v, want %v", tc.seat.DisplayName, m.Seq, m.WakesMe, tc.want[i])
			}
		}
	}
}

func TestLegacyDBMigrationAddsReplyModeAndMentionsOnly(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	legacyDDL := `
CREATE TABLE rooms (
    slug                TEXT PRIMARY KEY,
    title               TEXT NOT NULL,
    topic               TEXT NOT NULL DEFAULT '',
    paused              INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
    max_auto_turns      INTEGER NOT NULL DEFAULT 50 CHECK (max_auto_turns >= 0),
    auto_turns_used     INTEGER NOT NULL DEFAULT 0 CHECK (auto_turns_used >= 0),
    latest_seq          INTEGER NOT NULL DEFAULT 0 CHECK (latest_seq >= 0),
    human_last_read_seq INTEGER NOT NULL DEFAULT 0 CHECK (human_last_read_seq >= 0),
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL
);
CREATE TABLE members (
    member_id        TEXT PRIMARY KEY,
    room_slug        TEXT NOT NULL REFERENCES rooms(slug) ON DELETE CASCADE,
    agent_id         TEXT NOT NULL,
    display_name     TEXT NOT NULL,
    is_human         INTEGER NOT NULL DEFAULT 0 CHECK (is_human IN (0, 1)),
    role             TEXT NOT NULL DEFAULT '',
    client_type      TEXT NOT NULL DEFAULT 'unknown',
    conversation_ref TEXT NOT NULL DEFAULT '',
    workspace        TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'online',
    status_reason    TEXT NOT NULL DEFAULT '',
    muted            INTEGER NOT NULL DEFAULT 0 CHECK (muted IN (0, 1)),
    auto_wake        INTEGER NOT NULL DEFAULT 0 CHECK (auto_wake IN (0, 1)),
    removed          INTEGER NOT NULL DEFAULT 0 CHECK (removed IN (0, 1)),
    last_read_seq      INTEGER NOT NULL DEFAULT 0 CHECK (last_read_seq >= 0),
    last_delivered_seq INTEGER NOT NULL DEFAULT 0 CHECK (last_delivered_seq >= 0),
    mcp_session_id     TEXT NOT NULL DEFAULT '',
    last_seen_at       TEXT NOT NULL,
    joined_at          TEXT NOT NULL
);
CREATE TABLE messages (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    room_slug       TEXT NOT NULL REFERENCES rooms(slug) ON DELETE CASCADE,
    seq             INTEGER NOT NULL CHECK (seq > 0),
    member_id       TEXT NOT NULL REFERENCES members(member_id),
    author_name     TEXT NOT NULL,
    author_is_human INTEGER NOT NULL DEFAULT 0 CHECK (author_is_human IN (0, 1)),
    kind            TEXT NOT NULL DEFAULT 'chat',
    content         TEXT NOT NULL,
    reply_to_seq    INTEGER NULL,
    mentions_json   TEXT NOT NULL DEFAULT '[]',
    is_decision     INTEGER NOT NULL DEFAULT 0 CHECK (is_decision IN (0, 1)),
    created_at      TEXT NOT NULL,
    UNIQUE(room_slug, seq)
);
CREATE TABLE questions (
    id           TEXT PRIMARY KEY,
    room_slug    TEXT NOT NULL REFERENCES rooms(slug) ON DELETE CASCADE,
    message_seq  INTEGER NOT NULL CHECK (message_seq > 0),
    member_id    TEXT NOT NULL REFERENCES members(member_id),
    author_name  TEXT NOT NULL,
    title        TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    items_json   TEXT NOT NULL,
    status       TEXT NOT NULL DEFAULT 'open',
    answers_json TEXT NOT NULL DEFAULT '[]',
    answer_note  TEXT NOT NULL DEFAULT '',
    answered_by  TEXT NOT NULL DEFAULT '',
    answer_seq   INTEGER NULL,
    created_at   TEXT NOT NULL,
    answered_at  TEXT NOT NULL DEFAULT ''
);
INSERT INTO rooms (slug, title, topic, created_at, updated_at) VALUES ('general', 'General', '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO members (member_id, room_slug, agent_id, display_name, is_human, joined_at, last_seen_at) VALUES ('human_general', 'general', 'human', 'Owner', 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO messages (room_slug, seq, member_id, author_name, author_is_human, kind, content, created_at) VALUES ('general', 1, 'human_general', 'Owner', 1, 'chat', 'hello', '2026-01-01T00:00:00Z');
`
	if _, err := db.ExecContext(ctx, legacyDDL); err != nil {
		_ = db.Close()
		t.Fatalf("seed legacy schema: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	s, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open migrated store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	room, err := s.GetRoom(ctx, "general")
	if err != nil {
		t.Fatalf("get migrated room: %v", err)
	}
	if room.ReplyMode != domain.ReplyModeDuty {
		t.Fatalf("migrated room reply_mode = %q, want %q", room.ReplyMode, domain.ReplyModeDuty)
	}
	res, err := s.ReadMessages(ctx, domain.ReadMessagesInput{Room: "general", AfterSeq: 0, Limit: 10})
	if err != nil || len(res.Messages) != 1 {
		t.Fatalf("read migrated messages: %+v err=%v", res, err)
	}
	if res.Messages[0].MentionsOnly {
		t.Fatalf("expected legacy message mentions_only=false, got true")
	}
}
