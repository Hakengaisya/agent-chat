package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/agent-chat/agent-chat/internal/domain"
)

func TestRoadmapFixedClockMonotonicUndoAndRemoveGuard(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "fixed-clock-roadmap.db")
	s, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = s.Close() }()

	fixed := time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)
	s.nowFunc = func() time.Time { return fixed }

	if _, err := s.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:        "fixed-clock",
		Title:       "Fixed Clock Roadmap",
		ChannelType: domain.ChannelTypeRoadmap,
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}

	strPtr := func(v string) *string { return &v }
	requireInvalid := func(label string, err error) {
		t.Helper()
		de, ok := domain.AsError(err)
		if !ok || de.Code != domain.ErrInvalidArgument {
			t.Fatalf("%s: expected ErrInvalidArgument, got %v", label, err)
		}
	}

	items, err := s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "add", Phase: strPtr("P1"), Title: strPtr("Repeated click item")},
	})
	if err != nil || len(items) != 1 {
		t.Fatalf("add item: items=%+v err=%v", items, err)
	}
	id := items[0].ID

	// 1. Complete #1 at fixed time T -> undo -> complete #2 at same fixed time T => T+1ns.
	items, err = s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: id, Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil || items[0].CompletedAt == nil {
		t.Fatalf("complete #1: items=%+v err=%v", items, err)
	}
	ts1 := items[0].CompletedAt.UTC()
	if !ts1.Equal(fixed) {
		t.Fatalf("expected ts1=%v, got %v", fixed, ts1)
	}

	if _, err := s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "undo", ID: id, ExpectedCompletedAt: strPtr(formatTime(ts1))},
	}); err != nil {
		t.Fatalf("undo #1: %v", err)
	}

	items, err = s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: id, Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil || items[0].CompletedAt == nil {
		t.Fatalf("complete #2: items=%+v err=%v", items, err)
	}
	ts2 := items[0].CompletedAt.UTC()
	if !ts2.Equal(fixed.Add(time.Nanosecond)) {
		t.Fatalf("expected ts2=fixed+1ns (%v), got %v", fixed.Add(time.Nanosecond), ts2)
	}

	// Replaying the stale undo token from completion #1 must be rejected and keep #2 archived.
	_, err = s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "undo", ID: id, ExpectedCompletedAt: strPtr(formatTime(ts1))},
	})
	requireInvalid("stale undo replay from completion #1", err)

	// Fresh undo with ts2 while clock is still frozen at T (elapsed = -1ns) must succeed.
	items, err = s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "undo", ID: id, ExpectedCompletedAt: strPtr(formatTime(ts2))},
	})
	if err != nil || items[0].Status != domain.RoadmapPending {
		t.Fatalf("valid undo #2 under -1ns skew: items=%+v err=%v", items, err)
	}

	// Complete #3 at same frozen clock T => T+2ns; expired after +6s.
	items, err = s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: id, Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil || items[0].CompletedAt == nil || !items[0].CompletedAt.UTC().Equal(fixed.Add(2*time.Nanosecond)) {
		t.Fatalf("expected ts3=fixed+2ns, got %+v err=%v", items, err)
	}
	ts3 := items[0].CompletedAt.UTC()

	// Archived remove must fail while archived; works after reopen.
	_, err = s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "remove", ID: id},
	})
	requireInvalid("remove archived item directly", err)

	fixed = fixed.Add(6 * time.Second)
	_, err = s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "undo", ID: id, ExpectedCompletedAt: strPtr(formatTime(ts3))},
	})
	requireInvalid("expired undo after advancing frozen clock 6s", err)

	if _, err := s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "reopen", ID: id, Status: strPtr(domain.RoadmapPending)},
	}); err != nil {
		t.Fatalf("reopen before remove: %v", err)
	}
	items, err = s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "remove", ID: id},
	})
	if err != nil || len(items) != 0 {
		t.Fatalf("remove after reopen: items=%+v err=%v", items, err)
	}

	// 2. Adding directly with status=done initializes last_completion_stamp across reopen -> done.
	items, err = s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "add", Phase: strPtr("P2"), Title: strPtr("Born done"), Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil || items[0].CompletedAt == nil {
		t.Fatalf("add done: items=%+v err=%v", items, err)
	}
	bornID := items[0].ID
	bornTS := items[0].CompletedAt.UTC()
	if _, err := s.UpdateRoadmap(ctx, "fixed-clock", "Haku", "owner", []domain.RoadmapChange{
		{Op: "reopen", ID: bornID},
		{Op: "update", ID: bornID, Status: strPtr(domain.RoadmapDone)},
	}); err != nil {
		t.Fatalf("reopen + re-complete in same frozen batch: %v", err)
	}
	afterBatch, err := s.Roadmap(ctx, "fixed-clock")
	if err != nil || len(afterBatch) != 1 || afterBatch[0].CompletedAt == nil || !afterBatch[0].CompletedAt.UTC().Equal(bornTS.Add(time.Nanosecond)) {
		t.Fatalf("expected bornTS+1ns after reopen+done in frozen batch, got %+v err=%v", afterBatch, err)
	}
}

func TestRoadmapMigrationBackfillsLastCompletionStamp(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade-923e166.db")

	seed, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open seed store: %v", err)
	}
	if _, err := seed.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:        "mig-stamp",
		Title:       "Migrate Stamp",
		ChannelType: domain.ChannelTypeRoadmap,
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	_ = seed.Close()

	stamp := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	stampStr := formatTime(stamp)

	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	_, err = raw.ExecContext(ctx, `
		DROP TABLE roadmap_items;
		CREATE TABLE roadmap_items(
			id                  TEXT PRIMARY KEY,
			room_slug           TEXT NOT NULL REFERENCES rooms(slug) ON DELETE CASCADE,
			phase               TEXT NOT NULL DEFAULT '',
			title               TEXT NOT NULL,
			details             TEXT NOT NULL DEFAULT '',
			status              TEXT NOT NULL DEFAULT 'pending',
			position            INTEGER NOT NULL,
			updated_by          TEXT NOT NULL DEFAULT '',
			updated_at          TEXT NOT NULL,
			completed_at        TEXT NOT NULL DEFAULT '',
			archived_at         TEXT NOT NULL DEFAULT '',
			rework_count        INTEGER NOT NULL DEFAULT 0,
			completions_json    TEXT NOT NULL DEFAULT '[]',
			previous_status     TEXT NOT NULL DEFAULT '',
			completed_actor_key TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO roadmap_items(
			id, room_slug, phase, title, details, status, position, updated_by, updated_at,
			completed_at, archived_at, rework_count, completions_json, previous_status, completed_actor_key
		) VALUES (
			'rm_923', 'mig-stamp', 'Phase 1', 'Upgraded archived item', '', 'done', 1, 'Haku', ?,
			?, ?, 0, ?, 'in_progress', 'owner'
		);
	`, stampStr, stampStr, stampStr, `[{"completed_at":"`+stampStr+`","completed_by":"Haku"}]`)
	_ = raw.Close()
	if err != nil {
		t.Fatalf("seed 923e166 schema row: %v", err)
	}

	s, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen upgraded store: %v", err)
	}
	defer func() { _ = s.Close() }()
	s.nowFunc = func() time.Time { return stamp }

	strPtr := func(v string) *string { return &v }
	if _, err := s.UpdateRoadmap(ctx, "mig-stamp", "Haku", "owner", []domain.RoadmapChange{
		{Op: "undo", ID: "rm_923", ExpectedCompletedAt: strPtr(stampStr)},
	}); err != nil {
		t.Fatalf("undo pre-upgrade completion: %v", err)
	}

	items, err := s.UpdateRoadmap(ctx, "mig-stamp", "Haku", "owner", []domain.RoadmapChange{
		{Op: "update", ID: "rm_923", Status: strPtr(domain.RoadmapDone)},
	})
	if err != nil || items[0].CompletedAt == nil || !items[0].CompletedAt.UTC().Equal(stamp.Add(time.Nanosecond)) {
		t.Fatalf("expected post-upgrade completion bumped to stamp+1ns, got %+v err=%v", items, err)
	}

	if _, err := s.UpdateRoadmap(ctx, "mig-stamp", "Haku", "owner", []domain.RoadmapChange{
		{Op: "undo", ID: "rm_923", ExpectedCompletedAt: strPtr(stampStr)},
	}); err == nil {
		t.Fatal("expected stale pre-upgrade undo token to be rejected")
	}
}
