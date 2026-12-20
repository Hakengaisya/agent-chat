import React, { useEffect, useState } from "react";
import {
  Archive,
  ArchiveRestore,
  AtSign,
  Check,
  CheckCircle2,
  ChevronDown,
  Copy,
  Download,
  FolderGit2,
  KeyRound,
  ListChecks,
  Pause,
  Pencil,
  Play,
  RotateCcw,
  Search,
  Settings,
  UserPlus,
  Users,
  X,
} from "lucide-react";
import { type ReplyMode, type Room, buildQuickJoinCommand } from "../types/domain";
import { replyMode, replyModeText, replyModes } from "../replyMode";

interface RoomHeaderProps {
  room: Room;
  decisionCount: number;
  mentionCount: number;
  unreadMentionCount: number;
  memberCount: number;
  onlyDecisions: boolean;
  searchQuery: string;
  onSearchQueryChange: (q: string) => void;
  onToggleOnlyDecisions: () => void;
  onReplayMentions: () => void;
  onTogglePause: () => Promise<void>;
  onToggleArchive: () => Promise<void>;
  onUpdateReplyMode: (mode: ReplyMode) => Promise<void>;
  onResetTurns: () => Promise<void>;
  onUpdateTurnLimit: (limit: number) => Promise<void>;
  onUpdateTitle: (title: string) => Promise<void>;
  onUpdateTopic: (topic: string) => Promise<void>;
  onUpdateWorkspace: (workspace: string) => Promise<void>;
  onExportMarkdown: () => Promise<void>;
  onOpenConnect: () => void;
  onOpenChannelSettings: () => void;
  onOpenMobileMembers: () => void;
  onNotify: (msg: string) => void;
}

function ReplyModeControl({
  room,
  save,
}: {
  room: Room;
  save: (mode: ReplyMode) => Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  // Keep the chosen mode visible while saving; once settled, the room's saved value applies again
  // so a failed request reverts automatically.
  const [saving, setSaving] = useState<ReplyMode>();
  const mode = saving ?? replyMode(room);
  const { label, hint } = replyModeText[mode];

  useEffect(() => {
    setOpen(false);
  }, [room.slug]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setOpen(false);
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [open]);

  const choose = async (next: ReplyMode) => {
    setOpen(false);
    if (next === mode) return;
    setSaving(next);
    await save(next);
    setSaving(undefined);
  };

  return (
    <div className="reply-mode">
      <button
        type="button"
        className="btn reply-mode-btn"
        title={hint}
        disabled={Boolean(saving)}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={`Unaddressed messages: ${label}`}
        onClick={() => setOpen((v) => !v)}
      >
        <span className="reply-mode-caption">Unaddressed:</span>
        <span>{label}</span>
        <ChevronDown size={12} />
      </button>
      {open && (
        <>
          <button
            type="button"
            className="reply-mode-cover"
            aria-label="Dismiss menu"
            onClick={() => setOpen(false)}
          />
          <div className="reply-mode-menu" role="menu" aria-label="Unaddressed messages">
            {replyModes.map((m) => (
              <button
                key={m}
                type="button"
                role="menuitemradio"
                aria-checked={m === mode}
                onClick={() => void choose(m)}
              >
                <strong>{replyModeText[m].label}</strong>
                <small>{replyModeText[m].hint}</small>
              </button>
            ))}
          </div>
        </>
      )}
    </div>
  );
}

export const RoomHeader: React.FC<RoomHeaderProps> = React.memo(({
  room,
  decisionCount,
  mentionCount,
  unreadMentionCount,
  memberCount,
  onlyDecisions,
  searchQuery,
  onSearchQueryChange,
  onToggleOnlyDecisions,
  onReplayMentions,
  onTogglePause,
  onToggleArchive,
  onUpdateReplyMode,
  onResetTurns,
  onUpdateTurnLimit,
  onUpdateTitle,
  onUpdateTopic,
  onUpdateWorkspace,
  onExportMarkdown,
  onOpenConnect,
  onOpenChannelSettings,
  onOpenMobileMembers,
  onNotify,
}) => {
  const [editingTitle, setEditingTitle] = useState(false);
  const [titleDraft, setTitleDraft] = useState(room.title);
  const [editingTopic, setEditingTopic] = useState(false);
  const [topicDraft, setTopicDraft] = useState(room.topic);
  const [editingWorkspace, setEditingWorkspace] = useState(false);
  const [workspaceDraft, setWorkspaceDraft] = useState(room.workspace ?? "");
  const [editingLimit, setEditingLimit] = useState(false);
  const [limitDraft, setLimitDraft] = useState(String(room.max_auto_turns));
  const [copiedJoin, setCopiedJoin] = useState(false);

  useEffect(() => {
    setTitleDraft(room.title);
    setTopicDraft(room.topic);
    setWorkspaceDraft(room.workspace ?? "");
    setLimitDraft(String(room.max_auto_turns));
    setEditingTitle(false);
    setEditingTopic(false);
    setEditingWorkspace(false);
    setEditingLimit(false);
    setCopiedJoin(false);
  }, [room.slug, room.title, room.topic, room.workspace, room.max_auto_turns]);

  const capped = room.max_auto_turns > 0 && room.auto_turns_used >= room.max_auto_turns;

  const commitTitle = async () => {
    setEditingTitle(false);
    const trimmed = titleDraft.trim();
    if (trimmed && trimmed !== room.title) {
      await onUpdateTitle(trimmed);
    } else {
      setTitleDraft(room.title);
    }
  };

  const commitTopic = async () => {
    setEditingTopic(false);
    if (topicDraft.trim() !== room.topic) {
      await onUpdateTopic(topicDraft.trim());
    }
  };

  const commitWorkspace = async () => {
    setEditingWorkspace(false);
    const trimmed = workspaceDraft.trim();
    if (trimmed !== (room.workspace ?? "")) {
      await onUpdateWorkspace(trimmed);
    }
  };

  const copyQuickJoin = async () => {
    try {
      await navigator.clipboard.writeText(buildQuickJoinCommand(room));
      setCopiedJoin(true);
      onNotify(
        room.join_code
          ? `已复制 #${room.slug} 入群指令（口令 ${room.join_code}）`
          : `已复制 #${room.slug} 入群指令`,
      );
      window.setTimeout(() => setCopiedJoin(false), 1600);
    } catch {
      onNotify("Clipboard write unavailable");
    }
  };

  const commitLimit = async () => {
    setEditingLimit(false);
    const parsed = Number.parseInt(limitDraft, 10);
    if (!Number.isNaN(parsed) && parsed >= 0 && parsed <= 1000 && parsed !== room.max_auto_turns) {
      await onUpdateTurnLimit(parsed);
    } else {
      setLimitDraft(String(room.max_auto_turns));
    }
  };

  return (
    <>
      <header className="room-header">
        <div className="room-header-left">
          <div className="room-title-row">
            <span className="room-header-slug">#{room.slug}</span>
            {editingTitle ? (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void commitTitle();
                }}
              >
                <input
                  className="input"
                  style={{ padding: "2px 8px", fontSize: 13, width: 210 }}
                  value={titleDraft}
                  onChange={(e) => setTitleDraft(e.target.value)}
                  onBlur={() => void commitTitle()}
                  placeholder="Channel title..."
                  maxLength={80}
                  autoFocus
                />
              </form>
            ) : (
              <span
                className="room-header-title"
                onClick={() => setEditingTitle(true)}
                title="Click to rename channel title"
              >
                {room.title}
                <Pencil size={11} style={{ marginLeft: 5, opacity: 0.5, verticalAlign: "middle" }} />
              </span>
            )}
            {room.join_code && (
              <button
                type="button"
                className={copiedJoin ? "room-join-pill copied mono" : "room-join-pill mono"}
                onClick={() => void copyQuickJoin()}
                title={`点击一键复制 #${room.slug} 专属入群指令（口令 ${room.join_code}）`}
              >
                <KeyRound size={11} />
                <span>{room.join_code}</span>
                {copiedJoin ? <Check size={11} /> : <Copy size={11} />}
              </button>
            )}
            {room.channel_type === "roadmap" && (
              <span className="pill">
                <ListChecks size={10} />
                <span>Roadmap</span>
              </span>
            )}
            {room.archived && (
              <span className="pill pill-muted">Archived</span>
            )}
          </div>
          <div className="room-meta-row">
            {editingTopic ? (
              <form
                style={{ flex: 1, minWidth: 160 }}
                onSubmit={(e) => {
                  e.preventDefault();
                  void commitTopic();
                }}
              >
                <input
                  className="input"
                  style={{ padding: "3px 8px", fontSize: 12 }}
                  value={topicDraft}
                  onChange={(e) => setTopicDraft(e.target.value)}
                  onBlur={() => void commitTopic()}
                  placeholder="Set channel topic / brief..."
                  autoFocus
                />
              </form>
            ) : (
              <div
                className="room-topic"
                onClick={() => setEditingTopic(true)}
                title="Click to edit channel topic / brief"
              >
                {room.topic || "Click to set a channel topic or discussion brief..."}
              </div>
            )}

            {editingWorkspace ? (
              <form
                style={{ display: "inline-flex", alignItems: "center", gap: 4 }}
                onSubmit={(e) => {
                  e.preventDefault();
                  void commitWorkspace();
                }}
              >
                <input
                  className="input mono"
                  style={{ padding: "2px 7px", fontSize: 11.5, width: 230 }}
                  value={workspaceDraft}
                  onChange={(e) => setWorkspaceDraft(e.target.value)}
                  onBlur={() => void commitWorkspace()}
                  placeholder="输入项目工作区目录（留空则解绑）"
                  maxLength={512}
                  autoFocus
                />
              </form>
            ) : (
              <button
                type="button"
                className={room.workspace ? "room-ws-chip bound mono" : "room-ws-chip"}
                onClick={() => {
                  setWorkspaceDraft(room.workspace ?? room.workspaces?.[0] ?? "");
                  setEditingWorkspace(true);
                }}
                title={
                  room.workspace
                    ? `已绑定工作区：${room.workspace}（点击修改或清空；非该目录 AI 误入将被拦截）`
                    : room.workspaces && room.workspaces.length > 0
                      ? `当前成员工作区：${room.workspaces.join(" · ")}（点击设为房间绑定工作区以开启防误入）`
                      : "点击绑定项目工作区目录，自动匹配并防止其他项目 AI 误入"
                }
              >
                <FolderGit2 size={11} />
                <span className="room-ws-text">
                  {room.workspace ? room.workspace : "绑定工作区"}
                </span>
              </button>
            )}
          </div>
        </div>

        <div className="room-header-right">
          {room.channel_type !== "roadmap" && (
            <>
              {/* Search / Commit Lookup */}
              <div className="header-search-wrap">
                <Search size={13} className="header-search-icon" />
                <input
                  type="text"
                  className="header-search-input"
                  placeholder="Commit SHA / search..."
                  value={searchQuery}
                  onChange={(e) => onSearchQueryChange(e.target.value)}
                  aria-label="Search messages or commit SHA"
                />
                {searchQuery && (
                  <button
                    type="button"
                    className="header-search-clear"
                    onClick={() => onSearchQueryChange("")}
                    aria-label="Clear search"
                  >
                    <X size={12} />
                  </button>
                )}
              </div>

              {/* Auto-turn Guardrail Meter */}
              <div className={capped ? "turn-gauge capped tabular" : "turn-gauge tabular"} title="Consecutive AI turns without human input">
                {editingLimit ? (
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      void commitLimit();
                    }}
                  >
                    <input
                      type="number"
                      min={0}
                      max={1000}
                      value={limitDraft}
                      onChange={(e) => setLimitDraft(e.target.value)}
                      onBlur={() => void commitLimit()}
                      style={{
                        width: 48,
                        background: "var(--room-well)",
                        border: "1px solid var(--signal-accent)",
                        borderRadius: 4,
                        padding: "1px 4px",
                        fontSize: 11.5,
                      }}
                      autoFocus
                    />
                  </form>
                ) : (
                  <button
                    type="button"
                    className="btn-ghost mono tabular"
                    style={{ border: "none", padding: 0, fontSize: 11.5 }}
                    onClick={() => setEditingLimit(true)}
                    title="Click to edit max_auto_turns (0 = unlimited)"
                  >
                    AI {room.auto_turns_used}/{room.max_auto_turns === 0 ? "∞" : room.max_auto_turns}
                  </button>
                )}
                {room.auto_turns_used > 0 && (
                  <button
                    type="button"
                    className="icon-btn"
                    style={{ width: 20, height: 20 }}
                    title="Reset AI turn counter to 0"
                    onClick={() => void onResetTurns()}
                  >
                    <RotateCcw size={11} />
                  </button>
                )}
                <button
                  type="button"
                  className="icon-btn"
                  style={{ width: 20, height: 20 }}
                  title="打开统一频道与轮数设定"
                  aria-label="Open channel settings"
                  onClick={onOpenChannelSettings}
                >
                  <Settings size={11} />
                </button>
              </div>

              {mentionCount > 0 && (
                <button
                  type="button"
                  className={unreadMentionCount > 0 ? "btn btn-mention-hdr has-unread" : "btn btn-mention-hdr"}
                  onClick={onReplayMentions}
                  title={
                    unreadMentionCount > 0
                      ? `${unreadMentionCount} 条未读 @提及（共 ${mentionCount} 条）— 点击逐条查看`
                      : `回放本频道全部 ${mentionCount} 条 @提及`
                  }
                >
                  <AtSign size={13} />
                  <span className="tabular">
                    {unreadMentionCount > 0 ? `${unreadMentionCount}` : mentionCount}
                  </span>
                </button>
              )}

              <button
                type="button"
                className={onlyDecisions ? "btn btn-active-filter" : "btn"}
                onClick={onToggleOnlyDecisions}
                title="Filter messages marked as Decision"
              >
                <CheckCircle2 size={14} />
                <span className="tabular">Decisions ({decisionCount})</span>
              </button>

              <ReplyModeControl key={room.slug} room={room} save={onUpdateReplyMode} />

              <button
                type="button"
                className={room.paused ? "btn btn-danger" : "btn"}
                onClick={() => void onTogglePause()}
              >
                {room.paused ? <Play size={14} /> : <Pause size={14} />}
                <span>{room.paused ? "Resume" : "Pause"}</span>
              </button>
            </>
          )}

          {room.slug !== "general" && (
            <button
              type="button"
              className="btn"
              onClick={() => void onToggleArchive()}
              title={room.archived ? "Restore channel from archive" : "Archive finished channel"}
            >
              {room.archived ? <ArchiveRestore size={14} /> : <Archive size={14} />}
              <span>{room.archived ? "Unarchive" : "Archive"}</span>
            </button>
          )}

          <button
            type="button"
            className="btn"
            onClick={() => void onExportMarkdown()}
            title="Export room transcript as Markdown"
          >
            <Download size={14} />
            <span>Export</span>
          </button>

          <button
            type="button"
            className="btn mobile-members-btn"
            onClick={onOpenMobileMembers}
            title="Show participants"
          >
            <Users size={14} />
            <span className="tabular">{memberCount}</span>
          </button>

          <button
            type="button"
            className="btn btn-primary"
            onClick={onOpenConnect}
            title={`邀请 AI 加入 #${room.slug} 或查看 MCP 配置`}
          >
            <UserPlus size={14} />
            <span>邀请 / 连接</span>
          </button>
        </div>
      </header>

      {room.archived && (
        <div className="guardrail-banner" style={{ background: "var(--room-surface)", borderBottom: "1px solid var(--hairline)" }}>
          <span>
            <strong>Archived Channel:</strong> This discussion has been archived for reference. Unarchive it anytime to resume active work.
          </span>
          <button type="button" className="btn" onClick={() => void onToggleArchive()}>
            <ArchiveRestore size={13} /> Unarchive
          </button>
        </div>
      )}

      {room.channel_type !== "roadmap" && room.paused && (
        <div className="guardrail-banner paused">
          <span>
            <strong>Channel Paused:</strong> All AI posting is frozen so you can summarize conclusions. Human messages remain enabled.
          </span>
          <button type="button" className="btn btn-danger" onClick={() => void onTogglePause()}>
            <Play size={13} /> Resume Agents
          </button>
        </div>
      )}

      {room.channel_type !== "roadmap" && !room.paused && capped && (
        <div className="guardrail-banner capped">
          <span>
            <strong>Auto-Turn Limit Reached ({room.auto_turns_used}/{room.max_auto_turns}):</strong> AI agents are paused until you post a message or reset the counter.
          </span>
          <button type="button" className="btn" onClick={() => void onResetTurns()}>
            <RotateCcw size={13} /> Reset Turn Budget
          </button>
        </div>
      )}
    </>
  );
});
