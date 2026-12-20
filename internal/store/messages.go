package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agent-chat/agent-chat/internal/domain"
)

const messageSelectCols = `
	id, room_slug, seq, member_id, author_name, author_is_human,
	kind, content, reply_to_seq, mentions_json, is_decision, commit_sha, review_status, attachments_json, question_id, no_broadcast_wake, mentions_only, timeline_hidden, edited_at, recalled_at, recalled_by, created_at
`

func scanMessage(sc scanner) (domain.Message, error) {
	var (
		m                  domain.Message
		authorIsHuman      int
		kind               string
		replyToSeq         sql.NullInt64
		mentionsJSON       string
		isDecision         int
		reviewStatus       string
		attachmentsJSON    string
		noBroadcastWakeInt int
		mentionsOnlyInt    int
		timelineHiddenInt  int
		editedAt           string
		recalledAt         string
		recalledBy         string
		createdAt          string
	)
	err := sc.Scan(
		&m.ID,
		&m.RoomSlug,
		&m.Seq,
		&m.MemberID,
		&m.AuthorName,
		&authorIsHuman,
		&kind,
		&m.Content,
		&replyToSeq,
		&mentionsJSON,
		&isDecision,
		&m.CommitSHA,
		&reviewStatus,
		&attachmentsJSON,
		&m.QuestionID,
		&noBroadcastWakeInt,
		&mentionsOnlyInt,
		&timelineHiddenInt,
		&editedAt,
		&recalledAt,
		&recalledBy,
		&createdAt,
	)
	if err != nil {
		return domain.Message{}, err
	}
	m.AuthorIsHuman = authorIsHuman == 1
	m.Kind = domain.MessageKind(kind)
	if replyToSeq.Valid {
		v := replyToSeq.Int64
		m.ReplyToSeq = &v
	}
	if err := json.Unmarshal([]byte(mentionsJSON), &m.Mentions); err != nil || m.Mentions == nil {
		m.Mentions = []string{}
	}
	m.IsDecision = isDecision == 1
	m.ReviewStatus = domain.ReviewStatus(reviewStatus)
	if strings.TrimSpace(attachmentsJSON) != "" && attachmentsJSON != "[]" {
		var atts []domain.Attachment
		if err := json.Unmarshal([]byte(attachmentsJSON), &atts); err == nil && len(atts) > 0 {
			m.Attachments = atts
		}
	}
	m.NoBroadcastWake = noBroadcastWakeInt == 1
	m.MentionsOnly = mentionsOnlyInt == 1
	m.TimelineHidden = timelineHiddenInt == 1
	if editedAt != "" {
		t := parseTime(editedAt)
		m.EditedAt = &t
	}
	if recalledAt != "" {
		t := parseTime(recalledAt)
		m.RecalledAt = &t
	}
	m.RecalledBy = recalledBy
	m.CreatedAt = parseTime(createdAt)
	return m, nil
}

func (s *Store) ReadRecentMessages(ctx context.Context, slug string, limit int) ([]domain.Message, error) {
	norm, err := domain.ValidateSlug(slug)
	if err != nil {
		return nil, err
	}
	limit = domain.ClampJoinContext(limit)

	rows, err := s.reader.QueryContext(ctx, `
		SELECT `+messageSelectCols+` FROM (
			SELECT `+messageSelectCols+` FROM messages
			WHERE room_slug = ?
			ORDER BY seq DESC
			LIMIT ?
		) sub ORDER BY seq ASC
	`, norm, limit)
	if err != nil {
		return nil, fmt.Errorf("read recent messages: %w", err)
	}
	defer rows.Close()

	msgs := make([]domain.Message, 0)
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan recent message: %w", err)
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.hydrateMessageQuestions(ctx, msgs)
	return msgs, nil
}

func (s *Store) ReadMessages(ctx context.Context, in domain.ReadMessagesInput) (domain.ReadMessagesResult, error) {
	room, err := s.GetRoom(ctx, in.Room)
	if err != nil {
		return domain.ReadMessagesResult{}, err
	}

	afterSeq := in.AfterSeq
	if in.UseMemberCursor {
		if in.MemberID == "" {
			return domain.ReadMessagesResult{}, domain.NewError(domain.ErrInvalidArgument, "member_id is required when after_seq is omitted", "")
		}
		m, err := s.GetMember(ctx, room.Slug, in.MemberID)
		if err != nil {
			return domain.ReadMessagesResult{}, err
		}
		if m.Removed {
			return domain.ReadMessagesResult{}, domain.NewError(domain.ErrMemberRemoved, "member has been removed from room", "")
		}
		afterSeq = m.LastReadSeq
	}
	limit := domain.ClampReadLimit(in.Limit)

	var (
		rows    *sql.Rows
		reverse bool
	)
	switch {
	case in.BeforeSeq > 0:
		query := `SELECT ` + messageSelectCols + ` FROM messages WHERE room_slug = ? AND seq < ?`
		if !in.IncludePasses {
			query += ` AND kind != 'pass'`
		}
		query += ` ORDER BY seq DESC LIMIT ?`
		rows, err = s.reader.QueryContext(ctx, query, room.Slug, in.BeforeSeq, limit+1)
		reverse = true
	case in.Tail:
		query := `SELECT ` + messageSelectCols + ` FROM messages WHERE room_slug = ?`
		if !in.IncludePasses {
			query += ` AND kind != 'pass'`
		}
		query += ` ORDER BY seq DESC LIMIT ?`
		rows, err = s.reader.QueryContext(ctx, query, room.Slug, limit+1)
		reverse = true
	default:
		if afterSeq < 0 {
			return domain.ReadMessagesResult{}, domain.NewError(domain.ErrInvalidArgument, "after_seq must be >= 0", "")
		}
		query := `SELECT ` + messageSelectCols + ` FROM messages WHERE room_slug = ? AND seq > ?`
		if !in.IncludePasses {
			query += ` AND kind != 'pass'`
		}
		query += ` ORDER BY seq ASC LIMIT ?`
		rows, err = s.reader.QueryContext(ctx, query, room.Slug, afterSeq, limit+1)
	}
	if err != nil {
		return domain.ReadMessagesResult{}, fmt.Errorf("read messages: %w", err)
	}
	defer rows.Close()

	msgs := make([]domain.Message, 0)
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return domain.ReadMessagesResult{}, fmt.Errorf("scan message: %w", err)
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return domain.ReadMessagesResult{}, err
	}

	hasMore := false
	if len(msgs) > limit {
		hasMore = true
		msgs = msgs[:limit]
	}
	if reverse && len(msgs) > 1 {
		for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
			msgs[i], msgs[j] = msgs[j], msgs[i]
		}
	}
	s.hydrateMessageQuestions(ctx, msgs)

	var lastReadSeq int64
	var readAdvanced bool
	if in.MarkRead && in.MemberID != "" {
		targetSeq := afterSeq
		if len(msgs) > 0 {
			targetSeq = msgs[len(msgs)-1].Seq
		} else if !hasMore && room.LatestSeq > targetSeq {
			targetSeq = room.LatestSeq
		}
		if updated, advanced, err := s.advanceMemberCursors(ctx, room.Slug, in.MemberID, targetSeq, true); err == nil {
			readAdvanced = advanced
			lastReadSeq = updated.LastReadSeq
		}
	} else if in.MemberID != "" {
		if m, err := s.GetMember(ctx, room.Slug, in.MemberID); err == nil {
			lastReadSeq = m.LastReadSeq
		}
	}

	return domain.ReadMessagesResult{
		RoomState:    room.State(),
		ReadAdvanced: readAdvanced,
		Messages:     msgs,
		AfterSeq:     afterSeq,
		LastReadSeq:  lastReadSeq,
		HasMore:      hasMore,
		LatestSeq:    room.LatestSeq,
	}, nil
}

// SearchMessages searches messages across one or all rooms by commit_sha (matching structured
// commit_sha prefix OR mentions in content), review_status, decision flag, kind, author, or text query.
func (s *Store) SearchMessages(ctx context.Context, in domain.SearchMessagesInput) (domain.SearchMessagesResult, error) {
	clauses := []string{"timeline_hidden = 0", "recalled_at = ''"}
	var args []any
	if strings.TrimSpace(in.Room) != "" {
		slug, err := domain.ValidateSlug(in.Room)
		if err != nil {
			return domain.SearchMessagesResult{}, err
		}
		clauses = append(clauses, "room_slug = ?")
		args = append(args, slug)
	}
	if strings.TrimSpace(in.CommitSHA) != "" {
		sha, err := domain.ValidateCommitSHA(in.CommitSHA)
		if err != nil {
			return domain.SearchMessagesResult{}, err
		}
		clauses = append(clauses, "(LOWER(commit_sha) LIKE ? OR LOWER(content) LIKE ?)")
		args = append(args, sha+"%", "%"+sha+"%")
	}
	if in.ReviewStatus != "" {
		if !in.ReviewStatus.Valid() {
			return domain.SearchMessagesResult{}, domain.NewError(domain.ErrInvalidArgument, "invalid review_status: "+string(in.ReviewStatus), "")
		}
		clauses = append(clauses, "review_status = ?")
		args = append(args, string(in.ReviewStatus))
	}
	if in.Kind != "" {
		if !in.Kind.Valid() {
			return domain.SearchMessagesResult{}, domain.NewError(domain.ErrInvalidArgument, "invalid kind: "+string(in.Kind), "")
		}
		clauses = append(clauses, "kind = ?")
		args = append(args, string(in.Kind))
	} else {
		clauses = append(clauses, "kind != 'pass'")
	}
	if in.OnlyDecisions {
		clauses = append(clauses, "is_decision = 1")
	}
	if strings.TrimSpace(in.Author) != "" {
		clauses = append(clauses, "LOWER(author_name) LIKE ?")
		args = append(args, "%"+strings.ToLower(strings.TrimSpace(in.Author))+"%")
	}
	if strings.TrimSpace(in.Query) != "" {
		q := "%" + strings.ToLower(strings.TrimSpace(in.Query)) + "%"
		clauses = append(clauses, "(LOWER(content) LIKE ? OR LOWER(commit_sha) LIKE ?)")
		args = append(args, q, q)
	}

	limit := domain.ClampReadLimit(in.Limit)
	sqlQuery := `SELECT ` + messageSelectCols + ` FROM messages`
	if len(clauses) > 0 {
		sqlQuery += ` WHERE ` + strings.Join(clauses, ` AND `)
	}
	sqlQuery += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.reader.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return domain.SearchMessagesResult{}, fmt.Errorf("search messages: %w", err)
	}
	defer rows.Close()

	msgs := make([]domain.Message, 0)
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return domain.SearchMessagesResult{}, err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return domain.SearchMessagesResult{}, err
	}

	hasMore := false
	if len(msgs) > limit {
		hasMore = true
		msgs = msgs[:limit]
	}
	s.hydrateMessageQuestions(ctx, msgs)

	return domain.SearchMessagesResult{
		Messages: msgs,
		Total:    len(msgs),
		HasMore:  hasMore,
	}, nil
}

// ReadMessagesForWaiter returns messages with seq > afterSeq excluding pass events and self-authored messages,
// optionally filtering strictly to mentions targeting the member (or @all).
func (s *Store) ReadMessagesForWaiter(ctx context.Context, member domain.Member, afterSeq int64, onlyMentions bool) ([]domain.Message, domain.RoomState, error) {
	room, err := s.GetRoom(ctx, member.RoomSlug)
	if err != nil {
		return nil, domain.RoomState{}, err
	}

	rows, err := s.reader.QueryContext(ctx, `
		SELECT `+messageSelectCols+` FROM messages
		WHERE room_slug = ? AND seq > ? AND kind != 'pass' AND recalled_at = ''
		ORDER BY seq ASC LIMIT ?
	`, member.RoomSlug, afterSeq, domain.MaxReadLimit)
	if err != nil {
		return nil, domain.RoomState{}, fmt.Errorf("read waiter messages: %w", err)
	}
	defer rows.Close()

	out := make([]domain.Message, 0)
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, domain.RoomState{}, err
		}
		if m.MemberID == member.MemberID {
			continue
		}
		if onlyMentions && !domain.MessageMentionsMember(m, member) {
			continue
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.RoomState{}, err
	}
	domain.MarkWakes(out, member)
	s.hydrateMessageQuestions(ctx, out)
	return out, room.State(), nil
}

// PostTxInfo exposes the locked room, actor, and roster state to an atomic pre-commit PostMessage hook.
type PostTxInfo struct {
	RoomSlug string
	NextSeq  int64
	Paused   bool
	Actor    domain.Member
	Roster   []domain.Member
	Mentions []string
}

// PostMessageHook executes inside the serialized PostMessage SQLite transaction before commit.
type PostMessageHook func(ctx context.Context, tx *sql.Tx, info PostTxInfo) error

// PostMessage atomically validates guardrails (pause, mute, max_auto_turns), checks optimistic
// concurrency (expected_last_seq / abort_if_stale), allocates the strictly monotonic room seq,
// inserts the message, and updates room/member counters in a single serialized SQLite transaction.
func (s *Store) PostMessage(ctx context.Context, in domain.PostMessageInput) (domain.PostMessageResult, domain.Room, domain.Member, error) {
	return s.PostMessageWithHook(ctx, in, nil)
}

// PostMessageWithHook executes PostMessage and invokes an optional hook inside the same
// write transaction before commit.
func (s *Store) PostMessageWithHook(ctx context.Context, in domain.PostMessageInput, hook PostMessageHook) (domain.PostMessageResult, domain.Room, domain.Member, error) {
	ctrl := in.Control
	bypassGuards := ctrl != nil && ctrl.BypassChatGuards
	skipAutoTurnCount := ctrl != nil && ctrl.SkipAutoTurnCount
	suppressBroadcast := ctrl != nil && ctrl.SuppressBroadcastWake

	slug, err := domain.ValidateSlug(in.Room)
	if err != nil {
		return domain.PostMessageResult{}, domain.Room{}, domain.Member{}, s.translateErr(err)
	}
	kind := in.Kind
	if kind == "" {
		kind = domain.KindChat
	}
	if !kind.ValidForPost() {
		return domain.PostMessageResult{}, domain.Room{}, domain.Member{}, domain.NewError(
			domain.ErrInvalidArgument,
			"invalid message kind: "+string(kind),
			"Allowed kinds: chat, proposal, decision, pass",
		)
	}
	content, err := domain.ValidateContentWithAttachments(in.Content, kind, len(in.AttachmentIDs) > 0)
	if err != nil {
		return domain.PostMessageResult{}, domain.Room{}, domain.Member{}, s.translateErr(err)
	}
	commitSHA, err := domain.ValidateCommitSHA(in.CommitSHA)
	if err != nil {
		return domain.PostMessageResult{}, domain.Room{}, domain.Member{}, s.translateErr(err)
	}
	if !in.ReviewStatus.Valid() {
		return domain.PostMessageResult{}, domain.Room{}, domain.Member{}, domain.NewError(
			domain.ErrInvalidArgument,
			"invalid review_status: "+string(in.ReviewStatus),
			"Allowed values: pending, approved, changes_requested, blocked",
		)
	}
	if in.ExpectedLastSeq != nil && *in.ExpectedLastSeq < 0 {
		return domain.PostMessageResult{}, domain.Room{}, domain.Member{}, domain.NewError(domain.ErrInvalidArgument, "expected_last_seq must be >= 0", "")
	}

	s.writeMu.Lock()
	var (
		result  domain.PostMessageResult
		newSeq  int64
		wroteTx bool
	)
	err = func() error {
		defer s.writeMu.Unlock()

		tx, err := s.writer.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin post_message tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		// 1. Load room state.
		var (
			pausedInt     int
			maxAutoTurns  int
			autoTurnsUsed int
			currentSeq    int64
			channelType   string
		)
		err = tx.QueryRowContext(ctx, `
			SELECT paused, max_auto_turns, auto_turns_used, latest_seq, channel_type
			FROM rooms WHERE slug = ?
		`, slug).Scan(&pausedInt, &maxAutoTurns, &autoTurnsUsed, &currentSeq, &channelType)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.NewError(domain.ErrRoomNotFound, "room not found: "+slug, "")
		}
		if err != nil {
			return fmt.Errorf("load room in post tx: %w", err)
		}
		if channelType == domain.ChannelTypeRoadmap {
			return domain.NewError(domain.ErrInvalidArgument, "A roadmap channel takes no messages.", "Use update_roadmap to change its items.")
		}
		paused := pausedInt == 1

		// 2. Load member state.
		row := tx.QueryRowContext(ctx, `SELECT `+memberSelectCols+` FROM members WHERE room_slug = ? AND member_id = ?`, slug, in.MemberID)
		member, err := scanMember(row)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.NewError(domain.ErrMemberNotFound, "member not found in room", "Call join_room first.")
		}
		if err != nil {
			return fmt.Errorf("load member in post tx: %w", err)
		}
		if binding := in.WorkerBinding; binding != nil {
			if member.Status == domain.StatusOffline || !member.AutoWake || member.ClientType != binding.ClientType ||
				member.Workspace != binding.Workspace || member.ConversationRef != binding.ConversationRef ||
				member.MemberID != binding.MemberID || member.RoomSlug != binding.RoomSlug || in.ReplyToSeq == nil {
				return errors.New("worker binding changed while composing")
			}
			if member.LastReadSeq >= *in.ReplyToSeq {
				return nil
			}
		}
		if member.Removed {
			return domain.NewError(domain.ErrMemberRemoved, "you have been removed from this room by the owner", "Do not continue posting; notify your user.")
		}

		// 3. Enforce room guardrails for non-human, non-pass posts.
		if !member.IsHuman && kind != domain.KindPass {
			if member.Muted {
				return domain.NewError(
					domain.ErrMemberMuted,
					"you are currently muted in this room",
					"You may still read or wait_for_messages, but wait until unmuted before posting.",
				)
			}
			if !bypassGuards {
				if paused {
					return domain.NewError(
						domain.ErrRoomPaused,
						"room is currently paused by the human owner",
						"Call wait_for_messages to wait until the human finishes summarizing and resumes the room.",
					)
				}
				if maxAutoTurns > 0 && autoTurnsUsed >= maxAutoTurns {
					return domain.NewError(
						domain.ErrAutoTurnLimitReached,
						fmt.Sprintf("auto-turn limit reached (%d/%d consecutive AI turns without human input)", autoTurnsUsed, maxAutoTurns),
						"Stop posting and call wait_for_messages so the human owner can weigh in or reset the turn budget.",
					)
				}
			}
		}

		// 4. Validate reply_to_seq if supplied.
		if in.ReplyToSeq != nil {
			var exists int
			err = tx.QueryRowContext(ctx, `SELECT 1 FROM messages WHERE room_slug = ? AND seq = ?`, slug, *in.ReplyToSeq).Scan(&exists)
			if errors.Is(err, sql.ErrNoRows) {
				return domain.NewError(domain.ErrReplyTargetNotFound, fmt.Sprintf("reply_to_seq %d does not exist in room %s", *in.ReplyToSeq, slug), "")
			}
			if err != nil {
				return fmt.Errorf("check reply_to_seq: %w", err)
			}
		}

		// 5. Optimistic concurrency check (expected_last_seq).
		missed := make([]domain.Message, 0)
		stale := false
		hasHumanInterjection := false
		if in.ExpectedLastSeq != nil && currentSeq > *in.ExpectedLastSeq {
			stale = true
			mRows, err := tx.QueryContext(ctx, `
				SELECT `+messageSelectCols+` FROM messages
				WHERE room_slug = ? AND seq > ? AND kind != 'pass'
				ORDER BY seq ASC
			`, slug, *in.ExpectedLastSeq)
			if err != nil {
				return fmt.Errorf("query missed messages: %w", err)
			}
			for mRows.Next() {
				mm, err := scanMessage(mRows)
				if err != nil {
					mRows.Close()
					return err
				}
				if mm.AuthorIsHuman && mm.RecalledAt == nil {
					hasHumanInterjection = true
				}
				missed = append(missed, mm)
			}
			mRows.Close()
			if len(missed) == 0 {
				// Only pass messages advanced seq; not meaningfully stale.
				stale = false
			}
		}

		shouldAbort := in.AbortIfStale || (in.AbortIfHuman && hasHumanInterjection)
		if stale && shouldAbort {
			reason := "room advanced while composing; review missed_messages before posting"
			if in.AbortIfHuman && !in.AbortIfStale {
				reason = "human owner interjected while composing; review missed_messages before posting"
			}
			result = domain.PostMessageResult{
				Posted:               false,
				Stale:                true,
				CurrentSeq:           currentSeq,
				MissedMessages:       missed,
				HasHumanInterjection: hasHumanInterjection,
				RoomState: domain.RoomState{
					Room:          slug,
					Paused:        paused,
					MaxAutoTurns:  maxAutoTurns,
					AutoTurnsUsed: autoTurnsUsed,
					LatestSeq:     currentSeq,
				},
				Reason: reason,
			}
			return nil
		}

		// 6. Load active members for canonical @mention resolution.
		rosterRows, err := tx.QueryContext(ctx, `SELECT `+memberSelectCols+` FROM members WHERE room_slug = ? AND removed = 0`, slug)
		if err != nil {
			return fmt.Errorf("load roster for mentions: %w", err)
		}
		roster := make([]domain.Member, 0)
		for rosterRows.Next() {
			rm, err := scanMember(rosterRows)
			if err != nil {
				rosterRows.Close()
				return err
			}
			roster = append(roster, rm)
		}
		rosterRows.Close()

		mentions := domain.ResolveMentions(content, in.Mentions, roster)
		if ctrl != nil && ctrl.OverrideMentions != nil {
			mentions = append([]string{}, ctrl.OverrideMentions...)
		}
		mentionsOnly := false
		if member.IsHuman && !suppressBroadcast && (ctrl == nil || ctrl.OverrideMentions == nil) &&
			kind != domain.KindPass && kind != domain.KindSystem {
			if mentions, mentionsOnly, err = addressHumanChat(ctx, tx, slug, in.ReplyToSeq, member.MemberID, roster, mentions); err != nil {
				return err
			}
		}
		if hook != nil {
			if err := hook(ctx, tx, PostTxInfo{
				RoomSlug: slug,
				NextSeq:  currentSeq + 1,
				Paused:   paused,
				Actor:    member,
				Roster:   roster,
				Mentions: mentions,
			}); err != nil {
				return err
			}
		}
		mentionsBytes, _ := json.Marshal(mentions)

		attachments, err := loadAttachmentsForRoomTx(ctx, tx, slug, in.AttachmentIDs)
		if err != nil {
			return err
		}
		attachmentsJSON := "[]"
		if len(attachments) > 0 {
			if ab, mErr := json.Marshal(attachments); mErr == nil {
				attachmentsJSON = string(ab)
			}
		}

		// 7. Atomically allocate next seq and insert message.
		newSeq = currentSeq + 1
		nowTime := time.Now().UTC()
		nowStr := formatTime(nowTime)
		isDecision := kind == domain.KindDecision

		var replyVal any
		if in.ReplyToSeq != nil {
			replyVal = *in.ReplyToSeq
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO messages (
				room_slug, seq, member_id, author_name, author_is_human,
				kind, content, reply_to_seq, mentions_json, is_decision, commit_sha, review_status, attachments_json, no_broadcast_wake, mentions_only, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, slug, newSeq, member.MemberID, member.DisplayName, boolToInt(member.IsHuman),
			string(kind), content, replyVal, string(mentionsBytes), boolToInt(isDecision), commitSHA, string(in.ReviewStatus), attachmentsJSON, boolToInt(suppressBroadcast), boolToInt(mentionsOnly), nowStr)
		if err != nil {
			return fmt.Errorf("insert message: %w", err)
		}
		msgID, _ := res.LastInsertId()

		// 8. Update room counters:
		//    - Human message resets auto_turns_used to 0 (and advances human_last_read_seq).
		//    - AI non-pass message increments auto_turns_used.
		//    - AI pass message or SkipAutoTurnCount keeps auto_turns_used unchanged.
		nextAutoTurns := autoTurnsUsed
		if !skipAutoTurnCount {
			if member.IsHuman {
				nextAutoTurns = 0
			} else if kind != domain.KindPass {
				nextAutoTurns = autoTurnsUsed + 1
			}
		}

		if member.IsHuman {
			if _, err := tx.ExecContext(ctx, `
				UPDATE rooms
				SET latest_seq = ?, auto_turns_used = ?, human_last_read_seq = ?, updated_at = ?
				WHERE slug = ?
			`, newSeq, nextAutoTurns, newSeq, nowStr, slug); err != nil {
				return fmt.Errorf("update room after human post: %w", err)
			}
		} else {
			if _, err := tx.ExecContext(ctx, `
				UPDATE rooms
				SET latest_seq = ?, auto_turns_used = ?, updated_at = ?
				WHERE slug = ?
			`, newSeq, nextAutoTurns, nowStr, slug); err != nil {
				return fmt.Errorf("update room after ai post: %w", err)
			}
		}

		// 9. Update member status & cursors (preserve explicit 'working' state; avoid skipping over missed messages when stale).
		nextStatus := domain.StatusOnline
		if kind == domain.KindPass {
			nextStatus = domain.StatusIdle
		} else if member.Status == domain.StatusWorking {
			nextStatus = domain.StatusWorking
		}
		readTarget := newSeq
		if stale && in.ExpectedLastSeq != nil {
			readTarget = *in.ExpectedLastSeq
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE members
			SET status = ?, last_read_seq = MAX(last_read_seq, ?), last_delivered_seq = MAX(last_delivered_seq, ?), last_seen_at = ?
			WHERE member_id = ?
		`, string(nextStatus), readTarget, newSeq, nowStr, member.MemberID); err != nil {
			return fmt.Errorf("update member after post: %w", err)
		}

		postedMsg := &domain.Message{
			ID:              msgID,
			RoomSlug:        slug,
			Seq:             newSeq,
			MemberID:        member.MemberID,
			AuthorName:      member.DisplayName,
			AuthorIsHuman:   member.IsHuman,
			Kind:            kind,
			Content:         content,
			ReplyToSeq:      in.ReplyToSeq,
			Mentions:        mentions,
			IsDecision:      isDecision,
			CommitSHA:       commitSHA,
			ReviewStatus:    in.ReviewStatus,
			Attachments:     attachments,
			NoBroadcastWake: suppressBroadcast,
			MentionsOnly:    mentionsOnly,
			CreatedAt:       nowTime,
		}
		if !paused && (maxAutoTurns <= 0 || nextAutoTurns < maxAutoTurns) {
			for _, target := range roster {
				if err := queueWake(ctx, tx, target, *postedMsg); err != nil {
					return err
				}
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit post_message: %w", err)
		}
		wroteTx = true

		result = domain.PostMessageResult{
			DeliveryWarnings:     offlineTargets(postedMsg, roster),
			Posted:               true,
			Stale:                stale,
			CurrentSeq:           newSeq,
			Message:              postedMsg,
			MissedMessages:       missed,
			HasHumanInterjection: hasHumanInterjection,
			RoomState: domain.RoomState{
				Room:          slug,
				Paused:        paused,
				MaxAutoTurns:  maxAutoTurns,
				AutoTurnsUsed: nextAutoTurns,
				LatestSeq:     newSeq,
			},
		}
		return nil
	}()
	if err != nil {
		return domain.PostMessageResult{}, domain.Room{}, domain.Member{}, s.translateErr(err)
	}
	if len(result.MissedMessages) > 0 {
		s.hydrateMessageQuestions(ctx, result.MissedMessages)
	}

	room, err := s.GetRoom(ctx, slug)
	if err != nil {
		return result, domain.Room{}, domain.Member{}, err
	}
	member, err := s.GetMember(ctx, slug, in.MemberID)
	if err != nil {
		return result, room, domain.Member{}, err
	}
	_ = wroteTx
	return result, room, member, nil
}

// SetMessageDecision explicitly marks or unmarks a message as a Decision (拍板结论),
// and optionally attaches or updates commit_sha and review_status.
func (s *Store) SetMessageDecision(ctx context.Context, slug string, seq int64, isDecision bool, commitSHAOpt *string, reviewStatusOpt *domain.ReviewStatus) (domain.Message, error) {
	norm, err := domain.ValidateSlug(slug)
	if err != nil {
		return domain.Message{}, err
	}

	var shaVal *string
	if commitSHAOpt != nil {
		v, err := domain.ValidateCommitSHA(*commitSHAOpt)
		if err != nil {
			return domain.Message{}, err
		}
		shaVal = &v
	}
	if reviewStatusOpt != nil && !reviewStatusOpt.Valid() {
		return domain.Message{}, domain.NewError(domain.ErrInvalidArgument, "invalid review_status: "+string(*reviewStatusOpt), "")
	}

	s.writeMu.Lock()
	defer func() { s.writeMu.Unlock() }()

	var existingRecalledAt string
	err = s.writer.QueryRowContext(ctx, `SELECT recalled_at FROM messages WHERE room_slug = ? AND seq = ?`, norm, seq).Scan(&existingRecalledAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Message{}, domain.NewError(domain.ErrInvalidArgument, fmt.Sprintf("message #%d not found in room %s", seq, norm), "")
	}
	if err != nil {
		return domain.Message{}, s.translateErr(fmt.Errorf("check message decision target: %w", err))
	}
	if existingRecalledAt != "" {
		return domain.Message{}, domain.NewError(domain.ErrMessageImmutable, "recalled messages cannot be marked as decisions", "")
	}

	var (
		setParts = []string{"is_decision = ?"}
		args     = []any{boolToInt(isDecision)}
	)
	if shaVal != nil {
		setParts = append(setParts, "commit_sha = ?")
		args = append(args, *shaVal)
	}
	if reviewStatusOpt != nil {
		setParts = append(setParts, "review_status = ?")
		args = append(args, string(*reviewStatusOpt))
	}
	args = append(args, norm, seq)

	res, err := s.writer.ExecContext(ctx, `
		UPDATE messages SET `+strings.Join(setParts, ", ")+`
		WHERE room_slug = ? AND seq = ?
	`, args...)
	if err != nil {
		return domain.Message{}, s.translateErr(fmt.Errorf("set message decision: %w", err))
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return domain.Message{}, domain.NewError(domain.ErrInvalidArgument, fmt.Sprintf("message #%d not found in room %s", seq, norm), "")
	}

	row := s.reader.QueryRowContext(ctx, `SELECT `+messageSelectCols+` FROM messages WHERE room_slug = ? AND seq = ?`, norm, seq)
	msg, err := scanMessage(row)
	if err != nil {
		return domain.Message{}, err
	}
	if msg.QuestionID != "" {
		if q, qErr := s.GetQuestion(ctx, msg.QuestionID); qErr == nil {
			msg.Question = &q
		}
	}
	return msg, nil
}

func isMessageMutable(msg domain.Message) error {
	if msg.RecalledAt != nil ||
		msg.TimelineHidden ||
		msg.QuestionID != "" ||
		msg.NoBroadcastWake ||
		msg.Kind == domain.KindPass ||
		msg.Kind == domain.KindSystem {
		return domain.NewError(domain.ErrMessageImmutable, "this message cannot be edited or recalled", "")
	}
	return nil
}

// addressHumanChat applies the channel reply path (D45) to a human chat message that mentions nobody.
// A reply to an agent's message addresses that agent, stored as a mention so delivery tracking and
// offline warnings cover it. Otherwise a mentions-only channel wakes nobody. Duty members cannot be
// assigned yet, so duty and everyone channels keep waking every AI.
func addressHumanChat(ctx context.Context, tx *sql.Tx, slug string, replyTo *int64, author string, roster []domain.Member, mentions []string) ([]string, bool, error) {
	if len(mentions) > 0 {
		return mentions, false, nil
	}
	if replyTo != nil {
		var target string
		err := tx.QueryRowContext(ctx, `SELECT member_id FROM messages WHERE room_slug = ? AND seq = ? AND recalled_at = ''`, slug, *replyTo).Scan(&target)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, false, fmt.Errorf("load replied message: %w", err)
		}
		for _, m := range roster {
			if m.MemberID == target && target != author && !m.IsHuman && m.ClientType != "system" {
				return []string{target}, false, nil
			}
		}
	}
	var mode string
	if err := tx.QueryRowContext(ctx, `SELECT reply_mode FROM rooms WHERE slug = ?`, slug).Scan(&mode); err != nil {
		return nil, false, fmt.Errorf("load reply mode: %w", err)
	}
	return mentions, mode == domain.ReplyModeMentions, nil
}

func loadActiveRosterTx(ctx context.Context, tx *sql.Tx, slug string) ([]domain.Member, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+memberSelectCols+` FROM members WHERE room_slug = ? AND removed = 0`, slug)
	if err != nil {
		return nil, fmt.Errorf("load roster: %w", err)
	}
	defer rows.Close()

	roster := make([]domain.Member, 0)
	for rows.Next() {
		rm, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		roster = append(roster, rm)
	}
	return roster, rows.Err()
}

func loadMessageMutationContextTx(ctx context.Context, tx *sql.Tx, slug, memberID string, seq int64) (domain.Member, domain.Message, error) {
	var roomExists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM rooms WHERE slug = ?`, slug).Scan(&roomExists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Member{}, domain.Message{}, domain.NewError(domain.ErrRoomNotFound, "room not found: "+slug, "")
		}
		return domain.Member{}, domain.Message{}, fmt.Errorf("check room: %w", err)
	}

	actor, err := scanMember(tx.QueryRowContext(ctx, `SELECT `+memberSelectCols+` FROM members WHERE room_slug = ? AND member_id = ?`, slug, memberID))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Member{}, domain.Message{}, domain.NewError(domain.ErrMemberNotFound, "member not found in room", "Call join_room first.")
	}
	if err != nil {
		return domain.Member{}, domain.Message{}, fmt.Errorf("load actor member: %w", err)
	}
	if actor.Removed {
		return domain.Member{}, domain.Message{}, domain.NewError(domain.ErrMemberRemoved, "you have been removed from this room by the owner", "")
	}

	msg, err := scanMessage(tx.QueryRowContext(ctx, `SELECT `+messageSelectCols+` FROM messages WHERE room_slug = ? AND seq = ?`, slug, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Member{}, domain.Message{}, domain.NewError(domain.ErrMessageNotFound, fmt.Sprintf("message #%d not found in room %s", seq, slug), "")
	}
	if err != nil {
		return domain.Member{}, domain.Message{}, fmt.Errorf("load target message: %w", err)
	}
	if err := isMessageMutable(msg); err != nil {
		return domain.Member{}, domain.Message{}, err
	}
	return actor, msg, nil
}

// EditMessage updates an existing mutable message in place while preserving seq and recalculating mentions.
func (s *Store) EditMessage(ctx context.Context, in domain.EditMessageInput) (domain.Message, error) {
	slug, err := domain.ValidateSlug(in.Room)
	if err != nil {
		return domain.Message{}, s.translateErr(err)
	}
	if in.Seq <= 0 {
		return domain.Message{}, domain.NewError(domain.ErrInvalidArgument, "seq must be >= 1", "")
	}
	if strings.TrimSpace(in.MemberID) == "" {
		return domain.Message{}, domain.NewError(domain.ErrInvalidArgument, "member_id is required", "")
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var updated domain.Message
	err = func() error {
		tx, err := s.writer.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin edit_message tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		actor, msg, err := loadMessageMutationContextTx(ctx, tx, slug, in.MemberID, in.Seq)
		if err != nil {
			return err
		}
		if !actor.IsHuman && actor.Muted {
			return domain.NewError(domain.ErrMemberMuted, "you are currently muted in this room", "")
		}
		if msg.MemberID != actor.MemberID {
			return domain.NewError(domain.ErrPermissionDenied, "only the original author can edit a message", "")
		}

		content, err := domain.ValidateContentWithAttachments(in.Content, msg.Kind, len(msg.Attachments) > 0)
		if err != nil {
			return err
		}
		roster, err := loadActiveRosterTx(ctx, tx, slug)
		if err != nil {
			return err
		}
		mentions := domain.ResolveMentions(content, nil, roster)
		mentionsOnly := msg.MentionsOnly
		if msg.AuthorIsHuman && !msg.NoBroadcastWake && msg.Kind != domain.KindPass && msg.Kind != domain.KindSystem {
			if mentions, mentionsOnly, err = addressHumanChat(ctx, tx, slug, msg.ReplyToSeq, msg.MemberID, roster, mentions); err != nil {
				return err
			}
		}
		mentionsBytes, _ := json.Marshal(mentions)

		nowTime := time.Now().UTC()
		nowStr := formatTime(nowTime)
		if _, err := tx.ExecContext(ctx, `
			UPDATE messages
			SET content = ?, mentions_json = ?, mentions_only = ?, edited_at = ?
			WHERE room_slug = ? AND seq = ?
		`, content, string(mentionsBytes), boolToInt(mentionsOnly), nowStr, slug, in.Seq); err != nil {
			return fmt.Errorf("update edited message: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE members SET last_seen_at = ? WHERE member_id = ?`, nowStr, actor.MemberID); err != nil {
			return fmt.Errorf("update actor last_seen_at: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit edit_message: %w", err)
		}

		msg.Content = content
		msg.Mentions = mentions
		msg.MentionsOnly = mentionsOnly
		msg.EditedAt = &nowTime
		updated = msg
		return nil
	}()
	if err != nil {
		return domain.Message{}, s.translateErr(err)
	}
	return updated, nil
}

// RecallMessage soft-recalls a mutable message in place while keeping monotonic room seq intact.
func (s *Store) RecallMessage(ctx context.Context, in domain.RecallMessageInput) (domain.Message, error) {
	slug, err := domain.ValidateSlug(in.Room)
	if err != nil {
		return domain.Message{}, s.translateErr(err)
	}
	if in.Seq <= 0 {
		return domain.Message{}, domain.NewError(domain.ErrInvalidArgument, "seq must be >= 1", "")
	}
	if strings.TrimSpace(in.MemberID) == "" {
		return domain.Message{}, domain.NewError(domain.ErrInvalidArgument, "member_id is required", "")
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var recalled domain.Message
	err = func() error {
		tx, err := s.writer.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin recall_message tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		actor, msg, err := loadMessageMutationContextTx(ctx, tx, slug, in.MemberID, in.Seq)
		if err != nil {
			return err
		}
		if msg.MemberID != actor.MemberID && !actor.IsHuman {
			return domain.NewError(domain.ErrPermissionDenied, "only the author or a human owner can recall a message", "")
		}

		nowTime := time.Now().UTC()
		nowStr := formatTime(nowTime)
		if _, err := tx.ExecContext(ctx, `
			UPDATE messages
			SET content = '', mentions_json = '[]', attachments_json = '[]', is_decision = 0, commit_sha = '', review_status = '', recalled_at = ?, recalled_by = ?
			WHERE room_slug = ? AND seq = ?
		`, nowStr, actor.MemberID, slug, in.Seq); err != nil {
			return fmt.Errorf("update recalled message: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE members SET last_seen_at = ? WHERE member_id = ?`, nowStr, actor.MemberID); err != nil {
			return fmt.Errorf("update actor last_seen_at: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit recall_message: %w", err)
		}

		msg.Content = ""
		msg.Mentions = []string{}
		msg.Attachments = nil
		msg.IsDecision = false
		msg.CommitSHA = ""
		msg.ReviewStatus = ""
		msg.RecalledAt = &nowTime
		msg.RecalledBy = actor.MemberID
		recalled = msg
		return nil
	}()
	if err != nil {
		return domain.Message{}, s.translateErr(err)
	}
	return recalled, nil
}
