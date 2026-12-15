package store_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/store"
)

func TestRankingPreservesFullOrderAfterReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "priorities.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if st != nil {
			st.Close()
		}
	}()
	bot, err := st.JoinRoom(ctx, domain.JoinRoomInput{Room: "general", AgentName: "Planner", ClientType: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	input := domain.AskUserInput{
		Room:     "general",
		MemberID: bot.Member.MemberID,
		Kind:     domain.QuestionKindRanking,
		Questions: []domain.QuestionItemInput{{
			Prompt: "Order tasks",
			Options: []domain.QuestionOption{
				{ID: "a", Label: "Build"},
				{ID: "b", Label: "Review"},
				{ID: "c", Label: "Test"},
			},
		}},
	}
	q, msg, _, _, err := st.CreateQuestion(ctx, input)
	if err != nil || q.Kind != domain.QuestionKindRanking || !strings.Contains(msg.Content, "highest priority first") {
		t.Fatalf("create ranking question failed: kind=%q msg=%q err=%v", q.Kind, msg.Content, err)
	}
	submit := func(ids []string) (domain.Question, domain.Message, error) {
		ans, _, reply, _, _, err := st.AnswerQuestion(ctx, domain.AnswerQuestionInput{
			QuestionID: q.ID,
			Answers: []domain.QuestionItemAnswer{{
				QuestionID:        q.Items[0].ID,
				SelectedOptionIDs: ids,
				SelectedLabels:    []string{"untrusted"},
			}},
			Note: "Keep this order",
		})
		return ans, reply, err
	}
	for _, bad := range [][]string{
		nil,
		{"a", "a", "b"},
		{"a", "b"},
		{"a", "b", "x"},
		{"a", "b", "c", "c"},
		{"a", "b", "c", ""},
	} {
		if _, _, err = submit(bad); err == nil {
			t.Errorf("accepted invalid ranking %v", bad)
		}
	}
	ids := []string{"c", "a", "b"}
	ans, reply, err := submit(ids)
	if err != nil || ans.Status != domain.QuestionAnswered || !strings.Contains(reply.Content, "**1. Test**") || !strings.Contains(reply.Content, "**3. Review**") {
		t.Fatalf("valid ranking submit failed: status=%q reply=%q err=%v", ans.Status, reply.Content, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = nil
	st, err = store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := st.GetQuestion(ctx, q.ID)
	if err != nil ||
		saved.Kind != domain.QuestionKindRanking ||
		saved.AnswerNote != "Keep this order" ||
		len(saved.Responses) != 1 ||
		len(saved.Answers) != 1 ||
		!slices.Equal(saved.Answers[0].SelectedOptionIDs, ids) ||
		!slices.Equal(saved.Responses[0].Answers[0].SelectedLabels, []string{"Test", "Build", "Review"}) {
		t.Fatalf("ranking lost on reload: %+v err=%v", saved, err)
	}
}
