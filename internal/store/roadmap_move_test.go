package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/agent-chat/agent-chat/internal/domain"
)

func strPtrTest(v string) *string { return &v }
func intPtrTest(v int) *int       { return &v }

func itemOrderSummary(items []domain.RoadmapItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Phase+":"+it.Title)
	}
	return out
}

func findRoadmapItemByTitle(t *testing.T, items []domain.RoadmapItem, title string) domain.RoadmapItem {
	t.Helper()
	for _, it := range items {
		if it.Title == title {
			return it
		}
	}
	t.Fatalf("roadmap item %q not found in %+v", title, items)
	return domain.RoadmapItem{}
}

func TestRoadmapMoveOrderingPersistenceAndMetadata(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "roadmap-move.db")
	s, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	s.nowFunc = func() time.Time { return now }

	if _, err := s.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:        "plan",
		Title:       "Plan",
		ChannelType: domain.ChannelTypeRoadmap,
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}

	items, err := s.UpdateRoadmap(ctx, "plan", "Haku", "owner", []domain.RoadmapChange{
		{Op: "add", Phase: strPtrTest("Phase 1"), Title: strPtrTest("A1")},
		{Op: "add", Phase: strPtrTest("Phase 2"), Title: strPtrTest("B1")},
		{Op: "add", Phase: strPtrTest("Phase 1"), Title: strPtrTest("DoneMid"), Status: strPtrTest(domain.RoadmapDone)},
		{Op: "add", Phase: strPtrTest("Phase 1"), Title: strPtrTest("A2")},
		{Op: "add", Phase: strPtrTest("Phase 2"), Title: strPtrTest("B2")},
	})
	if err != nil {
		t.Fatalf("seed items: %v", err)
	}

	a1 := findRoadmapItemByTitle(t, items, "A1")
	a2 := findRoadmapItemByTitle(t, items, "A2")
	b1 := findRoadmapItemByTitle(t, items, "B1")
	b2 := findRoadmapItemByTitle(t, items, "B2")
	doneMid := findRoadmapItemByTitle(t, items, "DoneMid")
	if doneMid.Position != 3 {
		t.Fatalf("expected DoneMid at position 3, got %d", doneMid.Position)
	}

	// Interleaved positions [A1(1), B1(2), DoneMid(3), A2(4), B2(5)] flatten active items visually to
	// [Phase 1: A1, A2; Phase 2: B1, B2] while reusing active slots [1, 2, 4, 5].
	// Moving A2 before A1 must preserve Phase 1 grouping, keep DoneMid at position 3, and leave sibling timestamps untouched.
	now = now.Add(time.Minute)
	items, err = s.UpdateRoadmap(ctx, "plan", "Mover", "mover", []domain.RoadmapChange{
		{
			Op:                "move",
			ID:                a2.ID,
			BeforeID:          strPtrTest(a1.ID),
			ExpectedUpdatedAt: strPtrTest(formatTime(a2.UpdatedAt)),
			ExpectedOrder:     []string{a1.ID, b1.ID, a2.ID, b2.ID},
		},
	})
	if err != nil {
		t.Fatalf("move A2 before A1: %v", err)
	}
	want := []string{"Phase 1:A2", "Phase 1:A1", "Phase 1:DoneMid", "Phase 2:B1", "Phase 2:B2"}
	if got := itemOrderSummary(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("after A2 before A1: got %v, want %v", got, want)
	}
	if !findRoadmapItemByTitle(t, items, "A1").UpdatedAt.Equal(a1.UpdatedAt) {
		t.Fatalf("untouched sibling A1 updated_at changed")
	}
	if findRoadmapItemByTitle(t, items, "A1").UpdatedBy != "Haku" {
		t.Fatalf("untouched sibling A1 updated_by changed")
	}
	gotDone := findRoadmapItemByTitle(t, items, "DoneMid")
	if gotDone.Position != 3 || !gotDone.UpdatedAt.Equal(doneMid.UpdatedAt) || gotDone.UpdatedBy != doneMid.UpdatedBy {
		t.Fatalf("archived item DoneMid mutated: got %+v, want pos=3 updated_at=%v updated_by=%s", gotDone, doneMid.UpdatedAt, doneMid.UpdatedBy)
	}
	if !findRoadmapItemByTitle(t, items, "A2").UpdatedAt.Equal(now) {
		t.Fatalf("moved item A2 updated_at not updated")
	}

	// Cross-phase move using explicit phase + before_id.
	a2 = findRoadmapItemByTitle(t, items, "A2")
	now = now.Add(time.Minute)
	items, err = s.UpdateRoadmap(ctx, "plan", "Mover", "mover", []domain.RoadmapChange{
		{Op: "move", ID: b2.ID, Phase: strPtrTest("Phase 1"), BeforeID: strPtrTest(a1.ID)},
	})
	if err != nil {
		t.Fatalf("move B2 into Phase 1 before A1: %v", err)
	}
	want = []string{"Phase 1:A2", "Phase 1:B2", "Phase 1:DoneMid", "Phase 1:A1", "Phase 2:B1"}
	if got := itemOrderSummary(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("after B2 cross-phase before A1: got %v, want %v", got, want)
	}
	if pos := findRoadmapItemByTitle(t, items, "DoneMid").Position; pos != 3 {
		t.Fatalf("DoneMid moved from position 3 to %d", pos)
	}

	// Cross-phase move using after_id without explicit phase inherits anchor phase.
	now = now.Add(time.Minute)
	items, err = s.UpdateRoadmap(ctx, "plan", "Mover", "mover", []domain.RoadmapChange{
		{Op: "move", ID: a2.ID, AfterID: strPtrTest(b1.ID)},
	})
	if err != nil {
		t.Fatalf("move A2 after B1: %v", err)
	}
	want = []string{"Phase 1:B2", "Phase 1:A1", "Phase 1:DoneMid", "Phase 2:B1", "Phase 2:A2"}
	if got := itemOrderSummary(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("after A2 after B1: got %v, want %v", got, want)
	}

	// Position move (1-based) clamps cleanly and keeps existing phase when omitted.
	now = now.Add(time.Minute)
	items, err = s.UpdateRoadmap(ctx, "plan", "Mover", "mover", []domain.RoadmapChange{
		{Op: "move", ID: a1.ID, Position: intPtrTest(1)},
	})
	if err != nil {
		t.Fatalf("move A1 to position 1: %v", err)
	}
	want = []string{"Phase 1:A1", "Phase 1:B2", "Phase 1:DoneMid", "Phase 2:B1", "Phase 2:A2"}
	if got := itemOrderSummary(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("after A1 to position 1: got %v, want %v", got, want)
	}

	// Phase-only move appends to the end of the target phase (or end if new phase).
	now = now.Add(time.Minute)
	items, err = s.UpdateRoadmap(ctx, "plan", "Mover", "mover", []domain.RoadmapChange{
		{Op: "move", ID: b1.ID, Phase: strPtrTest("Phase 3")},
	})
	if err != nil {
		t.Fatalf("move B1 to Phase 3: %v", err)
	}
	want = []string{"Phase 1:A1", "Phase 1:B2", "Phase 1:DoneMid", "Phase 2:A2", "Phase 3:B1"}
	if got := itemOrderSummary(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("after B1 to Phase 3: got %v, want %v", got, want)
	}

	// before_id: "" moves to the end of target phase (including empty-string General phase).
	now = now.Add(time.Minute)
	items, err = s.UpdateRoadmap(ctx, "plan", "Mover", "mover", []domain.RoadmapChange{
		{Op: "move", ID: a1.ID, Phase: strPtrTest(""), BeforeID: strPtrTest("")},
	})
	if err != nil {
		t.Fatalf("move A1 to General end via before_id empty: %v", err)
	}
	want = []string{"Phase 1:B2", "Phase 2:A2", "Phase 1:DoneMid", "Phase 3:B1", ":A1"}
	if got := itemOrderSummary(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("after A1 to General end: got %v, want %v", got, want)
	}
	if pos := findRoadmapItemByTitle(t, items, "DoneMid").Position; pos != 3 {
		t.Fatalf("DoneMid moved from position 3 to %d", pos)
	}

	// Sole-item phase move to before_id: "" is a no-op and does not jump past later phases.
	a2Before := findRoadmapItemByTitle(t, items, "A2")
	now = now.Add(time.Minute)
	items, err = s.UpdateRoadmap(ctx, "plan", "Other", "other", []domain.RoadmapChange{
		{Op: "move", ID: a2Before.ID, Phase: strPtrTest("Phase 2"), BeforeID: strPtrTest("")},
	})
	if err != nil {
		t.Fatalf("sole-item before_id empty no-op failed: %v", err)
	}
	if got := itemOrderSummary(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("sole-item no-op changed order: got %v, want %v", got, want)
	}
	if !findRoadmapItemByTitle(t, items, "A2").UpdatedAt.Equal(a2Before.UpdatedAt) {
		t.Fatalf("sole-item no-op unexpectedly updated updated_at")
	}

	// Cross-phase before_id: "" appends to the end of an existing phase.
	now = now.Add(time.Minute)
	items, err = s.UpdateRoadmap(ctx, "plan", "Mover", "mover", []domain.RoadmapChange{
		{Op: "move", ID: b1.ID, Phase: strPtrTest(""), BeforeID: strPtrTest("")},
	})
	if err != nil {
		t.Fatalf("move B1 to end of General: %v", err)
	}
	want = []string{"Phase 1:B2", "Phase 2:A2", "Phase 1:DoneMid", ":A1", ":B1"}
	if got := itemOrderSummary(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("after B1 to end of General: got %v, want %v", got, want)
	}

	// No-op move does not bump updated_at.
	b1Before := findRoadmapItemByTitle(t, items, "B1")
	now = now.Add(time.Minute)
	items, err = s.UpdateRoadmap(ctx, "plan", "Other", "other", []domain.RoadmapChange{
		{Op: "move", ID: b1Before.ID, Phase: strPtrTest("")},
	})
	if err != nil {
		t.Fatalf("no-op move failed: %v", err)
	}
	if !findRoadmapItemByTitle(t, items, "B1").UpdatedAt.Equal(b1Before.UpdatedAt) {
		t.Fatalf("no-op move unexpectedly updated updated_at")
	}

	// Legacy duplicate/non-positive active positions still avoid colliding with archived position.
	if _, err := s.writer.ExecContext(ctx, `UPDATE roadmap_items SET position = 0 WHERE id = ?`, b2.ID); err != nil {
		t.Fatalf("corrupt active position: %v", err)
	}
	if _, err := s.writer.ExecContext(ctx, `UPDATE roadmap_items SET position = 0 WHERE id = ?`, a2.ID); err != nil {
		t.Fatalf("corrupt second active position: %v", err)
	}
	items, err = s.UpdateRoadmap(ctx, "plan", "Mover", "mover", []domain.RoadmapChange{
		{Op: "move", ID: a2.ID, BeforeID: strPtrTest(b2.ID)},
	})
	if err != nil {
		t.Fatalf("legacy position fallback move failed: %v", err)
	}
	gotDone = findRoadmapItemByTitle(t, items, "DoneMid")
	if gotDone.Position != 3 {
		t.Fatalf("legacy fallback altered archived DoneMid position to %d", gotDone.Position)
	}
	want = []string{"Phase 1:A2", "Phase 1:B2", "Phase 1:DoneMid", ":A1", ":B1"}
	if got := itemOrderSummary(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("after legacy fallback move: got %v, want %v", got, want)
	}

	// Order persists across DB close and reopen.
	if err := s.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	s2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer func() { _ = s2.Close() }()
	reloaded, err := s2.Roadmap(ctx, "plan")
	if err != nil {
		t.Fatalf("reload roadmap: %v", err)
	}
	if got := itemOrderSummary(reloaded); !reflect.DeepEqual(got, want) {
		t.Fatalf("after reopen: got %v, want %v", got, want)
	}
	if pos := findRoadmapItemByTitle(t, reloaded, "DoneMid").Position; pos != 3 {
		t.Fatalf("after reopen DoneMid position = %d, want 3", pos)
	}
}

func TestRoadmapMoveValidationAndConflictGuards(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "roadmap-move-err.db")
	s, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = s.Close() }()

	if _, err := s.CreateRoom(ctx, domain.CreateRoomInput{
		Slug:        "guard",
		Title:       "Guard",
		ChannelType: domain.ChannelTypeRoadmap,
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}

	items, err := s.UpdateRoadmap(ctx, "guard", "Haku", "owner", []domain.RoadmapChange{
		{Op: "add", Phase: strPtrTest("P1"), Title: strPtrTest("One")},
		{Op: "add", Phase: strPtrTest("P1"), Title: strPtrTest("Two")},
		{Op: "add", Phase: strPtrTest("P2"), Title: strPtrTest("Three")},
		{Op: "add", Phase: strPtrTest("P1"), Title: strPtrTest("Archived"), Status: strPtrTest(domain.RoadmapDone)},
	})
	if err != nil {
		t.Fatalf("seed items: %v", err)
	}
	one := findRoadmapItemByTitle(t, items, "One")
	two := findRoadmapItemByTitle(t, items, "Two")
	three := findRoadmapItemByTitle(t, items, "Three")
	arch := findRoadmapItemByTitle(t, items, "Archived")

	expectCode := func(label string, err error, code domain.ErrorCode) {
		t.Helper()
		de, ok := domain.AsError(err)
		if !ok || de.Code != code {
			t.Fatalf("%s: expected %s, got %v", label, code, err)
		}
	}

	cases := []struct {
		label  string
		change domain.RoadmapChange
		code   domain.ErrorCode
	}{
		{"archived source", domain.RoadmapChange{Op: "move", ID: arch.ID, BeforeID: strPtrTest(one.ID)}, domain.ErrInvalidArgument},
		{"archived anchor", domain.RoadmapChange{Op: "move", ID: one.ID, BeforeID: strPtrTest(arch.ID)}, domain.ErrInvalidArgument},
		{"self anchor before", domain.RoadmapChange{Op: "move", ID: one.ID, BeforeID: strPtrTest(one.ID)}, domain.ErrInvalidArgument},
		{"self anchor after", domain.RoadmapChange{Op: "move", ID: one.ID, AfterID: strPtrTest(one.ID)}, domain.ErrInvalidArgument},
		{"multiple selectors", domain.RoadmapChange{Op: "move", ID: one.ID, BeforeID: strPtrTest(two.ID), Position: intPtrTest(1)}, domain.ErrInvalidArgument},
		{"empty before_id with position", domain.RoadmapChange{Op: "move", ID: one.ID, BeforeID: strPtrTest(""), Position: intPtrTest(1)}, domain.ErrInvalidArgument},
		{"mismatched phase with before_id", domain.RoadmapChange{Op: "move", ID: one.ID, Phase: strPtrTest("P1"), BeforeID: strPtrTest(three.ID)}, domain.ErrInvalidArgument},
		{"mismatched phase with after_id", domain.RoadmapChange{Op: "move", ID: one.ID, Phase: strPtrTest("P1"), AfterID: strPtrTest(three.ID)}, domain.ErrInvalidArgument},
		{"no selector or phase", domain.RoadmapChange{Op: "move", ID: one.ID}, domain.ErrInvalidArgument},
		{"position zero", domain.RoadmapChange{Op: "move", ID: one.ID, Position: intPtrTest(0)}, domain.ErrInvalidArgument},
		{"title rejected on move", domain.RoadmapChange{Op: "move", ID: one.ID, Phase: strPtrTest("P2"), Title: strPtrTest("Nope")}, domain.ErrInvalidArgument},
		{"status rejected on move", domain.RoadmapChange{Op: "move", ID: one.ID, Phase: strPtrTest("P2"), Status: strPtrTest(domain.RoadmapInProgress)}, domain.ErrInvalidArgument},
		{"move selector rejected on update", domain.RoadmapChange{Op: "update", ID: one.ID, BeforeID: strPtrTest(two.ID)}, domain.ErrInvalidArgument},
		{"expected_order rejected on update", domain.RoadmapChange{Op: "update", ID: one.ID, ExpectedOrder: []string{one.ID, two.ID, three.ID}}, domain.ErrInvalidArgument},
		{"stale expected_updated_at", domain.RoadmapChange{Op: "move", ID: one.ID, AfterID: strPtrTest(two.ID), ExpectedUpdatedAt: strPtrTest(formatTime(one.UpdatedAt.Add(-time.Hour)))}, domain.ErrConflict},
		{"stale expected_order swap", domain.RoadmapChange{Op: "move", ID: three.ID, Phase: strPtrTest("P1"), BeforeID: strPtrTest(""), ExpectedUpdatedAt: strPtrTest(formatTime(three.UpdatedAt)), ExpectedOrder: []string{two.ID, one.ID, three.ID}}, domain.ErrConflict},
		{"empty expected_order", domain.RoadmapChange{Op: "move", ID: one.ID, BeforeID: strPtrTest(""), ExpectedOrder: []string{}}, domain.ErrConflict},
		{"expected_order including archived", domain.RoadmapChange{Op: "move", ID: one.ID, BeforeID: strPtrTest(""), ExpectedOrder: []string{one.ID, two.ID, three.ID, arch.ID}}, domain.ErrConflict},
		{"invalid expected_updated_at", domain.RoadmapChange{Op: "move", ID: one.ID, AfterID: strPtrTest(two.ID), ExpectedUpdatedAt: strPtrTest("not-a-timestamp")}, domain.ErrInvalidArgument},
	}

	for _, tc := range cases {
		_, err := s.UpdateRoadmap(ctx, "guard", "Haku", "owner", []domain.RoadmapChange{tc.change})
		expectCode(tc.label, err, tc.code)
	}
}
