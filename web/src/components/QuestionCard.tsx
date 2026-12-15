import React, { useMemo, useState } from "react";
import {
  Ban,
  Check,
  CheckCheck,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  ClipboardList,
  Clock,
  ListOrdered,
  MessageSquareText,
  Send,
  Sparkles,
  X,
} from "lucide-react";
import {
  type Question,
  type QuestionItemAnswer,
  type QuestionOption,
  type QuestionOptionTone,
  type QuestionResponse,
} from "../types/domain";
import { isCompleteRanking } from "../ranking";
import { RankOptions, RankSummary } from "./RankOptions";

interface QuestionCardProps {
  question: Question;
  onSubmitAnswer: (
    questionId: string,
    answers: QuestionItemAnswer[],
    note: string,
  ) => Promise<void>;
  onCancelQuestion: (questionId: string) => Promise<void>;
}

export const QuestionCard: React.FC<QuestionCardProps> = React.memo(({
  question,
  onSubmitAnswer,
  onCancelQuestion,
}) => {
  const [selectedByQ, setSelectedByQ] = useState<Record<string, string[]>>(() =>
    Object.fromEntries(
      question.items
        .filter((item) => item.kind === "ranking")
        .map((item) => [item.id, item.options.map((o) => o.id)]),
    ),
  );
  const [customByQ, setCustomByQ] = useState<Record<string, string>>({});
  const [note, setNote] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [showDetails, setShowDetails] = useState(false);

  const isOpen = question.status === "open";
  const isAnswered = question.status === "answered";
  const isRankingCard =
    question.kind === "ranking" ||
    (question.items.length > 0 && question.items.every((it) => it.kind === "ranking"));
  const isApprovalCard =
    question.kind === "approval" ||
    (question.items.length > 0 && question.items.every((it) => it.kind === "approval"));
  const isOpenEndedCard =
    !isRankingCard &&
    !isApprovalCard &&
    (question.kind === "open" ||
      (question.items.length > 0 &&
        question.items.every((it) => it.kind === "open" || (it.kind !== "approval" && it.options.length === 0))));

  const renderToneIcon = (tone: QuestionOptionTone | undefined, size = 14) => {
    switch (tone) {
      case "approve":
        return <Check size={size} strokeWidth={2.7} />;
      case "reject":
        return <X size={size} strokeWidth={2.7} />;
      case "defer":
        return <Clock size={size - 1} strokeWidth={2.3} />;
      default:
        return <Check size={size - 2} strokeWidth={2.6} />;
    }
  };

  const unansweredCount = useMemo(() => {
    if (!isOpen) return 0;
    let missing = 0;
    for (const item of question.items) {
      const sel =
        selectedByQ[item.id] ??
        (item.kind === "ranking" ? item.options.map((o) => o.id) : []);
      if (item.kind === "ranking") {
        if (!isCompleteRanking(sel, item.options.map((o) => o.id))) {
          missing += 1;
        }
        continue;
      }
      const custom = (customByQ[item.id] ?? "").trim();
      if (sel.length === 0 && custom.length === 0) {
        missing += 1;
      }
    }
    return missing;
  }, [isOpen, question.items, selectedByQ, customByQ]);

  const toggleOption = (qId: string, optId: string, multi: boolean) => {
    if (!isOpen || submitting) return;
    setSelectedByQ((prev) => {
      const cur = prev[qId] ?? [];
      if (multi) {
        const exists = cur.includes(optId);
        return {
          ...prev,
          [qId]: exists ? cur.filter((id) => id !== optId) : [...cur, optId],
        };
      }
      if (cur.length === 1 && cur[0] === optId) {
        return { ...prev, [qId]: [] };
      }
      return { ...prev, [qId]: [optId] };
    });
  };

  const submitNow = async () => {
    if (!isOpen || submitting || unansweredCount > 0) return;
    const answers: QuestionItemAnswer[] = question.items.map((item) => ({
      question_id: item.id,
      selected_option_ids:
        selectedByQ[item.id] ??
        (item.kind === "ranking" ? item.options.map((o) => o.id) : []),
      custom_text: (customByQ[item.id] ?? "").trim() || undefined,
    }));
    setSubmitting(true);
    try {
      await onSubmitAnswer(question.id, answers, note.trim());
    } finally {
      setSubmitting(false);
    }
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    await submitNow();
  };

  const handleCancel = async () => {
    if (!isOpen || submitting) return;
    setSubmitting(true);
    try {
      await onCancelQuestion(question.id);
    } finally {
      setSubmitting(false);
    }
  };

  const answerByQID = useMemo(() => {
    const map = new Map<string, QuestionItemAnswer>();
    for (const ans of question.answers ?? []) {
      map.set(ans.question_id, ans);
    }
    return map;
  }, [question.answers]);

  const effectiveResponses: QuestionResponse[] = useMemo(() => {
    if (question.responses && question.responses.length > 0) {
      return question.responses;
    }
    if (isAnswered && question.answers && question.answers.length > 0) {
      return [
        {
          respondent: question.answered_by || "Owner",
          answers: question.answers,
          note: question.answer_note,
          answered_at: question.answered_at || question.created_at,
        },
      ];
    }
    return [];
  }, [
    question.responses,
    question.answers,
    question.answered_by,
    question.answer_note,
    question.answered_at,
    question.created_at,
    isAnswered,
  ]);

  const isMultiRespondent = effectiveResponses.length > 1;

  const talliesByItem = useMemo(() => {
    const map = new Map<string, { counts: Map<string, number>; customs: string[] }>();
    if (!isMultiRespondent) return map;
    for (const item of question.items) {
      map.set(item.id, { counts: new Map<string, number>(), customs: [] });
    }
    for (const resp of effectiveResponses) {
      for (const ans of resp.answers) {
        const entry = map.get(ans.question_id);
        if (!entry) continue;
        for (const optID of ans.selected_option_ids ?? []) {
          entry.counts.set(optID, (entry.counts.get(optID) ?? 0) + 1);
        }
        const cText = (ans.custom_text ?? "").trim();
        if (cText) {
          entry.customs.push(cText);
        }
      }
    }
    return map;
  }, [isMultiRespondent, question.items, effectiveResponses]);

  return (
    <div
      className={[
        "q-card",
        isOpen ? "q-card-open" : "",
        isAnswered ? "q-card-answered" : "",
        question.status === "cancelled" ? "q-card-cancelled" : "",
      ]
        .filter(Boolean)
        .join(" ")}
      data-question-id={question.id}
      data-question-status={question.status}
    >
      <div className="q-card-head">
        <div className="q-card-title-row">
          <span
            className={
              isApprovalCard
                ? "q-kind-badge approval"
                : isOpenEndedCard
                  ? "q-kind-badge open-ended"
                  : "q-kind-badge"
            }
          >
            {isRankingCard ? (
              <ListOrdered size={12} />
            ) : isApprovalCard ? (
              <CheckCheck size={12} />
            ) : isOpenEndedCard ? (
              <MessageSquareText size={12} />
            ) : (
              <ClipboardList size={12} />
            )}
            <span>
              {isRankingCard
                ? "排序问卷"
                : isApprovalCard
                  ? "审批确认"
                  : isOpenEndedCard
                    ? "开放问卷"
                    : "互动问卷"}
            </span>
          </span>
          <span className="q-card-title">{question.title}</span>
        </div>
        <div className="q-card-status">
          {isOpen && (
            <span className="q-status-pill open">
              <span className="q-pulse-dot" />
              <span>{isApprovalCard ? "待确认" : "待回答"}</span>
            </span>
          )}
          {isAnswered && (
            <span className="q-status-pill answered">
              <CheckCircle2 size={12} />
              <span>
                {isApprovalCard ? "已确认" : "已回答"}
                {question.answered_by ? ` · ${question.answered_by}` : ""}
              </span>
            </span>
          )}
          {question.status === "cancelled" && (
            <span className="q-status-pill cancelled">
              <Ban size={12} />
              <span>已忽略</span>
            </span>
          )}
        </div>
      </div>

      {question.description && (
        <div className="q-card-desc">{question.description}</div>
      )}

      {isOpen ? (
        <form className="q-form" onSubmit={(e) => void handleSubmit(e)}>
          {question.items.map((item, idx) => {
            const selected =
              selectedByQ[item.id] ??
              (item.kind === "ranking" ? item.options.map((o) => o.id) : []);
            const customVal = customByQ[item.id] ?? "";
            const isRankingItem = item.kind === "ranking";
            const isApprovalItem = item.kind === "approval" || isApprovalCard;
            const isOpenEndedItem =
              !isRankingItem && !isApprovalItem && (item.kind === "open" || item.options.length === 0);
            return (
              <div key={item.id} className="q-item">
                <div className="q-item-prompt">
                  <span className="q-item-num mono">{idx + 1}.</span>
                  <span>{item.prompt}</span>
                  <span className="q-mode-tag">
                    {isRankingItem
                      ? "高优先在前"
                      : isApprovalItem
                        ? "确认项"
                        : isOpenEndedItem
                          ? "开放回答"
                          : item.multi_select
                            ? "多选"
                            : "单选"}
                  </span>
                </div>

                {isRankingItem ? (
                  <RankOptions
                    item={item}
                    order={selected}
                    disabled={submitting}
                    onChange={(ids) => setSelectedByQ((prev) => ({ ...prev, [item.id]: ids }))}
                  />
                ) : item.options.length > 0 && isApprovalItem ? (
                  <div className="q-approval-row" role="radiogroup" aria-label={item.prompt}>
                    {item.options.map((opt) => {
                      const active = selected.includes(opt.id);
                      const toneClass = opt.tone ? `tone-${opt.tone}` : "";
                      return (
                        <button
                          key={opt.id}
                          type="button"
                          className={["q-approval-btn", toneClass, active ? "selected" : ""]
                            .filter(Boolean)
                            .join(" ")}
                          aria-pressed={active}
                          disabled={submitting}
                          onClick={() => toggleOption(item.id, opt.id, false)}
                        >
                          <span className="q-approval-icon" aria-hidden="true">
                            {renderToneIcon(opt.tone, 15)}
                          </span>
                          <span className="q-approval-text">
                            <span className="q-approval-label">{opt.label}</span>
                            {opt.description && (
                              <span className="q-approval-desc">{opt.description}</span>
                            )}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                ) : item.options.length > 0 ? (
                  <div className="q-options" role={item.multi_select ? "group" : "radiogroup"} aria-label={item.prompt}>
                    {item.options.map((opt) => {
                      const active = selected.includes(opt.id);
                      const toneClass = opt.tone ? `tone-${opt.tone}` : "";
                      return (
                        <button
                          key={opt.id}
                          type="button"
                          className={["q-option", toneClass, active ? "selected" : ""]
                            .filter(Boolean)
                            .join(" ")}
                          aria-pressed={active}
                          disabled={submitting}
                          onClick={() => toggleOption(item.id, opt.id, Boolean(item.multi_select))}
                        >
                          <span className={item.multi_select ? "q-check box" : "q-check radio"} aria-hidden="true">
                            {active && renderToneIcon(opt.tone, 12)}
                          </span>
                          <span className="q-option-body">
                            <span className="q-option-label-row">
                              <span className="q-option-label">{opt.label}</span>
                              {opt.recommended && (
                                <span className="q-rec-badge">
                                  <Sparkles size={10} />
                                  <span>推荐</span>
                                </span>
                              )}
                            </span>
                            {opt.description && (
                              <span className="q-option-desc">{opt.description}</span>
                            )}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                ) : null}

                {isOpenEndedItem ? (
                  <div className="q-custom-row">
                    <textarea
                      className="q-open-textarea"
                      rows={3}
                      value={customVal}
                      disabled={submitting}
                      placeholder="请填写回答（支持多行，Ctrl+Enter 提交）..."
                      onChange={(e) =>
                        setCustomByQ((prev) => ({ ...prev, [item.id]: e.target.value }))
                      }
                      onKeyDown={(e) => {
                        if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
                          e.preventDefault();
                          void submitNow();
                        }
                      }}
                    />
                  </div>
                ) : (
                  item.allow_custom && (
                    <div className="q-custom-row">
                      <input
                        type="text"
                        className="q-custom-input"
                        value={customVal}
                        disabled={submitting}
                        placeholder="其他 / 自定义回答（可选，直接输入即可提交）..."
                        onChange={(e) =>
                          setCustomByQ((prev) => ({ ...prev, [item.id]: e.target.value }))
                        }
                      />
                    </div>
                  )
                )}
              </div>
            );
          })}

          <div className="q-footer">
            <textarea
              className="q-note-textarea"
              rows={2}
              value={note}
              disabled={submitting}
              placeholder={
                isApprovalCard
                  ? "评论 / 补充意见（可选，不填可直接提交）..."
                  : "补充说明 / 评论（可选，不填可直接提交）..."
              }
              onChange={(e) => setNote(e.target.value)}
              onKeyDown={(e) => {
                if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
                  e.preventDefault();
                  void submitNow();
                }
              }}
            />
            <div className="q-footer-actions">
              <button
                type="button"
                className="btn q-cancel-btn"
                disabled={submitting}
                onClick={() => void handleCancel()}
              >
                忽略
              </button>
              <button
                type="submit"
                className="btn btn-primary q-submit-btn"
                disabled={submitting || unansweredCount > 0}
              >
                <Send size={12} />
                <span>
                  {submitting
                    ? "提交中..."
                    : unansweredCount > 0
                      ? `${isRankingCard ? "提交排序" : isApprovalCard ? "提交确认" : "提交回答"}（还差 ${unansweredCount} 题）`
                      : isRankingCard
                        ? "提交排序"
                        : isApprovalCard
                          ? "提交确认"
                          : "提交回答"}
                </span>
              </button>
            </div>
          </div>
        </form>
      ) : (
        <div className="q-summary">
          {question.items.map((item, idx) => {
            const ans = answerByQID.get(item.id);
            const labels = ans?.selected_labels ?? [];
            const selIds = ans?.selected_option_ids ?? [];
            const optByID = new Map<string, QuestionOption>();
            const optByLabel = new Map<string, QuestionOption>();
            for (const o of item.options) {
              optByID.set(o.id, o);
              optByLabel.set(o.label, o);
            }
            const custom = ans?.custom_text ?? "";
            const itemTally = isMultiRespondent ? talliesByItem.get(item.id) : undefined;
            const isOpenEndedItem =
              item.kind !== "approval" &&
              !isApprovalCard &&
              (item.kind === "open" || item.options.length === 0);
            return (
              <div key={item.id} className="q-summary-row">
                <div className="q-summary-prompt">
                  <span className="mono">{idx + 1}.</span> {item.prompt}
                </div>
                {isAnswered && (
                  <div className="q-summary-choices">
                    {item.kind === "ranking" ? (
                      <RankSummary item={item} answers={effectiveResponses} />
                    ) : isMultiRespondent && itemTally ? (
                      <>
                        {item.options
                          .filter((o) => (itemTally.counts.get(o.id) ?? 0) > 0)
                          .map((opt) => {
                            const votes = itemTally.counts.get(opt.id) ?? 0;
                            const tone = opt.tone;
                            return (
                              <span
                                key={`${item.id}-${opt.id}`}
                                className={["q-choice-chip", tone ? `tone-${tone}` : ""]
                                  .filter(Boolean)
                                  .join(" ")}
                              >
                                {renderToneIcon(tone, 12)}
                                <span>{opt.label}</span>
                                <span className="q-vote-count mono tabular">{votes} 票</span>
                              </span>
                            );
                          })}
                        {itemTally.customs.map((cText, ci) =>
                          isOpenEndedItem ? (
                            <div key={`${item.id}-c-${ci}`} className="q-open-answer">
                              {cText}
                            </div>
                          ) : (
                            <span key={`${item.id}-c-${ci}`} className="q-choice-chip custom">
                              <span>自定义：{cText}</span>
                            </span>
                          ),
                        )}
                      </>
                    ) : (
                      <>
                        {labels.map((lbl, i) => {
                          const opt = (selIds[i] ? optByID.get(selIds[i]!) : undefined) ?? optByLabel.get(lbl);
                          const tone = opt?.tone;
                          return (
                            <span
                              key={`${item.id}-${i}`}
                              className={["q-choice-chip", tone ? `tone-${tone}` : ""]
                                .filter(Boolean)
                                .join(" ")}
                            >
                              {renderToneIcon(tone, 12)}
                              <span>{lbl}</span>
                            </span>
                          );
                        })}
                        {custom &&
                          (isOpenEndedItem ? (
                            <div className="q-open-answer">{custom}</div>
                          ) : (
                            <span className="q-choice-chip custom">
                              <span>自定义：{custom}</span>
                            </span>
                          ))}
                      </>
                    )}
                  </div>
                )}
              </div>
            );
          })}
          {question.answer_note && (
            <div className="q-summary-note">
              {isApprovalCard ? "评论：" : "补充说明："}
              {question.answer_note}
            </div>
          )}
          {isAnswered && isMultiRespondent && (
            <div>
              <button
                type="button"
                className="q-details-toggle"
                aria-expanded={showDetails}
                onClick={() => setShowDetails((prev) => !prev)}
              >
                {showDetails ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                <span>查看明细 ({effectiveResponses.length} 人)</span>
              </button>
              {showDetails && (
                <div className="q-details-list">
                  {effectiveResponses.map((resp, ri) => (
                    <div key={`${resp.respondent}-${ri}`} className="q-details-row">
                      <strong>{resp.respondent || "成员"}：</strong>
                      <span>
                        {resp.answers
                          .map((a) => {
                            const parts = [...(a.selected_labels ?? [])];
                            const itemMeta = question.items.find((it) => it.id === a.question_id);
                            if (itemMeta?.kind === "ranking") {
                              return parts.map((p, i) => `${i + 1}. ${p}`).join(" → ");
                            }
                            const openItem =
                              itemMeta !== undefined &&
                              itemMeta.kind !== "approval" &&
                              !isApprovalCard &&
                              (itemMeta.kind === "open" || itemMeta.options.length === 0);
                            if (a.custom_text) {
                              parts.push(openItem ? a.custom_text : `自定义: ${a.custom_text}`);
                            }
                            return parts.join("、");
                          })
                          .filter(Boolean)
                          .join(" / ")}
                      </span>
                      {resp.note && <span className="q-details-note">（{resp.note}）</span>}
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
});
