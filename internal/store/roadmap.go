package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agent-chat/agent-chat/internal/domain"
)

const roadmapSchema = `
CREATE TABLE IF NOT EXISTS roadmap_items(
    id                  TEXT PRIMARY KEY,
    room_slug           TEXT NOT NULL REFERENCES rooms(slug) ON DELETE CASCADE,
    phase               TEXT NOT NULL DEFAULT '',
    title               TEXT NOT NULL,
    details             TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'in_progress', 'done')),
    position            INTEGER NOT NULL,
    updated_by          TEXT NOT NULL DEFAULT '',
    updated_at          TEXT NOT NULL,
    completed_at        TEXT NOT NULL DEFAULT '',
    archived_at         TEXT NOT NULL DEFAULT '',
    rework_count        INTEGER NOT NULL DEFAULT 0 CHECK (rework_count >= 0),
    completions_json    TEXT NOT NULL DEFAULT '[]',
    previous_status       TEXT NOT NULL DEFAULT '',
    completed_actor_key   TEXT NOT NULL DEFAULT '',
    last_completion_stamp TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_roadmap_room ON roadmap_items(room_slug, position);
`

func migrateRoadmapColumns(ctx context.Context, db *sql.DB) error {
	cols, err := tableColumns(ctx, db, "roadmap_items")
	if err != nil {
		return fmt.Errorf("inspect roadmap_items columns: %w", err)
	}
	adds := []struct {
		name string
		ddl  string
	}{
		{"completed_at", `ALTER TABLE roadmap_items ADD COLUMN completed_at TEXT NOT NULL DEFAULT ''`},
		{"archived_at", `ALTER TABLE roadmap_items ADD COLUMN archived_at TEXT NOT NULL DEFAULT ''`},
		{"rework_count", `ALTER TABLE roadmap_items ADD COLUMN rework_count INTEGER NOT NULL DEFAULT 0 CHECK (rework_count >= 0)`},
		{"completions_json", `ALTER TABLE roadmap_items ADD COLUMN completions_json TEXT NOT NULL DEFAULT '[]'`},
		{"previous_status", `ALTER TABLE roadmap_items ADD COLUMN previous_status TEXT NOT NULL DEFAULT ''`},
		{"completed_actor_key", `ALTER TABLE roadmap_items ADD COLUMN completed_actor_key TEXT NOT NULL DEFAULT ''`},
		{"last_completion_stamp", `ALTER TABLE roadmap_items ADD COLUMN last_completion_stamp TEXT NOT NULL DEFAULT ''`},
	}
	addedLastStamp := false
	for _, col := range adds {
		if !cols[col.name] {
			if _, err := db.ExecContext(ctx, col.ddl); err != nil {
				return fmt.Errorf("add %s column to roadmap_items: %w", col.name, err)
			}
			if col.name == "last_completion_stamp" {
				addedLastStamp = true
			}
		}
	}
	if addedLastStamp {
		if _, err := db.ExecContext(ctx, `
			UPDATE roadmap_items
			SET last_completion_stamp = completed_at
			WHERE completed_at != '' AND last_completion_stamp = ''
		`); err != nil {
			return fmt.Errorf("backfill last_completion_stamp on roadmap_items: %w", err)
		}
	}
	return nil
}

func validateRoadmapText(field, v string, minLen, maxLen int) (string, error) {
	v = strings.TrimSpace(v)
	if n := utf8.RuneCountInString(v); n < minLen || n > maxLen {
		return "", domain.NewError(domain.ErrInvalidArgument, fmt.Sprintf("A roadmap %s takes %d to %d characters.", field, minLen, maxLen), "")
	}
	return v, nil
}

func validateRoadmapStatus(v string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(v))
	switch norm {
	case domain.RoadmapPending, domain.RoadmapInProgress, domain.RoadmapDone:
		return norm, nil
	default:
		return "", domain.NewError(domain.ErrInvalidArgument, "A roadmap status must be pending, in_progress, or done.", "")
	}
}

func (s *Store) Roadmap(ctx context.Context, slug string) ([]domain.RoadmapItem, error) {
	norm, err := domain.ValidateSlug(slug)
	if err != nil {
		return nil, err
	}
	var channelType string
	err = s.reader.QueryRowContext(ctx, `SELECT channel_type FROM rooms WHERE slug = ?`, norm).Scan(&channelType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.NewError(domain.ErrRoomNotFound, "room not found: "+norm, "")
	}
	if err != nil {
		return nil, s.translateErr(fmt.Errorf("check roadmap room: %w", err))
	}
	if channelType != domain.ChannelTypeRoadmap {
		return nil, domain.NewError(domain.ErrInvalidArgument, "This channel has no roadmap.", "")
	}
	return roadmapItems(ctx, s.reader, norm)
}

type roadmapQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func decodeCompletions(raw string) []domain.RoadmapCompletion {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var list []domain.RoadmapCompletion
	if json.Unmarshal([]byte(raw), &list) != nil || len(list) == 0 {
		return nil
	}
	return list
}

func encodeCompletions(list []domain.RoadmapCompletion) string {
	if len(list) == 0 {
		return "[]"
	}
	b, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func roadmapItems(ctx context.Context, q roadmapQueryer, slug string) ([]domain.RoadmapItem, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, phase, title, details, status, position, updated_by, updated_at,
		       completed_at, archived_at, rework_count, completions_json
		FROM roadmap_items
		WHERE room_slug = ?
		ORDER BY position ASC, id ASC
	`, slug)
	if err != nil {
		return nil, fmt.Errorf("query roadmap items: %w", err)
	}
	defer rows.Close()

	items := []domain.RoadmapItem{}
	for rows.Next() {
		var (
			it          domain.RoadmapItem
			at          string
			completedAt string
			archivedAt  string
			compJSON    string
		)
		if err := rows.Scan(
			&it.ID, &it.Phase, &it.Title, &it.Details, &it.Status, &it.Position, &it.UpdatedBy, &at,
			&completedAt, &archivedAt, &it.ReworkCount, &compJSON,
		); err != nil {
			return nil, fmt.Errorf("scan roadmap item: %w", err)
		}
		it.UpdatedAt = parseTime(at)
		if t := parseTime(completedAt); !t.IsZero() {
			it.CompletedAt = &t
		}
		if t := parseTime(archivedAt); !t.IsZero() {
			it.ArchivedAt = &t
		}
		it.Completions = decodeCompletions(compJSON)
		items = append(items, it)
	}
	return items, rows.Err()
}

// UpdateRoadmap applies changes sequentially in one atomic transaction; any invalid change rolls back the entire batch.
func (s *Store) UpdateRoadmap(ctx context.Context, slug, actor, actorKey string, changes []domain.RoadmapChange) ([]domain.RoadmapItem, error) {
	norm, err := domain.ValidateSlug(slug)
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 || len(changes) > domain.MaxRoadmapBatchChanges {
		return nil, domain.NewError(domain.ErrInvalidArgument, fmt.Sprintf("Send 1 to %d roadmap changes at once.", domain.MaxRoadmapBatchChanges), "")
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin update_roadmap tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		channelType string
		archivedInt int
	)
	err = tx.QueryRowContext(ctx, `SELECT channel_type, archived FROM rooms WHERE slug = ?`, norm).Scan(&channelType, &archivedInt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.NewError(domain.ErrRoomNotFound, "room not found: "+norm, "")
	}
	if err != nil {
		return nil, s.translateErr(fmt.Errorf("load roadmap room: %w", err))
	}
	if archivedInt == 1 {
		return nil, domain.NewError(domain.ErrInvalidArgument, "Archived roadmap channels are read-only.", "")
	}
	if channelType != domain.ChannelTypeRoadmap {
		return nil, domain.NewError(domain.ErrInvalidArgument, "This channel has no roadmap.", "")
	}

	cleanActor := strings.TrimSpace(actor)
	if cleanActor == "" {
		cleanActor = "Owner"
	}
	cleanActorKey := strings.TrimSpace(actorKey)
	if cleanActorKey == "" {
		cleanActorKey = cleanActor
	}
	nowTime := s.utcNow()
	nowStr := formatTime(nowTime)
	for i, c := range changes {
		if err := applyRoadmapChange(ctx, tx, norm, cleanActor, cleanActorKey, nowTime, nowStr, c); err != nil {
			if de, ok := domain.AsError(err); ok {
				return nil, domain.NewError(de.Code, fmt.Sprintf("Change %d: %s", i+1, de.Message), de.Hint)
			}
			return nil, s.translateErr(err)
		}
	}

	items, err := roadmapItems(ctx, tx, norm)
	if err != nil {
		return nil, s.translateErr(err)
	}
	if len(items) > domain.MaxRoadmapItems {
		return nil, domain.NewError(domain.ErrInvalidArgument, fmt.Sprintf("A roadmap holds at most %d items.", domain.MaxRoadmapItems), "")
	}
	if err := tx.Commit(); err != nil {
		return nil, s.translateErr(fmt.Errorf("commit update_roadmap: %w", err))
	}
	return items, nil
}

type roadmapRowState struct {
	status              string
	completedAt         string
	archivedAt          string
	reworkCount         int
	completionsJSON     string
	prevStatus          string
	completedActorKey   string
	lastCompletionStamp string
}

func loadRoadmapRowState(ctx context.Context, tx *sql.Tx, id, slug string) (roadmapRowState, error) {
	var st roadmapRowState
	err := tx.QueryRowContext(ctx, `
		SELECT status, completed_at, archived_at, rework_count, completions_json, previous_status, completed_actor_key, last_completion_stamp
		FROM roadmap_items
		WHERE id = ? AND room_slug = ?
	`, id, slug).Scan(
		&st.status,
		&st.completedAt,
		&st.archivedAt,
		&st.reworkCount,
		&st.completionsJSON,
		&st.prevStatus,
		&st.completedActorKey,
		&st.lastCompletionStamp,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return st, domain.NewError(domain.ErrInvalidArgument, "No roadmap item "+id+" in this channel.", "")
	}
	return st, err
}

func nextMonotonicCompletionTime(nowTime time.Time, row roadmapRowState, comps []domain.RoadmapCompletion) time.Time {
	candidate := nowTime.UTC()
	bump := func(t time.Time) {
		if !t.IsZero() && !candidate.After(t) {
			candidate = t.UTC().Add(time.Nanosecond)
		}
	}
	bump(parseTime(row.lastCompletionStamp))
	bump(parseTime(row.completedAt))
	for _, comp := range comps {
		if comp.CompletedAt != nil {
			bump(*comp.CompletedAt)
		}
	}
	return candidate
}

func applyRoadmapChange(ctx context.Context, tx *sql.Tx, slug, actor, actorKey string, nowTime time.Time, nowStr string, c domain.RoadmapChange) error {
	validateOpt := func(p *string, name string, minLen, maxLen int) (*string, error) {
		if p == nil {
			return nil, nil
		}
		v, err := validateRoadmapText(name, *p, minLen, maxLen)
		if err != nil {
			return nil, err
		}
		return &v, nil
	}
	op := strings.ToLower(strings.TrimSpace(c.Op))
	if op != "undo" && c.ExpectedCompletedAt != nil {
		return domain.NewError(domain.ErrInvalidArgument, "expected_completed_at is only valid with op=undo.", "")
	}
	if op != "move" && (c.BeforeID != nil || c.AfterID != nil || c.Position != nil || c.ExpectedUpdatedAt != nil || c.ExpectedOrder != nil) {
		return domain.NewError(domain.ErrInvalidArgument, "before_id, after_id, position, expected_updated_at, and expected_order are only valid with op=move.", "")
	}
	phase, err := validateOpt(c.Phase, "phase", 0, 80)
	if err != nil {
		return err
	}
	title, err := validateOpt(c.Title, "title", 1, 200)
	if err != nil {
		return err
	}
	details, err := validateOpt(c.Details, "details", 0, 4000)
	if err != nil {
		return err
	}
	var status *string
	if c.Status != nil {
		v, err := validateRoadmapStatus(*c.Status)
		if err != nil {
			return err
		}
		status = &v
	}

	switch op {
	case "add":
		if title == nil {
			return domain.NewError(domain.ErrInvalidArgument, "A new roadmap item needs a title.", "")
		}
		item := domain.RoadmapItem{Title: *title, Status: domain.RoadmapPending}
		if phase != nil {
			item.Phase = *phase
		}
		if details != nil {
			item.Details = *details
		}
		if status != nil {
			item.Status = *status
		}
		var (
			completedAtStr string
			archivedAtStr  string
			compJSON       = "[]"
		)
		if item.Status == domain.RoadmapDone {
			completedAtStr = nowStr
			archivedAtStr = nowStr
			t := nowTime
			compJSON = encodeCompletions([]domain.RoadmapCompletion{{CompletedAt: &t, CompletedBy: actor}})
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO roadmap_items (
				id, room_slug, phase, title, details, status, position, updated_by, updated_at,
				completed_at, archived_at, rework_count, completions_json, previous_status, completed_actor_key, last_completion_stamp
			)
			VALUES (?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM roadmap_items WHERE room_slug = ?), ?, ?, ?, ?, 0, ?, '', '', ?)
		`, domain.NewID("rm"), slug, item.Phase, item.Title, item.Details, item.Status, slug, actor, nowStr, completedAtStr, archivedAtStr, compJSON, completedAtStr)
		return err

	case "update":
		id := strings.TrimSpace(c.ID)
		if id == "" {
			return domain.NewError(domain.ErrInvalidArgument, "A roadmap item id is required.", "")
		}
		row, err := loadRoadmapRowState(ctx, tx, id, slug)
		if err != nil {
			return err
		}
		if row.status == domain.RoadmapDone || row.archivedAt != "" {
			return domain.NewError(domain.ErrInvalidArgument, "Archived roadmap items are read-only. Reopen the item first.", "")
		}
		if status != nil && *status == domain.RoadmapDone {
			comps := decodeCompletions(row.completionsJSON)
			// Coarse or fixed clocks can repeat a timestamp across undo/reopen and immediate completion.
			compTime := nextMonotonicCompletionTime(nowTime, row, comps)
			compStr := formatTime(compTime)
			comps = append(comps, domain.RoadmapCompletion{CompletedAt: &compTime, CompletedBy: actor})
			_, err = tx.ExecContext(ctx, `
				UPDATE roadmap_items
				SET phase = COALESCE(?, phase),
				    title = COALESCE(?, title),
				    details = COALESCE(?, details),
				    status = ?,
				    completed_at = ?,
				    archived_at = ?,
				    completions_json = ?,
				    previous_status = ?,
				    completed_actor_key = ?,
				    last_completion_stamp = ?,
				    updated_by = ?,
				    updated_at = ?
				WHERE id = ? AND room_slug = ?
			`, phase, title, details, domain.RoadmapDone, compStr, compStr, encodeCompletions(comps), row.status, actorKey, compStr, actor, nowStr, id, slug)
			return err
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE roadmap_items
			SET phase = COALESCE(?, phase),
			    title = COALESCE(?, title),
			    details = COALESCE(?, details),
			    status = COALESCE(?, status),
			    updated_by = ?,
			    updated_at = ?
			WHERE id = ? AND room_slug = ?
		`, phase, title, details, status, actor, nowStr, id, slug)
		return err

	case "move":
		return applyRoadmapMove(ctx, tx, slug, actor, nowStr, phase, title, details, status, c)

	case "reopen":
		id := strings.TrimSpace(c.ID)
		if id == "" {
			return domain.NewError(domain.ErrInvalidArgument, "A roadmap item id is required.", "")
		}
		if phase != nil || title != nil || details != nil {
			return domain.NewError(domain.ErrInvalidArgument, "Reopen only accepts id and optional status (pending or in_progress).", "")
		}
		targetStatus := domain.RoadmapPending
		if status != nil {
			if *status == domain.RoadmapDone {
				return domain.NewError(domain.ErrInvalidArgument, "Reopen status must be pending or in_progress.", "")
			}
			targetStatus = *status
		}
		row, err := loadRoadmapRowState(ctx, tx, id, slug)
		if err != nil {
			return err
		}
		if row.status != domain.RoadmapDone && row.archivedAt == "" {
			return domain.NewError(domain.ErrInvalidArgument, "Only completed or archived roadmap items can be reopened.", "")
		}
		comps := decodeCompletions(row.completionsJSON)
		if row.status == domain.RoadmapDone && row.completedAt == "" && len(comps) == 0 {
			comps = append(comps, domain.RoadmapCompletion{UnknownDate: true})
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE roadmap_items
			SET status = ?,
			    completed_at = '',
			    archived_at = '',
			    previous_status = '',
			    completed_actor_key = '',
			    rework_count = ?,
			    completions_json = ?,
			    updated_by = ?,
			    updated_at = ?
			WHERE id = ? AND room_slug = ?
		`, targetStatus, row.reworkCount+1, encodeCompletions(comps), actor, nowStr, id, slug)
		return err

	case "undo":
		id := strings.TrimSpace(c.ID)
		if id == "" {
			return domain.NewError(domain.ErrInvalidArgument, "A roadmap item id is required.", "")
		}
		if phase != nil || title != nil || details != nil || status != nil {
			return domain.NewError(domain.ErrInvalidArgument, "Undo only accepts id and expected_completed_at.", "")
		}
		if c.ExpectedCompletedAt == nil || strings.TrimSpace(*c.ExpectedCompletedAt) == "" {
			return domain.NewError(domain.ErrInvalidArgument, "expected_completed_at is required for undo.", "")
		}
		expectedTS, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*c.ExpectedCompletedAt))
		if err != nil {
			return domain.NewError(domain.ErrInvalidArgument, "Invalid expected_completed_at timestamp.", "")
		}
		row, err := loadRoadmapRowState(ctx, tx, id, slug)
		if err != nil {
			return err
		}
		if row.status != domain.RoadmapDone || row.completedAt == "" || row.archivedAt == "" ||
			(row.prevStatus != domain.RoadmapPending && row.prevStatus != domain.RoadmapInProgress) || row.completedActorKey == "" {
			return domain.NewError(domain.ErrInvalidArgument, "This completion cannot be undone. Use reopen instead.", "")
		}
		if row.completedActorKey != actorKey {
			return domain.NewError(domain.ErrInvalidArgument, "Only the member who completed this item can undo it.", "")
		}
		completedTS := parseTime(row.completedAt)
		if completedTS.IsZero() || !expectedTS.Equal(completedTS) {
			return domain.NewError(domain.ErrInvalidArgument, "Completion timestamp does not match the latest completion.", "")
		}
		if elapsed := nowTime.Sub(completedTS); elapsed < -time.Millisecond || elapsed > domain.RoadmapUndoWindow {
			return domain.NewError(domain.ErrInvalidArgument, "The 5-second undo window has expired. Use reopen instead.", "")
		}
		comps := decodeCompletions(row.completionsJSON)
		if n := len(comps); n > 0 && comps[n-1].CompletedAt != nil && comps[n-1].CompletedAt.Equal(completedTS) {
			comps = comps[:n-1]
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE roadmap_items
			SET status = ?,
			    completed_at = '',
			    archived_at = '',
			    previous_status = '',
			    completed_actor_key = '',
			    completions_json = ?,
			    updated_by = ?,
			    updated_at = ?
			WHERE id = ? AND room_slug = ?
		`, row.prevStatus, encodeCompletions(comps), actor, nowStr, id, slug)
		return err

	case "remove":
		id := strings.TrimSpace(c.ID)
		if id == "" {
			return domain.NewError(domain.ErrInvalidArgument, "A roadmap item id is required.", "")
		}
		row, err := loadRoadmapRowState(ctx, tx, id, slug)
		if err != nil {
			return err
		}
		if row.status == domain.RoadmapDone || row.archivedAt != "" {
			return domain.NewError(domain.ErrInvalidArgument, "Archived roadmap items are read-only. Reopen this item before removing it.", "")
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM roadmap_items WHERE id = ? AND room_slug = ?`, id, slug)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return domain.NewError(domain.ErrInvalidArgument, "No roadmap item "+id+" in this channel.", "")
		}
		return nil

	default:
		return domain.NewError(domain.ErrInvalidArgument, "A roadmap change op must be add, update, move, reopen, undo, or remove.", "")
	}
}

type roadmapOrderRow struct {
	id         string
	phase      string
	status     string
	archivedAt string
	position   int
	updatedAt  string
}

func (r roadmapOrderRow) isArchived() bool {
	return r.status == domain.RoadmapDone || r.archivedAt != ""
}

func applyRoadmapMove(
	ctx context.Context,
	tx *sql.Tx,
	slug, actor, nowStr string,
	phase, title, details, status *string,
	c domain.RoadmapChange,
) error {
	id := strings.TrimSpace(c.ID)
	if id == "" {
		return domain.NewError(domain.ErrInvalidArgument, "A roadmap item id is required.", "")
	}
	if title != nil || details != nil || status != nil {
		return domain.NewError(domain.ErrInvalidArgument, "Move only changes phase and position, not title, details, or status.", "")
	}

	selectorCount := 0
	var beforeID, afterID string
	if c.BeforeID != nil {
		selectorCount++
		beforeID = strings.TrimSpace(*c.BeforeID)
		if beforeID == id {
			return domain.NewError(domain.ErrInvalidArgument, "A roadmap item cannot be moved relative to itself.", "")
		}
	}
	if c.AfterID != nil {
		selectorCount++
		afterID = strings.TrimSpace(*c.AfterID)
		if afterID == "" {
			return domain.NewError(domain.ErrInvalidArgument, "after_id cannot be empty.", "")
		}
		if afterID == id {
			return domain.NewError(domain.ErrInvalidArgument, "A roadmap item cannot be moved relative to itself.", "")
		}
	}
	if c.Position != nil {
		selectorCount++
		if *c.Position < 1 {
			return domain.NewError(domain.ErrInvalidArgument, "Move position must be >= 1.", "")
		}
	}
	if selectorCount > 1 {
		return domain.NewError(domain.ErrInvalidArgument, "Specify at most one of before_id, after_id, or position.", "")
	}
	if selectorCount == 0 && phase == nil {
		return domain.NewError(domain.ErrInvalidArgument, "Move requires phase, before_id, after_id, or position.", "")
	}

	var expectedUpdatedAt time.Time
	hasExpected := c.ExpectedUpdatedAt != nil
	if hasExpected {
		rawExpected := strings.TrimSpace(*c.ExpectedUpdatedAt)
		if rawExpected == "" {
			return domain.NewError(domain.ErrInvalidArgument, "expected_updated_at cannot be empty.", "")
		}
		parsed, err := time.Parse(time.RFC3339Nano, rawExpected)
		if err != nil {
			return domain.NewError(domain.ErrInvalidArgument, "Invalid expected_updated_at timestamp.", "")
		}
		expectedUpdatedAt = parsed
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT id, phase, status, archived_at, position, updated_at
		FROM roadmap_items
		WHERE room_slug = ?
		ORDER BY position ASC, id ASC
	`, slug)
	if err != nil {
		return fmt.Errorf("load roadmap order: %w", err)
	}
	defer rows.Close()

	var (
		active   []roadmapOrderRow
		archived []roadmapOrderRow
		target   *roadmapOrderRow
	)
	for rows.Next() {
		var row roadmapOrderRow
		if err := rows.Scan(&row.id, &row.phase, &row.status, &row.archivedAt, &row.position, &row.updatedAt); err != nil {
			return fmt.Errorf("scan roadmap order row: %w", err)
		}
		if row.id == id {
			copied := row
			target = &copied
		}
		if row.isArchived() {
			archived = append(archived, row)
		} else {
			active = append(active, row)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if target == nil {
		return domain.NewError(domain.ErrInvalidArgument, "No roadmap item "+id+" in this channel.", "")
	}
	if target.isArchived() {
		return domain.NewError(domain.ErrInvalidArgument, "Archived roadmap items are read-only. Reopen the item first.", "")
	}
	if hasExpected {
		currentUpdated := parseTime(target.updatedAt)
		if currentUpdated.IsZero() || !expectedUpdatedAt.Equal(currentUpdated) {
			return domain.NewError(domain.ErrConflict, "This roadmap item changed elsewhere. Reload and try again.", "")
		}
	}
	if c.ExpectedOrder != nil {
		if len(c.ExpectedOrder) != len(active) {
			return domain.NewError(domain.ErrConflict, "The roadmap order changed elsewhere. Reload and try again.", "")
		}
		for i, wantID := range c.ExpectedOrder {
			if strings.TrimSpace(wantID) != active[i].id {
				return domain.NewError(domain.ErrConflict, "The roadmap order changed elsewhere. Reload and try again.", "")
			}
		}
	}

	// Flatten active items by current visual phase order so interleaved legacy positions stay grouped.
	var phaseOrder []string
	phaseBuckets := make(map[string][]roadmapOrderRow)
	for _, row := range active {
		if _, exists := phaseBuckets[row.phase]; !exists {
			phaseOrder = append(phaseOrder, row.phase)
		}
		phaseBuckets[row.phase] = append(phaseBuckets[row.phase], row)
	}
	visualActive := make([]roadmapOrderRow, 0, len(active))
	for _, ph := range phaseOrder {
		visualActive = append(visualActive, phaseBuckets[ph]...)
	}
	targetVisualIdx := -1
	remaining := make([]roadmapOrderRow, 0, len(visualActive)-1)
	for i, row := range visualActive {
		if row.id == id {
			targetVisualIdx = i
			continue
		}
		remaining = append(remaining, row)
	}

	newPhase := target.phase
	insertIdx := len(remaining)
	switch {
	case beforeID != "":
		anchorIdx := -1
		for i, row := range remaining {
			if row.id == beforeID {
				anchorIdx = i
				break
			}
		}
		if anchorIdx < 0 {
			return domain.NewError(domain.ErrInvalidArgument, "Target roadmap item "+beforeID+" is not active in this channel.", "")
		}
		if phase != nil && *phase != remaining[anchorIdx].phase {
			return domain.NewError(domain.ErrInvalidArgument, "before_id must belong to the target phase.", "")
		}
		insertIdx = anchorIdx
		newPhase = remaining[anchorIdx].phase
	case afterID != "":
		anchorIdx := -1
		for i, row := range remaining {
			if row.id == afterID {
				anchorIdx = i
				break
			}
		}
		if anchorIdx < 0 {
			return domain.NewError(domain.ErrInvalidArgument, "Target roadmap item "+afterID+" is not active in this channel.", "")
		}
		if phase != nil && *phase != remaining[anchorIdx].phase {
			return domain.NewError(domain.ErrInvalidArgument, "after_id must belong to the target phase.", "")
		}
		insertIdx = anchorIdx + 1
		newPhase = remaining[anchorIdx].phase
	case c.Position != nil:
		idx := *c.Position - 1
		if idx > len(remaining) {
			idx = len(remaining)
		}
		insertIdx = idx
		if phase != nil {
			newPhase = *phase
		}
	default:
		if phase != nil {
			newPhase = *phase
		}
		lastInPhase := -1
		for i, row := range remaining {
			if row.phase == newPhase {
				lastInPhase = i
			}
		}
		if lastInPhase >= 0 {
			insertIdx = lastInPhase + 1
		} else if newPhase == target.phase && targetVisualIdx >= 0 {
			insertIdx = targetVisualIdx
		}
	}

	moved := *target
	moved.phase = newPhase
	finalActive := make([]roadmapOrderRow, 0, len(active))
	finalActive = append(finalActive, remaining[:insertIdx]...)
	finalActive = append(finalActive, moved)
	finalActive = append(finalActive, remaining[insertIdx:]...)

	// Reuse active position slots so archived rows keep their stored position untouched.
	slots := make([]int, len(active))
	strictlyIncreasing := true
	for i, row := range active {
		slots[i] = row.position
		if row.position < 1 || (i > 0 && row.position <= slots[i-1]) {
			strictlyIncreasing = false
		}
	}
	if !strictlyIncreasing {
		archivedPos := make(map[int]bool, len(archived))
		for _, row := range archived {
			archivedPos[row.position] = true
		}
		nextPos := 1
		for i := range slots {
			for archivedPos[nextPos] {
				nextPos++
			}
			slots[i] = nextPos
			nextPos++
		}
	}

	changed := newPhase != target.phase
	if !changed {
		for i, row := range finalActive {
			if slots[i] != row.position {
				changed = true
				break
			}
		}
	}
	if !changed {
		return nil
	}

	for i, row := range finalActive {
		newPos := slots[i]
		if row.id == id {
			if _, err := tx.ExecContext(ctx, `
				UPDATE roadmap_items
				SET phase = ?, position = ?, updated_by = ?, updated_at = ?
				WHERE id = ? AND room_slug = ?
			`, newPhase, newPos, actor, nowStr, id, slug); err != nil {
				return fmt.Errorf("move roadmap item %s: %w", id, err)
			}
		} else if newPos != row.position {
			if _, err := tx.ExecContext(ctx, `
				UPDATE roadmap_items
				SET position = ?
				WHERE id = ? AND room_slug = ?
			`, newPos, row.id, slug); err != nil {
				return fmt.Errorf("reindex roadmap item %s: %w", row.id, err)
			}
		}
	}
	return nil
}
