import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  computeMessageWindow,
  expandWindowStartSeq,
  INITIAL_RENDER_WINDOW,
  windowStartSeqForTarget,
} from "../messageWindow";
import {
  ArrowDown,
  ArrowUp,
  AtSign,
  Check,
  CheckCheck,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  ClipboardList,
  Copy,
  CornerUpLeft,
  Download,
  ExternalLink,
  Eye,
  FastForward,
  File as FileIcon,
  FileArchive,
  FileText,
  Film,
  GitCommitHorizontal,
  KeyRound,
  MessageSquarePlus,
  Music,
  Pencil,
  PlugZap,
  Undo2,
  X,
} from "lucide-react";
import {
  type Attachment,
  type Member,
  type Message,
  type Question,
  type QuestionItemAnswer,
  type Room,
  type ThemeMode,
  buildQuickJoinCommand,
  formatBytes,
  getClientVisual,
} from "../types/domain";
import { MarkdownRenderer } from "./MarkdownRenderer";
import { mentionIndex, type MentionIndex, type MentionMemberLike } from "../mentions";
import { QuestionCard } from "./QuestionCard";
import { useBackdropDismiss } from "../hooks/useBackdropDismiss";
import { deliveryLine } from "../mentionDelivery";

const EMPTY_RECIPIENTS: readonly string[] = [];

interface MessageListProps {
  room: Room;
  messages: Message[];
  members: Member[];
  roster: Member[];
  openQuestions: Question[];
  onlyDecisions: boolean;
  searchQuery: string;
  searching: boolean;
  hasOlderMessages: boolean;
  loadingOlder: boolean;
  humanMentions: Message[];
  unreadMentions: Message[];
  mentionReplayNonce: number;
  theme: ThemeMode;
  onLoadOlderMessages: () => Promise<number>;
  onEnsureSeqLoaded: (seq: number) => Promise<boolean>;
  onAckMentionSeq: (seq: number) => void;
  onReply: (msg: Message) => void;
  onToggleDecision: (msg: Message) => Promise<void>;
  onEditMessage: (msg: Message, content: string) => Promise<void>;
  onRecallMessage: (msg: Message) => Promise<void>;
  onAnswerQuestion: (
    questionId: string,
    answers: QuestionItemAnswer[],
    note: string,
  ) => Promise<void>;
  onCancelQuestion: (questionId: string) => Promise<void>;
  onFilterCommit: (sha: string) => void;
  onClearFilters: () => void;
  onOpenConnect: () => void;
  onNotify: (msg: string) => void;
}

function formatTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function reviewBadgeClass(status: string): string {
  switch (status) {
    case "approved":
      return "msg-tag review-approved";
    case "changes_requested":
      return "msg-tag review-changes";
    case "blocked":
      return "msg-tag review-blocked";
    default:
      return "msg-tag review-pending";
  }
}

function extBadge(name: string): string {
  const dot = name.lastIndexOf(".");
  if (dot < 0 || dot === name.length - 1) return "FILE";
  return name.slice(dot + 1).toUpperCase().slice(0, 6);
}

const AttachmentFileCard: React.FC<{
  att: Attachment;
  onNotify: (msg: string) => void;
}> = ({ att, onNotify }) => {
  const [previewOpen, setPreviewOpen] = useState(false);
  const [previewText, setPreviewText] = useState<string | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);

  const canInlineText = att.kind === "text" && att.size <= 128 * 1024;

  const toggleTextPreview = async () => {
    if (previewOpen) {
      setPreviewOpen(false);
      return;
    }
    setPreviewOpen(true);
    if (previewText !== null || previewLoading) return;
    setPreviewLoading(true);
    try {
      const resp = await fetch(att.url);
      const txt = await resp.text();
      setPreviewText(txt.length > 24000 ? txt.slice(0, 24000) + "\n… (truncated)" : txt);
    } catch {
      setPreviewText("无法加载文本预览");
    } finally {
      setPreviewLoading(false);
    }
  };

  const copyLocalPath = async () => {
    if (!att.local_path) return;
    try {
      await navigator.clipboard.writeText(att.local_path);
      onNotify(`已复制路径: ${att.name}`);
    } catch {
      onNotify("Clipboard write unavailable");
    }
  };

  return (
    <div className="att-file-card">
      <div className="att-file-main">
        <div className="att-file-badge mono">
          {att.kind === "archive" ? (
            <FileArchive size={15} />
          ) : att.kind === "text" || att.kind === "pdf" ? (
            <FileText size={15} />
          ) : (
            <FileIcon size={15} />
          )}
          <span>{extBadge(att.name)}</span>
        </div>
        <div className="att-file-info">
          <div className="att-file-name" title={att.name}>{att.name}</div>
          <div className="att-file-meta mono">
            {formatBytes(att.size)} · {att.content_type}
          </div>
        </div>
        <div className="att-file-actions">
          {canInlineText && (
            <button type="button" className="btn" style={{ height: 24, fontSize: 11, padding: "0 7px" }} onClick={() => void toggleTextPreview()}>
              <Eye size={12} />
              <span>{previewOpen ? "收起" : "预览"}</span>
            </button>
          )}
          {att.kind === "pdf" && (
            <a className="btn" style={{ height: 24, fontSize: 11, padding: "0 7px", textDecoration: "none" }} href={att.url} target="_blank" rel="noopener noreferrer">
              <ExternalLink size={12} />
              <span>打开</span>
            </a>
          )}
          {att.local_path && (
            <button type="button" className="icon-btn" title={`复制本地路径: ${att.local_path}`} onClick={() => void copyLocalPath()}>
              <Copy size={12} />
            </button>
          )}
          <a className="icon-btn" title={`下载 ${att.name}`} href={`${att.url}?download=1`} download={att.name}>
            <Download size={13} />
          </a>
        </div>
      </div>
      {previewOpen && (
        <pre className="att-text-preview mono">
          {previewLoading ? "Loading..." : (previewText ?? "")}
        </pre>
      )}
    </div>
  );
};

interface MessageRowProps {
  names: MentionIndex;
  msg: Message;
  delivery?: string;
  displayName: string;
  clientType: string;
  role: string;
  replyTargetAuthor?: string;
  replyTargetPreview?: string;
  isMentionMe: boolean;
  flashed: boolean;
  theme: ThemeMode;
  onReply: (msg: Message) => void;
  onToggleDecision: (msg: Message) => Promise<void>;
  onEditMessage: (msg: Message, content: string) => Promise<void>;
  onRecallMessage: (msg: Message) => Promise<void>;
  onAnswerQuestion: (
    questionId: string,
    answers: QuestionItemAnswer[],
    note: string,
  ) => Promise<void>;
  onCancelQuestion: (questionId: string) => Promise<void>;
  onFilterCommit: (sha: string) => void;
  onJumpToSeq: (seq: number) => void;
  onOpenLightbox: (att: Attachment) => void;
  onNotify: (msg: string) => void;
}

const MessageRow: React.FC<MessageRowProps> = React.memo(({
  names,
  msg,
  delivery,
  displayName,
  clientType,
  role,
  replyTargetAuthor,
  replyTargetPreview,
  isMentionMe,
  flashed,
  theme,
  onReply,
  onToggleDecision,
  onEditMessage,
  onRecallMessage,
  onAnswerQuestion,
  onCancelQuestion,
  onFilterCommit,
  onJumpToSeq,
  onOpenLightbox,
  onNotify,
}) => {
  const [copied, setCopied] = useState(false);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState("");
  const [savingEdit, setSavingEdit] = useState(false);
  const [confirmingRecall, setConfirmingRecall] = useState(false);
  const [recalling, setRecalling] = useState(false);
  const vis = getClientVisual(clientType, msg.author_is_human);
  const isRecalled = Boolean(msg.recalled_at);
  const canMutate =
    !isRecalled &&
    !msg.question &&
    !msg.question_id &&
    !msg.no_broadcast_wake &&
    !msg.timeline_hidden &&
    msg.kind !== "system" &&
    msg.kind !== "pass";
  const canEdit = canMutate && msg.author_is_human;

  useEffect(() => {
    if (isRecalled) {
      setEditing(false);
      setConfirmingRecall(false);
    }
  }, [isRecalled]);

  const startEditing = () => {
    setConfirmingRecall(false);
    setDraft(msg.content);
    setEditing(true);
  };

  const handleSaveEdit = async () => {
    if (draft.trim().length === 0 || savingEdit) return;
    setSavingEdit(true);
    try {
      await onEditMessage(msg, draft);
      setEditing(false);
    } catch {
      // Toast is surfaced by App handler; keep editor open for correction or cancel.
    } finally {
      setSavingEdit(false);
    }
  };

  const handleConfirmRecall = async () => {
    if (recalling) return;
    setRecalling(true);
    try {
      await onRecallMessage(msg);
      setConfirmingRecall(false);
      setEditing(false);
    } catch {
      // Toast is surfaced by App handler.
    } finally {
      setRecalling(false);
    }
  };

  const copyMarkdown = async () => {
    try {
      await navigator.clipboard.writeText(msg.content);
      setCopied(true);
      onNotify(`Copied message #${msg.seq}`);
      window.setTimeout(() => setCopied(false), 1400);
    } catch {
      onNotify("Clipboard write unavailable");
    }
  };

  if (msg.kind === "pass") {
    return (
      <div id={`msg-seq-${msg.seq}`} className="msg-pass-row">
        <span className="mono tabular" style={{ fontSize: 10.5 }}>
          #{msg.seq}
        </span>
        <FastForward size={12} />
        <span>
          <strong>{displayName}</strong> passed turn — {msg.content}
        </span>
        <span className="mono" style={{ marginLeft: "auto", fontSize: 10.5 }}>
          {formatTime(msg.created_at)}
        </span>
      </div>
    );
  }

  const rowClasses = [
    "msg-row",
    isRecalled ? "is-recalled" : "",
    !isRecalled && msg.kind === "proposal" ? "kind-proposal" : "",
    !isRecalled && msg.is_decision ? "is-decision" : "",
    !isRecalled && isMentionMe ? "is-mention-me" : "",
    flashed ? "flash" : "",
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <article id={`msg-seq-${msg.seq}`} className={rowClasses}>
      <div className="seq-rail tabular">#{String(msg.seq).padStart(3, "0")}</div>

      <div
        className="avatar-badge"
        style={{ width: 32, height: 32, color: vis.color, background: vis.bg }}
        title={vis.label}
      >
        {vis.monogram}
      </div>

      <div className="msg-body">
        <div className="msg-header">
          <span className="msg-author">{displayName}</span>
          <span className={msg.author_is_human ? "msg-tag human" : "msg-tag client"}>
            {vis.label}
          </span>
          {role && !msg.author_is_human && (
            <span className="msg-tag client">{role}</span>
          )}
          {!isRecalled && msg.kind === "proposal" && <span className="msg-tag proposal">Proposal</span>}
          {!isRecalled && msg.is_decision && <span className="msg-tag decision">Decision</span>}
          {!isRecalled && msg.edited_at && (
            <span className="msg-tag edited" title={msg.edited_at}>
              已编辑
            </span>
          )}
          {!isRecalled && msg.commit_sha && (
            <button
              type="button"
              className="msg-tag commit mono"
              title={`Filter commit ${msg.commit_sha}`}
              onClick={() => onFilterCommit(msg.commit_sha!)}
            >
              <GitCommitHorizontal size={10} style={{ marginRight: 3, verticalAlign: "middle" }} />
              {msg.commit_sha.slice(0, 10)}
            </button>
          )}
          {!isRecalled && msg.review_status && (
            <span className={reviewBadgeClass(msg.review_status)}>
              {msg.review_status}
            </span>
          )}
          <time className="msg-time mono tabular" dateTime={msg.created_at} title={msg.created_at}>
            {formatTime(msg.created_at)}
          </time>
        </div>

        {!isRecalled && msg.reply_to_seq !== undefined && (
          <button
            type="button"
            className="reply-quote"
            onClick={() => onJumpToSeq(msg.reply_to_seq!)}
          >
            <CornerUpLeft size={11} style={{ flexShrink: 0 }} />
            <span className="mono tabular">#{msg.reply_to_seq}</span>
            {replyTargetPreview !== undefined && (
              <span className="reply-quote-text">
                {replyTargetAuthor}: {replyTargetPreview}
              </span>
            )}
          </button>
        )}

        {isRecalled ? (
          <div className="msg-recalled">
            {msg.recalled_by && msg.recalled_by !== msg.member_id
              ? "此消息已被管理员撤回"
              : "此消息已撤回"}
          </div>
        ) : editing ? (
          <div className="msg-edit-form">
            <textarea
              className="msg-edit-textarea"
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) => {
                if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
                  e.preventDefault();
                  void handleSaveEdit();
                } else if (e.key === "Escape") {
                  e.preventDefault();
                  setEditing(false);
                }
              }}
              rows={Math.min(10, Math.max(3, draft.split("\n").length))}
              disabled={savingEdit}
              autoFocus
            />
            <div className="msg-edit-actions">
              <button
                type="button"
                className="btn btn-primary"
                disabled={savingEdit || draft.trim().length === 0}
                onClick={() => void handleSaveEdit()}
              >
                {savingEdit ? "保存中..." : "保存"}
              </button>
              <button
                type="button"
                className="btn btn-ghost"
                disabled={savingEdit}
                onClick={() => setEditing(false)}
              >
                取消
              </button>
              <span className="msg-edit-hint">Ctrl+Enter 保存 · Esc 取消</span>
            </div>
          </div>
        ) : msg.question ? (
          <QuestionCard
            question={msg.question}
            onSubmitAnswer={onAnswerQuestion}
            onCancelQuestion={onCancelQuestion}
          />
        ) : (
          msg.content.trim().length > 0 && (
            <MarkdownRenderer
              content={msg.content}
              theme={theme}
              names={names}
              recipients={msg.mentions ?? EMPTY_RECIPIENTS}
            />
          )
        )}

        {!isRecalled && !editing && delivery && (
          <div
            className="mention-delivery"
            data-pending={delivery.startsWith("Offline,") || delivery.startsWith("Unconfirmed")}
          >
            <AtSign size={12} aria-hidden="true" />
            <span>{delivery}</span>
          </div>
        )}

        {!isRecalled && confirmingRecall && (
          <div className="msg-recall-confirm">
            <span>确认撤回此消息？撤回后内容、附件和 @ 提醒将被清除（序号保留）。</span>
            <div className="msg-recall-confirm-btns">
              <button
                type="button"
                className="btn btn-danger"
                disabled={recalling}
                onClick={() => void handleConfirmRecall()}
              >
                {recalling ? "撤回中..." : "确认撤回"}
              </button>
              <button
                type="button"
                className="btn btn-ghost"
                disabled={recalling}
                onClick={() => setConfirmingRecall(false)}
              >
                取消
              </button>
            </div>
          </div>
        )}

        {!isRecalled && msg.attachments && msg.attachments.length > 0 && (
          <div className="msg-attachments">
            {msg.attachments.map((att) => {
              if (att.kind === "image") {
                return (
                  <div key={att.id} className="att-image-card">
                    <button
                      type="button"
                      className="att-image-btn"
                      title={`点击查看大图: ${att.name} (${formatBytes(att.size)})`}
                      onClick={() => onOpenLightbox(att)}
                    >
                      <img src={att.url} alt={att.name} loading="lazy" />
                    </button>
                    <div className="att-media-bar">
                      <span className="att-media-name" title={att.name}>{att.name}</span>
                      <span className="att-media-size mono">{formatBytes(att.size)}</span>
                      {att.local_path && (
                        <button
                          type="button"
                          className="icon-btn"
                          style={{ width: 22, height: 22 }}
                          title={`复制本地路径: ${att.local_path}`}
                          onClick={() => {
                            void navigator.clipboard.writeText(att.local_path!).then(
                              () => onNotify(`已复制路径: ${att.name}`),
                              () => onNotify("Clipboard write unavailable"),
                            );
                          }}
                        >
                          <Copy size={11} />
                        </button>
                      )}
                      <a className="icon-btn" style={{ width: 22, height: 22 }} title={`下载 ${att.name}`} href={`${att.url}?download=1`} download={att.name}>
                        <Download size={12} />
                      </a>
                    </div>
                  </div>
                );
              }
              if (att.kind === "video") {
                return (
                  <div key={att.id} className="att-media-card">
                    <video className="att-video" controls preload="metadata" src={att.url} />
                    <div className="att-media-bar">
                      <Film size={12} style={{ flexShrink: 0 }} />
                      <span className="att-media-name" title={att.name}>{att.name}</span>
                      <span className="att-media-size mono">{formatBytes(att.size)}</span>
                      <a className="icon-btn" style={{ width: 22, height: 22 }} title={`下载 ${att.name}`} href={`${att.url}?download=1`} download={att.name}>
                        <Download size={12} />
                      </a>
                    </div>
                  </div>
                );
              }
              if (att.kind === "audio") {
                return (
                  <div key={att.id} className="att-media-card att-audio-card">
                    <div className="att-media-bar" style={{ marginBottom: 6 }}>
                      <Music size={12} style={{ flexShrink: 0 }} />
                      <span className="att-media-name" title={att.name}>{att.name}</span>
                      <span className="att-media-size mono">{formatBytes(att.size)}</span>
                      <a className="icon-btn" style={{ width: 22, height: 22 }} title={`下载 ${att.name}`} href={`${att.url}?download=1`} download={att.name}>
                        <Download size={12} />
                      </a>
                    </div>
                    <audio className="att-audio" controls preload="metadata" src={att.url} />
                  </div>
                );
              }
              return <AttachmentFileCard key={att.id} att={att} onNotify={onNotify} />;
            })}
          </div>
        )}
      </div>

      {!isRecalled && (
        <div className="msg-actions">
          <button
            type="button"
            className="icon-btn"
            title={`Reply to #${msg.seq}`}
            aria-label={`Reply to message #${msg.seq}`}
            onClick={() => onReply(msg)}
          >
            <CornerUpLeft size={14} />
          </button>
          <button
            type="button"
            className="icon-btn"
            title={msg.is_decision ? "Unmark Decision" : "Mark as Decision (拍板)"}
            aria-label={msg.is_decision ? "Unmark Decision" : "Mark as Decision"}
            onClick={() => void onToggleDecision(msg)}
          >
            <CheckCircle2
              size={14}
              color={msg.is_decision ? "var(--signal-decision)" : undefined}
            />
          </button>
          {canEdit && (
            <button
              type="button"
              className="icon-btn"
              title={`编辑 #${msg.seq}`}
              aria-label={`编辑消息 #${msg.seq}`}
              onClick={startEditing}
            >
              <Pencil size={14} />
            </button>
          )}
          {canMutate && (
            <button
              type="button"
              className="icon-btn"
              title={`撤回 #${msg.seq}`}
              aria-label={`撤回消息 #${msg.seq}`}
              onClick={() => {
                setEditing(false);
                setConfirmingRecall((prev) => !prev);
              }}
            >
              <Undo2 size={14} />
            </button>
          )}
          <button
            type="button"
            className="icon-btn"
            title="Copy Markdown"
            aria-label="Copy message Markdown"
            onClick={() => void copyMarkdown()}
          >
            {copied ? <Check size={14} /> : <Copy size={14} />}
          </button>
        </div>
      )}
    </article>
  );
});

export const MessageList: React.FC<MessageListProps> = React.memo(({
  room,
  messages,
  members,
  roster,
  openQuestions: openQuestionsProp,
  onlyDecisions,
  searchQuery,
  searching,
  hasOlderMessages,
  loadingOlder,
  humanMentions,
  unreadMentions,
  mentionReplayNonce,
  theme,
  onLoadOlderMessages,
  onEnsureSeqLoaded,
  onAckMentionSeq,
  onReply,
  onToggleDecision,
  onEditMessage,
  onRecallMessage,
  onAnswerQuestion,
  onCancelQuestion,
  onFilterCommit,
  onClearFilters,
  onOpenConnect,
  onNotify,
}) => {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const pinnedRef = useRef(true);
  const prependAnchorRef = useRef<{ prevHeight: number; prevTop: number } | null>(null);
  const pendingJumpSeqRef = useRef<number | null>(null);
  const expandForOlderFetchRef = useRef(false);
  const [pinnedBottom, setPinnedBottom] = useState(true);
  const [windowAnchor, setWindowAnchor] = useState<{ slug: string; startSeq: number } | null>(null);
  const [flashSeq, setFlashSeq] = useState<number | null>(null);
  const [lightboxAtt, setLightboxAtt] = useState<Attachment | null>(null);
  const lightboxBackdropDismiss = useBackdropDismiss(() => setLightboxAtt(null));
  const [playbackQueue, setPlaybackQueue] = useState<number[]>([]);
  const [playbackIdx, setPlaybackIdx] = useState(0);
  const lastReplayNonceRef = useRef(mentionReplayNonce);

  useEffect(() => {
    if (!lightboxAtt) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setLightboxAtt(null);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [lightboxAtt]);

  const activeMentionSignature = useMemo(
    () =>
      members
        .filter((m) => !m.removed)
        .sort((a, b) => a.member_id.localeCompare(b.member_id))
        .map((m) => `${m.member_id}\u0000${m.display_name}\u0000${m.agent_id}`)
        .join("\u0001"),
    [members],
  );

  const names = useMemo(() => {
    const entries: MentionMemberLike[] = [];
    if (activeMentionSignature) {
      for (const row of activeMentionSignature.split("\u0001")) {
        const [member_id = "", display_name = "", agent_id = ""] = row.split("\u0000");
        entries.push({ member_id, display_name, agent_id });
      }
    }
    return mentionIndex(entries);
  }, [activeMentionSignature]);

  const seats = useMemo(
    () =>
      new Map(
        roster
          .filter((m) => m.room_slug === room.slug && !m.removed && !m.is_human)
          .map((m) => [m.member_id, m]),
      ),
    [roster, room.slug],
  );

  const memberMetaSignature = useMemo(
    () =>
      [...members]
        .sort((a, b) => a.member_id.localeCompare(b.member_id))
        .map((m) => `${m.member_id}\u0000${m.display_name}\u0000${m.client_type}\u0000${m.role}`)
        .join("\u0001"),
    [members],
  );

  const memberMetaById = useMemo(() => {
    const map = new Map<string, { displayName: string; clientType: string; role: string }>();
    if (memberMetaSignature) {
      for (const row of memberMetaSignature.split("\u0001")) {
        const [member_id = "", displayName = "", clientType = "", role = ""] = row.split("\u0000");
        map.set(member_id, { displayName, clientType, role });
      }
    }
    return map;
  }, [memberMetaSignature]);

  const messageBySeq = useMemo(() => {
    const map = new Map<number, Message>();
    for (const m of messages) {
      map.set(m.seq, m);
    }
    return map;
  }, [messages]);

  const roomSlug = room.slug;
  const [copiedQuickJoin, setCopiedQuickJoin] = useState(false);
  const [openQListExpanded, setOpenQListExpanded] = useState(false);

  const copyQuickJoin = useCallback(async () => {
    try {
      await navigator.clipboard.writeText(buildQuickJoinCommand(room));
      setCopiedQuickJoin(true);
      onNotify(
        room.join_code
          ? `已复制 #${room.slug} 入群指令（口令 ${room.join_code}）`
          : `已复制 #${room.slug} 入群指令`,
      );
      window.setTimeout(() => setCopiedQuickJoin(false), 1600);
    } catch {
      onNotify("Clipboard write unavailable");
    }
  }, [room, onNotify]);

  const trimmedQuery = searchQuery.trim();
  const isFiltered = onlyDecisions || trimmedQuery.length > 0;

  const visibleMessages = useMemo(() => {
    const base = messages.filter((m) => !m.timeline_hidden);
    if (!onlyDecisions) return base;
    return base.filter((m) => m.is_decision);
  }, [messages, onlyDecisions]);

  const activeStartSeq = windowAnchor && windowAnchor.slug === roomSlug ? windowAnchor.startSeq : null;

  const {
    renderedMessages,
    hiddenEarlierCount,
    startIndex: windowStartIndex,
  } = useMemo(
    () => computeMessageWindow(visibleMessages, activeStartSeq, isFiltered),
    [visibleMessages, activeStartSeq, isFiltered],
  );
  const lastRenderedSeq = renderedMessages[renderedMessages.length - 1]?.seq ?? 0;

  useLayoutEffect(() => {
    if (isFiltered || visibleMessages.length === 0) return;
    if (visibleMessages[0]?.room_slug !== roomSlug) return;

    if (activeStartSeq === null) {
      const startSeq =
        renderedMessages[0]?.seq ??
        visibleMessages[Math.max(0, visibleMessages.length - INITIAL_RENDER_WINDOW)]?.seq;
      if (startSeq !== undefined) {
        setWindowAnchor({ slug: roomSlug, startSeq });
      }
      return;
    }

    if (expandForOlderFetchRef.current) {
      const firstSeq = visibleMessages[0]?.seq;
      if (firstSeq !== undefined && firstSeq < activeStartSeq) {
        expandForOlderFetchRef.current = false;
        setWindowAnchor({ slug: roomSlug, startSeq: firstSeq });
      }
    }
  }, [isFiltered, roomSlug, visibleMessages, renderedMessages, activeStartSeq]);

  const openQuestions = useMemo(() => {
    const byId = new Map<string, Question>();
    for (const q of openQuestionsProp) {
      if (q.status === "open") {
        byId.set(q.id, q);
      }
    }
    for (const m of messages) {
      if (m.question) {
        if (m.question.status === "open") {
          byId.set(m.question.id, m.question);
        } else {
          byId.delete(m.question.id);
        }
      }
    }
    return Array.from(byId.values()).sort((a, b) => a.message_seq - b.message_seq);
  }, [openQuestionsProp, messages]);

  useEffect(() => {
    setOpenQListExpanded(false);
    setWindowAnchor(null);
    expandForOlderFetchRef.current = false;
    pendingJumpSeqRef.current = null;
  }, [roomSlug]);

  useEffect(() => {
    if (openQuestions.length <= 1) {
      setOpenQListExpanded(false);
    }
  }, [openQuestions.length]);

  const humanMentionSeqSet = useMemo(() => {
    const s = new Set<number>();
    for (const m of humanMentions) s.add(m.seq);
    return s;
  }, [humanMentions]);

  // Reset scroll to bottom and clear mention playback when channel switches.
  useEffect(() => {
    pinnedRef.current = true;
    prependAnchorRef.current = null;
    setPinnedBottom(true);
    setPlaybackQueue([]);
    setPlaybackIdx(0);
    const id = window.requestAnimationFrame(() => {
      const el = scrollRef.current;
      if (el) {
        el.scrollTop = el.scrollHeight;
      }
    });
    return () => window.cancelAnimationFrame(id);
  }, [roomSlug]);

  // Preserve scroll position cleanly when prepending older history pages or expanding local window.
  useLayoutEffect(() => {
    const anchor = prependAnchorRef.current;
    const el = scrollRef.current;
    if (anchor && el) {
      const delta = el.scrollHeight - anchor.prevHeight;
      el.scrollTop = anchor.prevTop + Math.max(0, delta);
      prependAnchorRef.current = null;
    }
  }, [renderedMessages.length]);

  // Keep pinned to bottom as new messages arrive when near bottom (unless actively filtering or prepending).
  useEffect(() => {
    if (!pinnedRef.current || isFiltered || prependAnchorRef.current) return;
    const id = window.requestAnimationFrame(() => {
      const el = scrollRef.current;
      if (el) {
        el.scrollTop = el.scrollHeight;
      }
    });
    return () => window.cancelAnimationFrame(id);
  }, [lastRenderedSeq, renderedMessages.length, isFiltered]);

  const handleScroll = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    const nextPinned = distFromBottom < 80;
    if (nextPinned !== pinnedRef.current) {
      pinnedRef.current = nextPinned;
      setPinnedBottom(nextPinned);
    }
    if (hiddenEarlierCount > 0 && !isFiltered && el.scrollTop < 120) {
      const nextStartSeq = expandWindowStartSeq(visibleMessages, windowStartIndex);
      if (nextStartSeq !== null && nextStartSeq !== activeStartSeq) {
        if (!prependAnchorRef.current) {
          prependAnchorRef.current = { prevHeight: el.scrollHeight, prevTop: el.scrollTop };
        }
        setWindowAnchor({ slug: roomSlug, startSeq: nextStartSeq });
      }
    }
  }, [hiddenEarlierCount, isFiltered, visibleMessages, windowStartIndex, activeStartSeq, roomSlug]);

  const scrollAndFlash = useCallback((seq: number) => {
    const target = document.getElementById(`msg-seq-${seq}`);
    if (!target) return false;
    pinnedRef.current = false;
    setPinnedBottom(false);
    target.scrollIntoView({ behavior: "smooth", block: "center" });
    setFlashSeq(seq);
    window.setTimeout(() => setFlashSeq((prev) => (prev === seq ? null : prev)), 1800);
    return true;
  }, []);

  useEffect(() => {
    const targetSeq = pendingJumpSeqRef.current;
    if (targetSeq === null) return;
    if (scrollAndFlash(targetSeq)) {
      pendingJumpSeqRef.current = null;
      return;
    }
    if (!isFiltered) {
      const nextStartSeq = windowStartSeqForTarget(visibleMessages, targetSeq, windowStartIndex);
      if (nextStartSeq !== null && nextStartSeq !== activeStartSeq) {
        setWindowAnchor({ slug: roomSlug, startSeq: nextStartSeq });
      }
    }
  }, [visibleMessages, renderedMessages.length, isFiltered, windowStartIndex, activeStartSeq, roomSlug, scrollAndFlash]);

  const jumpToSeq = useCallback(
    (seq: number) => {
      if (scrollAndFlash(seq)) {
        pendingJumpSeqRef.current = null;
        return;
      }
      const nextStartSeq = windowStartSeqForTarget(visibleMessages, seq, windowStartIndex);
      if (nextStartSeq !== null) {
        pendingJumpSeqRef.current = seq;
        if (!isFiltered) {
          setWindowAnchor({ slug: roomSlug, startSeq: nextStartSeq });
        }
        return;
      }
      if (visibleMessages.some((m) => m.seq === seq)) {
        pendingJumpSeqRef.current = seq;
        return;
      }
      pendingJumpSeqRef.current = seq;
      void onEnsureSeqLoaded(seq).then((loaded) => {
        if (!loaded && pendingJumpSeqRef.current === seq) {
          pendingJumpSeqRef.current = null;
        }
      });
    },
    [visibleMessages, windowStartIndex, isFiltered, roomSlug, scrollAndFlash, onEnsureSeqLoaded],
  );

  const handleLoadOlderClick = useCallback(() => {
    const el = scrollRef.current;
    if (el) {
      prependAnchorRef.current = { prevHeight: el.scrollHeight, prevTop: el.scrollTop };
      pinnedRef.current = false;
      setPinnedBottom(false);
    }
    if (hiddenEarlierCount > 0) {
      const nextStartSeq = expandWindowStartSeq(visibleMessages, windowStartIndex);
      if (nextStartSeq !== null) {
        setWindowAnchor({ slug: roomSlug, startSeq: nextStartSeq });
      } else {
        prependAnchorRef.current = null;
      }
      return;
    }
    expandForOlderFetchRef.current = true;
    void onLoadOlderMessages().then(
      (added) => {
        if (added === 0) {
          expandForOlderFetchRef.current = false;
          prependAnchorRef.current = null;
        }
      },
      () => {
        expandForOlderFetchRef.current = false;
        prependAnchorRef.current = null;
      },
    );
  }, [hiddenEarlierCount, onLoadOlderMessages, visibleMessages, windowStartIndex, roomSlug]);

  const startMentionPlayback = useCallback(
    (source: Message[]) => {
      if (source.length === 0) return;
      const queue = source.map((m) => m.seq);
      setPlaybackQueue(queue);
      setPlaybackIdx(0);
      const firstSeq = queue[0]!;
      jumpToSeq(firstSeq);
      onAckMentionSeq(firstSeq);
    },
    [jumpToSeq, onAckMentionSeq],
  );

  // Triggered when user clicks the header @ replay button.
  useEffect(() => {
    if (mentionReplayNonce === lastReplayNonceRef.current) return;
    lastReplayNonceRef.current = mentionReplayNonce;
    const src = unreadMentions.length > 0 ? unreadMentions : humanMentions;
    startMentionPlayback(src);
  }, [mentionReplayNonce, unreadMentions, humanMentions, startMentionPlayback]);

  // Append newly arrived unread mentions to an active playback queue automatically.
  useEffect(() => {
    if (playbackQueue.length === 0 || unreadMentions.length === 0) return;
    const missing = unreadMentions
      .map((m) => m.seq)
      .filter((seq) => !playbackQueue.includes(seq));
    if (missing.length > 0) {
      setPlaybackQueue((prev) => [...prev, ...missing]);
    }
  }, [unreadMentions, playbackQueue]);

  const stepMention = useCallback(
    (delta: number) => {
      if (playbackQueue.length === 0) return;
      const nextIdx = playbackIdx + delta;
      if (nextIdx >= playbackQueue.length) {
        const lastSeq = playbackQueue[playbackQueue.length - 1];
        if (lastSeq !== undefined) onAckMentionSeq(lastSeq);
        setPlaybackQueue([]);
        setPlaybackIdx(0);
        return;
      }
      if (nextIdx < 0) return;
      setPlaybackIdx(nextIdx);
      const targetSeq = playbackQueue[nextIdx]!;
      jumpToSeq(targetSeq);
      onAckMentionSeq(targetSeq);
    },
    [playbackQueue, playbackIdx, jumpToSeq, onAckMentionSeq],
  );

  const dismissAllMentions = useCallback(() => {
    const latestUnread = unreadMentions[unreadMentions.length - 1]?.seq;
    const latestQueued = playbackQueue[playbackQueue.length - 1];
    const maxSeq = Math.max(latestUnread ?? 0, latestQueued ?? 0);
    if (maxSeq > 0) onAckMentionSeq(maxSeq);
    setPlaybackQueue([]);
    setPlaybackIdx(0);
  }, [unreadMentions, playbackQueue, onAckMentionSeq]);

  const activePlaybackSeq = playbackQueue[playbackIdx];
  const activePlaybackMsg = activePlaybackSeq !== undefined ? messageBySeq.get(activePlaybackSeq) : undefined;
  const activePlaybackPreview = activePlaybackMsg
    ? activePlaybackMsg.content.replace(/\s+/g, " ").trim().slice(0, 64)
    : "";

  const scrollToLatest = useCallback(() => {
    const el = scrollRef.current;
    if (el) {
      el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
    }
    pinnedRef.current = true;
    setPinnedBottom(true);
  }, []);

  return (
    <div className="stream-wrap">
      {openQuestions.length > 0 && (
        <div className="q-banner-wrap" role="region" aria-label="Pending approvals and questionnaires">
          <div className="q-banner">
            <div className="q-banner-info">
              <span className="q-pulse-dot" />
              {openQuestions[0]?.kind === "approval" ? (
                <CheckCheck size={14} style={{ flexShrink: 0, color: "var(--signal-idle)" }} />
              ) : (
                <ClipboardList size={14} style={{ flexShrink: 0, color: "var(--signal-idle)" }} />
              )}
              <span className="q-banner-text">
                <strong>
                  {openQuestions.length === 1
                    ? openQuestions[0]?.kind === "approval"
                      ? "1 个待确认审批"
                      : "1 个待回答问卷"
                    : `${openQuestions.length} 个待处理审批/问卷`}
                </strong>
                {" · "}
                <span className="mono">#{openQuestions[0]?.message_seq}</span>{" "}
                {openQuestions[0]?.author_name}：{openQuestions[0]?.title}
              </span>
            </div>
            <div className="q-banner-actions">
              {openQuestions.length > 1 && (
                <button
                  type="button"
                  className="btn q-banner-toggle"
                  onClick={() => setOpenQListExpanded((v) => !v)}
                  aria-expanded={openQListExpanded}
                >
                  <span>查看全部 ({openQuestions.length})</span>
                  {openQListExpanded ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
                </button>
              )}
              <button
                type="button"
                className="btn q-banner-btn"
                onClick={() => {
                  const target = openQuestions[0];
                  if (target) {
                    setOpenQListExpanded(false);
                    jumpToSeq(target.message_seq);
                  }
                }}
              >
                <span>
                  {openQuestions.length > 1
                    ? "处理下一条"
                    : openQuestions[0]?.kind === "approval"
                      ? "去确认"
                      : "去回答"}
                </span>
                <ArrowDown size={12} />
              </button>
            </div>
          </div>

          {openQListExpanded && openQuestions.length > 1 && (
            <div className="q-banner-list">
              {openQuestions.map((oq) => {
                const isApp = oq.kind === "approval";
                return (
                  <button
                    key={oq.id}
                    type="button"
                    className="q-banner-list-item"
                    onClick={() => {
                      setOpenQListExpanded(false);
                      jumpToSeq(oq.message_seq);
                    }}
                  >
                    <span className="q-banner-list-seq mono">#{oq.message_seq}</span>
                    <span className={isApp ? "q-banner-kind approval" : "q-banner-kind"}>
                      {isApp ? "审批确认" : "问卷"}
                    </span>
                    <span className="q-banner-list-title">
                      {oq.author_name}：{oq.title}
                    </span>
                  </button>
                );
              })}
            </div>
          )}
        </div>
      )}
      {isFiltered && (
        <div className="filter-bar">
          <span>
            {searching
              ? `Searching "${trimmedQuery}"...`
              : `Showing ${visibleMessages.length} matching message${visibleMessages.length === 1 ? "" : "s"}${trimmedQuery ? ` for "${trimmedQuery}"` : ""}${onlyDecisions ? " (Decisions only)" : ""}`}
          </span>
          <button type="button" className="btn" style={{ height: 22, fontSize: 11 }} onClick={onClearFilters}>
            <X size={11} /> Clear filter
          </button>
        </div>
      )}

      <div className="stream-scroll" ref={scrollRef} onScroll={handleScroll}>
        {(hiddenEarlierCount > 0 || hasOlderMessages) && !isFiltered && visibleMessages.length > 0 && (
          <div className="load-older-bar">
            <button
              type="button"
              className="btn load-older-btn"
              disabled={loadingOlder && hiddenEarlierCount === 0}
              onClick={handleLoadOlderClick}
            >
              <ChevronUp size={13} />
              <span>
                {hiddenEarlierCount > 0
                  ? `展开更早消息（#${renderedMessages[0]?.seq ?? 1} 之前，本地还有 ${hiddenEarlierCount} 条）`
                  : loadingOlder
                    ? "正在加载更早历史..."
                    : `加载更早消息（#${renderedMessages[0]?.seq ?? 1} 之前）`}
              </span>
            </button>
          </div>
        )}
        {visibleMessages.length === 0 ? (
          <div className="empty-stream">
            <MessageSquarePlus size={26} color="var(--signal-accent)" />
            <h3>
              {trimmedQuery
                ? "No Matching Messages"
                : onlyDecisions
                  ? "No Decisions Marked Yet"
                  : `Welcome to #${roomSlug}`}
            </h3>
            {!isFiltered && room.join_code && (
              <div className="empty-join-code mono">
                <KeyRound size={12} />
                <span>房间口令：{room.join_code}</span>
                {room.workspace && <span className="empty-join-ws">· {room.workspace}</span>}
              </div>
            )}
            <p>
              {trimmedQuery
                ? `No messages in #${roomSlug} matched "${trimmedQuery}". Try a shorter commit SHA prefix or keyword.`
                : onlyDecisions
                  ? "Hover any message in the channel and click Mark as Decision to pin key conclusions here."
                  : `复制下方专属入群指令粘贴给 Codex / Claude Code / Antigravity / OMP，AI 会按房间号与口令直达 #${roomSlug}，避免误入其他房间。`}
            </p>
            {isFiltered ? (
              <button type="button" className="btn" onClick={onClearFilters}>
                <X size={13} /> Clear filters
              </button>
            ) : (
              <div style={{ display: "flex", gap: 8, flexWrap: "wrap", justifyContent: "center" }}>
                <button type="button" className="btn btn-primary" onClick={() => void copyQuickJoin()}>
                  {copiedQuickJoin ? <Check size={14} /> : <Copy size={14} />}
                  <span>{copiedQuickJoin ? "已复制入群指令" : `一键复制 #${roomSlug} 入群指令`}</span>
                </button>
                <button type="button" className="btn" onClick={onOpenConnect}>
                  <PlugZap size={14} /> 邀请 / 连接客户端
                </button>
              </div>
            )}
          </div>
        ) : (
          renderedMessages.map((m) => {
            const meta = memberMetaById.get(m.member_id);
            const displayName = meta?.displayName ?? m.author_name;
            const replyTarget = m.reply_to_seq !== undefined ? messageBySeq.get(m.reply_to_seq) : undefined;
            return (
              <MessageRow
                key={m.seq}
                names={names}
                msg={m}
                delivery={deliveryLine(m, seats)}
                displayName={displayName}
                clientType={meta?.clientType ?? ""}
                role={meta?.role ?? ""}
                replyTargetAuthor={replyTarget?.author_name}
                replyTargetPreview={
                  replyTarget
                    ? replyTarget.recalled_at
                      ? "此消息已撤回"
                      : replyTarget.content.slice(0, 90)
                    : undefined
                }
                isMentionMe={humanMentionSeqSet.has(m.seq)}
                flashed={flashSeq === m.seq}
                theme={theme}
                onReply={onReply}
                onToggleDecision={onToggleDecision}
                onEditMessage={onEditMessage}
                onRecallMessage={onRecallMessage}
                onAnswerQuestion={onAnswerQuestion}
                onCancelQuestion={onCancelQuestion}
                onFilterCommit={onFilterCommit}
                onJumpToSeq={jumpToSeq}
                onOpenLightbox={setLightboxAtt}
                onNotify={onNotify}
              />
            );
          })
        )}
      </div>

      {!isFiltered && (playbackQueue.length > 0 || unreadMentions.length > 0 || (!pinnedBottom && visibleMessages.length > 0)) && (
        <div className="stream-floating-dock">
          {playbackQueue.length > 0 ? (
            <div className="mention-player" role="region" aria-label="Mention playback">
              <span className="mention-player-badge mono tabular">
                <AtSign size={12} />
                <span>
                  {playbackIdx + 1}/{playbackQueue.length}
                </span>
              </span>
              {activePlaybackMsg && (
                <button
                  type="button"
                  className="mention-player-preview"
                  title="点击定位到当前提及消息"
                  onClick={() => jumpToSeq(activePlaybackMsg.seq)}
                >
                  <span className="mono">#{activePlaybackMsg.seq}</span>
                  {" · "}
                  <strong>{activePlaybackMsg.author_name}</strong>
                  {activePlaybackPreview ? `：${activePlaybackPreview}` : ""}
                </button>
              )}
              <div className="mention-player-actions">
                <button
                  type="button"
                  className="icon-btn mention-step-btn"
                  disabled={playbackIdx <= 0}
                  title="上一条 @提及"
                  aria-label="Previous mention"
                  onClick={() => stepMention(-1)}
                >
                  <ArrowUp size={13} />
                </button>
                <button
                  type="button"
                  className="btn btn-primary mention-next-btn"
                  onClick={() => stepMention(1)}
                >
                  {playbackIdx + 1 >= playbackQueue.length ? (
                    <>
                      <Check size={12} />
                      <span>看完</span>
                    </>
                  ) : (
                    <>
                      <span>下一条</span>
                      <ArrowDown size={12} />
                    </>
                  )}
                </button>
                <button
                  type="button"
                  className="icon-btn mention-step-btn"
                  title="关闭并全部标记已看"
                  aria-label="Dismiss mentions"
                  onClick={dismissAllMentions}
                >
                  <X size={13} />
                </button>
              </div>
            </div>
          ) : unreadMentions.length > 0 ? (
            <div className="mention-pill-wrap" role="region" aria-label="Unread mentions">
              <button
                type="button"
                className="mention-pill-trigger"
                onClick={() => startMentionPlayback(unreadMentions)}
              >
                <AtSign size={13} />
                <span className="tabular">
                  {unreadMentions.length} 条 @提及 · 点击逐条查看
                </span>
              </button>
              <button
                type="button"
                className="mention-pill-clear"
                title="全部标记已看"
                aria-label="Mark all mentions seen"
                onClick={dismissAllMentions}
              >
                <Check size={12} />
              </button>
            </div>
          ) : null}

          {!pinnedBottom && visibleMessages.length > 0 && (
            <button type="button" className="jump-latest-inline" onClick={scrollToLatest}>
              <ArrowDown size={13} />
              <span>最新 (#{messages[messages.length - 1]?.seq ?? 0})</span>
            </button>
          )}
        </div>
      )}

      {lightboxAtt && (
        <div
          className="lightbox-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label={lightboxAtt.name}
          {...lightboxBackdropDismiss}
        >
          <div className="lightbox-dialog" onClick={(e) => e.stopPropagation()}>
            <div className="lightbox-bar">
              <div style={{ minWidth: 0 }}>
                <div className="lightbox-title">{lightboxAtt.name}</div>
                <div className="lightbox-sub mono">
                  {formatBytes(lightboxAtt.size)}
                  {lightboxAtt.local_path ? ` · ${lightboxAtt.local_path}` : ""}
                </div>
              </div>
              <div style={{ display: "flex", alignItems: "center", gap: 6, flexShrink: 0 }}>
                {lightboxAtt.local_path && (
                  <button
                    type="button"
                    className="btn"
                    style={{ height: 28, fontSize: 12 }}
                    onClick={() => {
                      void navigator.clipboard.writeText(lightboxAtt.local_path!).then(
                        () => onNotify(`已复制路径: ${lightboxAtt.name}`),
                        () => onNotify("Clipboard write unavailable"),
                      );
                    }}
                  >
                    <Copy size={12} />
                    <span>复制路径</span>
                  </button>
                )}
                <a className="btn btn-primary" style={{ height: 28, fontSize: 12, textDecoration: "none" }} href={`${lightboxAtt.url}?download=1`} download={lightboxAtt.name}>
                  <Download size={12} />
                  <span>下载原图</span>
                </a>
                <button type="button" className="icon-btn" aria-label="Close preview" onClick={() => setLightboxAtt(null)}>
                  <X size={16} />
                </button>
              </div>
            </div>
            <div className="lightbox-stage">
              <img src={lightboxAtt.url} alt={lightboxAtt.name} />
            </div>
          </div>
        </div>
      )}
    </div>
  );
});
