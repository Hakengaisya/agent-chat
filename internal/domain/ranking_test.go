package domain

import (
	"strings"
	"testing"
)

func TestRankingOptionsAndMixedCards(t *testing.T) {
	trueVal := true
	item := QuestionItemInput{
		Kind:    QuestionKindRanking,
		Prompt:  "Order work",
		Options: []QuestionOption{{Label: "A"}, {Label: "B"}},
	}
	for _, bad := range []QuestionItemInput{
		{Prompt: "Empty"},
		{Prompt: "One", Options: item.Options[:1]},
		{Prompt: "Duplicate", Options: []QuestionOption{{ID: "a", Label: "A"}, {ID: "a", Label: "B"}}},
		{Prompt: "Other", Options: item.Options, AllowCustom: &trueVal},
		{Prompt: "Multi", Options: item.Options, MultiSelect: true},
		{Prompt: "Approval", Kind: QuestionKindApproval},
	} {
		if _, _, _, _, err := ValidateQuestionSpec("", "", QuestionKindRanking, []QuestionItemInput{bad}); err == nil {
			t.Fatalf("accepted invalid ranking item: %s", bad.Prompt)
		}
	}
	if _, _, _, _, err := ValidateQuestionSpec("", "", QuestionKindApproval, []QuestionItemInput{item}); err == nil {
		t.Fatal("accepted ranking item inside approval card")
	}

	title, _, kind, items, err := ValidateQuestionSpec("", "", "", []QuestionItemInput{item, {Prompt: "Why?"}})
	if err != nil || kind != QuestionKindChoice || items[0].Kind != QuestionKindRanking || items[0].AllowCustom || items[0].MultiSelect || items[1].Kind != QuestionKindOpen {
		t.Fatalf("unexpected mixed card result: kind=%q items=%+v err=%v", kind, items, err)
	}
	answer := QuestionItemAnswer{QuestionID: "q1", SelectedOptionIDs: []string{"opt_2", "opt_1"}}
	other := QuestionItemAnswer{QuestionID: "q2", CustomText: "An explanation"}
	normalized, _, err := ValidateQuestionAnswers(items, []QuestionItemAnswer{answer, other}, "")
	if err != nil {
		t.Fatalf("valid mixed ranking answer failed: %v", err)
	}
	if _, _, err := ValidateQuestionAnswers(items, []QuestionItemAnswer{answer, answer, other}, ""); err == nil {
		t.Fatal("accepted duplicate ranking answer")
	}
	answer.CustomText = "Replace priorities"
	if _, _, err := ValidateQuestionAnswers(items, []QuestionItemAnswer{answer, other}, ""); err == nil {
		t.Fatal("accepted custom text on ranking item")
	}

	_, _, rankKind, rankItems, err := ValidateQuestionSpec("Priorities", "", QuestionKindRanking, []QuestionItemInput{item})
	if err != nil || rankKind != QuestionKindRanking {
		t.Fatalf("ranking-only card failed: kind=%q err=%v", rankKind, err)
	}
	askMD := FormatQuestionMarkdown("Owner", title, "", rankItems)
	if !strings.Contains(askMD, "**[Priority order] ") || !strings.Contains(askMD, "highest priority first") {
		t.Fatalf("unexpected ranking question markdown:\n%s", askMD)
	}
	ansMD := FormatQuestionAnswerMarkdown("Planner", title, rankItems, normalized[:1], "")
	if !strings.Contains(ansMD, "**[Priority order] ") || !strings.Contains(ansMD, "**1. B**") || !strings.Contains(ansMD, "**2. A**") {
		t.Fatalf("unexpected ranking answer markdown:\n%s", ansMD)
	}
}
