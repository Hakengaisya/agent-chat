package store_test

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/store"
)

func createDirLink(t *testing.T, linkPath, targetDir string) string {
	t.Helper()
	if err := os.Symlink(targetDir, linkPath); err == nil {
		return "symlink"
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir)
		if out, err := cmd.CombinedOutput(); err == nil {
			return "junction"
		} else {
			t.Skipf("unable to create symlink or junction: %v (%s)", err, strings.TrimSpace(string(out)))
		}
	}
	t.Skip("unable to create directory symlink in this environment")
	return ""
}

func swapASCIIPathCase(p string) string {
	if p == "" {
		return p
	}
	// Flip casing of the final directory component only to preserve drive/prefix semantics cleanly.
	dir := filepath.Dir(p)
	base := filepath.Base(p)
	if strings.ToLower(base) == base {
		return filepath.Join(dir, strings.ToUpper(base))
	}
	return filepath.Join(dir, strings.ToLower(base))
}

func TestDeleteRoomRejectsGeneralAndMissing(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	err := s.DeleteRoom(ctx, "general")
	de, ok := domain.AsError(err)
	if !ok || de.Code != domain.ErrInvalidArgument {
		t.Fatalf("expected ErrInvalidArgument for #general, got %v", err)
	}

	err = s.DeleteRoom(ctx, "#General")
	de, ok = domain.AsError(err)
	if !ok || de.Code != domain.ErrInvalidArgument {
		t.Fatalf("expected ErrInvalidArgument for #General, got %v", err)
	}

	err = s.DeleteRoom(ctx, "does-not-exist")
	de, ok = domain.AsError(err)
	if !ok || de.Code != domain.ErrRoomNotFound {
		t.Fatalf("expected ErrRoomNotFound for missing room, got %v", err)
	}
}

func TestDeleteRoomCascadesAndRemovesOnlyRegisteredAttachments(t *testing.T) {
	ctx := context.Background()
	s, dbPath := openTestStore(t)

	if _, err := s.CreateRoom(ctx, domain.CreateRoomInput{Slug: "temp-room", Title: "Temp"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	joined, err := s.JoinRoom(ctx, domain.JoinRoomInput{Room: "temp-room", AgentName: "BotA"})
	if err != nil {
		t.Fatalf("join room: %v", err)
	}
	att, err := s.SaveAttachment(ctx, "temp-room", "spec.txt", "text/plain", strings.NewReader("spec body"))
	if err != nil {
		t.Fatalf("save attachment: %v", err)
	}
	if _, _, _, err := s.PostMessage(ctx, domain.PostMessageInput{
		Room:          "temp-room",
		MemberID:      joined.Member.MemberID,
		Content:       "with attachment",
		AttachmentIDs: []string{att.ID},
	}); err != nil {
		t.Fatalf("post message: %v", err)
	}
	if _, _, _, _, err := s.CreateQuestion(ctx, domain.AskUserInput{
		Room:     "temp-room",
		MemberID: joined.Member.MemberID,
		Title:    "Confirm",
		Questions: []domain.QuestionItemInput{
			{
				Prompt:  "Proceed?",
				Options: []domain.QuestionOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}},
			},
		},
	}); err != nil {
		t.Fatalf("create question: %v", err)
	}

	// Place an unrelated file inside the room's attachment dir and another file outside.
	roomDir := filepath.Join(s.AttachmentsDir(), "temp-room")
	unrelatedInRoom := filepath.Join(roomDir, "keep-me.txt")
	if err := os.WriteFile(unrelatedInRoom, []byte("keep"), 0o644); err != nil {
		t.Fatalf("write unrelated file: %v", err)
	}
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	// Register a bogus attachment row pointing outside roomDir; DeleteRoom must not delete outsideFile.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO attachments (id, room_slug, name, content_type, size, kind, local_path, created_at)
		VALUES ('att_escape', 'temp-room', 'outside.txt', 'text/plain', 7, 'file', ?, '2026-12-14T00:00:00Z')
	`, outsideFile); err != nil {
		t.Fatalf("insert escape attachment row: %v", err)
	}

	if err := s.DeleteRoom(ctx, "temp-room"); err != nil {
		t.Fatalf("delete room: %v", err)
	}

	// Verify DB rows cascaded cleanly.
	for _, table := range []string{"rooms", "members", "messages", "questions", "attachments"} {
		col := "room_slug"
		if table == "rooms" {
			col = "slug"
		}
		var count int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE "+col+" = 'temp-room'").Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("expected 0 remaining rows in %s, got %d", table, count)
		}
	}

	// Registered file removed; unrelated file in roomDir, roomDir itself, and outsideFile preserved.
	if _, err := os.Stat(att.LocalPath); !os.IsNotExist(err) {
		t.Fatalf("expected registered attachment %s to be deleted, stat err=%v", att.LocalPath, err)
	}
	if _, err := os.Stat(unrelatedInRoom); err != nil {
		t.Fatalf("expected unrelated file %s to be preserved, stat err=%v", unrelatedInRoom, err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("expected outside file %s to be preserved, stat err=%v", outsideFile, err)
	}

	// Create and delete a room with only registered attachments: roomDir should be removed once empty.
	if _, err := s.CreateRoom(ctx, domain.CreateRoomInput{Slug: "clean-room", Title: "Clean"}); err != nil {
		t.Fatalf("create clean-room: %v", err)
	}
	att2, err := s.SaveAttachment(ctx, "clean-room", "only.txt", "text/plain", strings.NewReader("only"))
	if err != nil {
		t.Fatalf("save clean-room attachment: %v", err)
	}
	if err := s.DeleteRoom(ctx, "clean-room"); err != nil {
		t.Fatalf("delete clean-room: %v", err)
	}
	if _, err := os.Stat(att2.LocalPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted, stat err=%v", att2.LocalPath, err)
	}
	if _, err := os.Stat(filepath.Dir(att2.LocalPath)); !os.IsNotExist(err) {
		t.Fatalf("expected empty roomDir %s to be removed, stat err=%v", filepath.Dir(att2.LocalPath), err)
	}
}

func TestDeleteRoomRejectsSymlinkOrJunctionRoomDir(t *testing.T) {
	ctx := context.Background()
	s, dbPath := openTestStore(t)

	// External directory target.
	externalDir := t.TempDir()
	externalFile := filepath.Join(externalDir, "secret.txt")
	if err := os.WriteFile(externalFile, []byte("do not wipe"), 0o644); err != nil {
		t.Fatalf("write external file: %v", err)
	}

	// Sibling room directory inside AttachmentsDir (tests intra-root redirection).
	generalDir := filepath.Join(s.AttachmentsDir(), "general")
	if err := os.MkdirAll(generalDir, 0o755); err != nil {
		t.Fatalf("mkdir general dir: %v", err)
	}
	generalFile := filepath.Join(generalDir, "general.txt")
	if err := os.WriteFile(generalFile, []byte("general data"), 0o644); err != nil {
		t.Fatalf("write general file: %v", err)
	}

	cases := []struct {
		slug      string
		targetDir string
		target    string
	}{
		{slug: "link-outside", targetDir: externalDir, target: externalFile},
		{slug: "link-general", targetDir: generalDir, target: generalFile},
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()

	for _, tc := range cases {
		t.Run(tc.slug, func(t *testing.T) {
			if _, err := s.CreateRoom(ctx, domain.CreateRoomInput{Slug: tc.slug, Title: tc.slug}); err != nil {
				t.Fatalf("create room: %v", err)
			}
			if err := os.MkdirAll(s.AttachmentsDir(), 0o755); err != nil {
				t.Fatalf("mkdir attachments dir: %v", err)
			}
			linkPath := filepath.Join(s.AttachmentsDir(), tc.slug)
			kind := createDirLink(t, linkPath, tc.targetDir)
			t.Cleanup(func() {
				_ = os.Remove(linkPath)
			})

			// Register the target file via the symlink/junction path.
			viaLink := filepath.Join(linkPath, filepath.Base(tc.target))
			if _, err := db.ExecContext(ctx, `
				INSERT INTO attachments (id, room_slug, name, content_type, size, kind, local_path, created_at)
				VALUES (?, ?, ?, 'text/plain', 1, 'file', ?, '2026-12-14T00:00:00Z')
			`, "att_"+tc.slug, tc.slug, filepath.Base(tc.target), viaLink); err != nil {
				t.Fatalf("insert attachment row: %v", err)
			}

			if err := s.DeleteRoom(ctx, tc.slug); err != nil {
				t.Fatalf("delete room (%s): %v", kind, err)
			}

			if _, err := os.Stat(tc.target); err != nil {
				t.Fatalf("expected target file %s to remain intact behind %s, err=%v", tc.target, kind, err)
			}
			if _, err := os.Lstat(linkPath); err != nil {
				t.Fatalf("expected %s %s to remain untouched, err=%v", kind, linkPath, err)
			}
		})
	}
}

func TestDeleteRoomHandlesAlternateCaseRootPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("case-insensitive root path test applies to Windows")
	}
	ctx := context.Background()
	parent := t.TempDir()
	realSub := filepath.Join(parent, "StoreData")
	if err := os.MkdirAll(realSub, 0o755); err != nil {
		t.Fatalf("mkdir store data: %v", err)
	}
	altSub := swapASCIIPathCase(realSub)
	dbPath := filepath.Join(altSub, "agentroom.db")

	s, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store with alternate case path: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})

	if _, err := s.CreateRoom(ctx, domain.CreateRoomInput{Slug: "case-room", Title: "Case"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	att, err := s.SaveAttachment(ctx, "case-room", "hello.txt", "text/plain", strings.NewReader("hello"))
	if err != nil {
		t.Fatalf("save attachment: %v", err)
	}

	// Mutate stored local_path to uppercase to simulate alternate-case records.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	upperPath := strings.ToUpper(att.LocalPath)
	if _, err := db.ExecContext(ctx, `UPDATE attachments SET local_path = ? WHERE id = ?`, upperPath, att.ID); err != nil {
		t.Fatalf("update local_path case: %v", err)
	}

	if err := s.DeleteRoom(ctx, "case-room"); err != nil {
		t.Fatalf("delete room: %v", err)
	}
	if _, err := os.Stat(att.LocalPath); !os.IsNotExist(err) {
		t.Fatalf("expected attachment %s to be deleted under alternate-case path, err=%v", att.LocalPath, err)
	}
	if _, err := os.Stat(filepath.Dir(att.LocalPath)); !os.IsNotExist(err) {
		t.Fatalf("expected empty roomDir %s to be removed, err=%v", filepath.Dir(att.LocalPath), err)
	}
}
