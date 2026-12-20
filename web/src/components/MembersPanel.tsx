import React, { useState } from "react";
import {
  BellRing,
  Check,
  Copy,
  FolderGit2,
  Link2,
  Pencil,
  PlugZap,
  Power,
  UserCheck,
  UserX,
  Volume2,
  VolumeX,
  X,
  Zap,
} from "lucide-react";
import {
  type Member,
  type Room,
  buildQuickJoinCommand,
  getClientVisual,
  supportsAutoResume,
} from "../types/domain";
import { deliveryGap, listenerLabel } from "../listener";

const STATUS_LABELS: Record<Member["status"], string> = {
  listening: "监听中",
  working: "工作中",
  thinking: "思考中",
  online: "在线",
  idle: "离开",
  offline: "离线",
};

const STATUS_REASON_LABELS: Record<string, string> = {
  explicit_offline: "主动下线",
  mcp_disconnected: "连接断开",
  left_room: "已离开",
  stale_timeout: "超时失联",
};

interface MembersPanelProps {
  room: Room;
  members: Member[];
  humanNickname: string;
  mobileOpen: boolean;
  onCloseMobile: () => void;
  onUpdateNickname: (nickname: string) => Promise<void>;
  onUpdateMember: (
    memberId: string,
    patch: { display_name?: string; role?: string; muted?: boolean; auto_wake?: boolean; client_type?: string },
  ) => Promise<void>;
  onSetMemberStatus: (memberId: string, status: Member["status"]) => Promise<void>;
  onWakeMember: (memberId: string, force?: boolean) => Promise<void>;
  onRemoveMember: (memberId: string) => Promise<void>;
  onOpenConnect: () => void;
  onNotify: (msg: string) => void;
}

export const MembersPanel: React.FC<MembersPanelProps> = React.memo(({
  room,
  members,
  humanNickname,
  mobileOpen,
  onCloseMobile,
  onUpdateNickname,
  onUpdateMember,
  onSetMemberStatus,
  onWakeMember,
  onRemoveMember,
  onOpenConnect,
  onNotify,
}) => {
  const roomSlug = room.slug;
  const [editingId, setEditingId] = useState<string | null>(null);
  const [wakingId, setWakingId] = useState<string | null>(null);
  const [editName, setEditName] = useState("");
  const [editRole, setEditRole] = useState("");
  const [editingNickname, setEditingNickname] = useState(false);
  const [nicknameDraft, setNicknameDraft] = useState(humanNickname);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  const hasHumanMember = members.some((m) => m.is_human);

  const startEdit = (m: Member) => {
    setEditingId(m.member_id);
    setEditName(m.display_name);
    setEditRole(m.role);
  };

  const saveEdit = async (memberId: string) => {
    if (!editName.trim()) return;
    await onUpdateMember(memberId, {
      display_name: editName.trim(),
      role: editRole.trim(),
    });
    setEditingId(null);
  };

  const saveNickname = async () => {
    const trimmed = nicknameDraft.trim();
    setEditingNickname(false);
    if (trimmed && trimmed !== humanNickname) {
      await onUpdateNickname(trimmed);
    } else {
      setNicknameDraft(humanNickname);
    }
  };

  const copyText = async (key: string, value: string, label: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedKey(key);
      onNotify(`Copied ${label}`);
      window.setTimeout(() => setCopiedKey((prev) => (prev === key ? null : prev)), 1500);
    } catch {
      onNotify("Clipboard write unavailable");
    }
  };

  return (
    <aside className={mobileOpen ? "members-sidebar drawer-open" : "members-sidebar"} aria-label="Participants">
      <div className="sidebar-brand" style={{ minHeight: 54 }}>
        <div style={{ display: "flex", alignItems: "center", gap: 8, minWidth: 0 }}>
          <UserCheck size={15} color="var(--signal-accent)" />
          <div>
            <div className="brand-name" style={{ fontSize: 13 }}>Participants ({members.length})</div>
            <div className="brand-sub">Humans &amp; AI sessions</div>
          </div>
        </div>
        <div className="sidebar-actions">
          <button
            type="button"
            className="btn-ghost mono"
            style={{ fontSize: 11, border: "none", padding: "3px 7px", borderRadius: 4 }}
            onClick={onOpenConnect}
          >
            + 邀请
          </button>
          {mobileOpen && (
            <button
              type="button"
              className="icon-btn"
              onClick={onCloseMobile}
              aria-label="Close participants drawer"
            >
              <X size={14} />
            </button>
          )}
        </div>
      </div>

      <section className="sidebar-section sidebar-members">
        <div className="section-scroll" style={{ paddingTop: 10 }}>
          {/* Your Nickname Card */}
          <div className="member-card" style={{ borderColor: "rgba(56, 189, 248, 0.25)", marginBottom: 10 }}>
            <div className="member-top">
              <div
                className="avatar-badge"
                style={{ color: "#38bdf8", background: "rgba(56, 189, 248, 0.14)" }}
                title="Human participant"
              >
                {humanNickname.slice(0, 2).toUpperCase() || "ME"}
                <span className="status-dot online" title="online" />
              </div>

              <div className="member-identity">
                <div className="member-name-row">
                  <span className="member-name" title={humanNickname}>
                    {humanNickname}
                  </span>
                  <span className="pill" style={{ background: "var(--signal-accent-soft)", color: "var(--signal-accent)" }}>
                    you
                  </span>
                </div>
                <div className="member-sub">
                  <span>human nickname</span>
                  {hasHumanMember && (
                    <>
                      <span>·</span>
                      <span className="member-status-label online">active</span>
                    </>
                  )}
                </div>
              </div>

              <button
                type="button"
                className="icon-btn"
                title="Change your display nickname"
                aria-label="Edit nickname"
                onClick={() => {
                  setNicknameDraft(humanNickname);
                  setEditingNickname((prev) => !prev);
                }}
              >
                <Pencil size={13} />
              </button>
            </div>

            {editingNickname && (
              <form
                className="member-edit-form"
                onSubmit={(e) => {
                  e.preventDefault();
                  void saveNickname();
                }}
              >
                <input
                  className="input"
                  value={nicknameDraft}
                  onChange={(e) => setNicknameDraft(e.target.value)}
                  placeholder="Your chat nickname (e.g. Haku)"
                  maxLength={48}
                  autoFocus
                />
                <div style={{ display: "flex", justifyContent: "flex-end", gap: 6 }}>
                  <button type="button" className="btn" onClick={() => setEditingNickname(false)}>
                    Cancel
                  </button>
                  <button type="submit" className="btn btn-primary">
                    Save
                  </button>
                </div>
              </form>
            )}
          </div>

          <div className="section-header" style={{ padding: "4px 4px 6px" }}>
            <span>Joined in #{roomSlug}</span>
          </div>

          {members.filter((m) => !m.is_human).length === 0 ? (
            <div style={{ padding: "14px 10px", fontSize: 12, color: "var(--ink-tertiary)", textAlign: "center" }}>
              No AI agents bound to <code>#{roomSlug}</code> yet.
              <div style={{ marginTop: 8, display: "flex", flexDirection: "column", gap: 6, alignItems: "center" }}>
                <button
                  type="button"
                  className="btn btn-primary"
                  onClick={() => void copyText("empty-join", buildQuickJoinCommand(room), `#${roomSlug} 入群指令`)}
                >
                  {copiedKey === "empty-join" ? <Check size={13} /> : <Copy size={13} />}
                  <span>复制 #{roomSlug} 入群指令</span>
                </button>
                <button type="button" className="btn" onClick={onOpenConnect}>
                  <PlugZap size={13} /> 邀请 / 配置客户端
                </button>
              </div>
            </div>
          ) : (
            members
              .filter((m) => !m.is_human)
              .map((m) => {
                const vis = getClientVisual(m.client_type, false);
                const isEditing = editingId === m.member_id;
                const deliveredSeq = m.last_delivered_seq ?? m.last_read_seq;
                const cursorSummary = `read #${m.last_read_seq} · delivered #${deliveredSeq}`;
                const statusReasonLabel =
                  (m.status === "offline" || m.status === "idle") && m.status_reason
                    ? STATUS_REASON_LABELS[m.status_reason] ?? m.status_reason
                    : "";
                const listener = listenerLabel(m);
                const gap = deliveryGap(m);
                const staleNote =
                  m.status_reason === "stale_timeout"
                    ? "Last activity records what the Hub observed. Check the client's wait and notification history to find when it stopped responding."
                    : "";
                const effectiveStatus: Member["status"] =
                  m.status === "listening" && m.listener_active === false ? "online" : m.status;
                const effectiveStatusLabel = STATUS_LABELS[effectiveStatus] ?? m.status;
                const statusTooltip = `${effectiveStatusLabel}${statusReasonLabel ? ` · ${statusReasonLabel}` : ""} (${m.status}) · ${cursorSummary}${m.last_seen_at ? ` · last_seen ${m.last_seen_at}` : ""}${listener ? ` · ${listener.detail}` : ""}${gap ? ` · ${gap}` : ""}${staleNote ? ` · ${staleNote}` : ""}`;

                return (
                  <div
                    key={m.member_id}
                    className={m.status === "offline" ? "member-card offline" : "member-card"}
                  >
                    <div className="member-top">
                      <div
                        className="avatar-badge"
                        style={{ color: vis.color, background: vis.bg }}
                        title={vis.label}
                      >
                        {vis.monogram}
                        <span className={`status-dot ${effectiveStatus}`} title={`${effectiveStatus} · ${cursorSummary}`} />
                      </div>

                      <div className="member-identity">
                        <div className="member-head-row">
                          <div className="member-name-row">
                            <span className="member-name" title={m.display_name}>
                              {m.display_name}
                            </span>
                            {m.muted && <span className="pill pill-muted">muted</span>}
                          </div>

                          <div className="member-controls">
                            <button
                              type="button"
                              className="icon-btn"
                              title="Rename / edit role"
                              aria-label={`Edit ${m.display_name}`}
                              onClick={() => (isEditing ? setEditingId(null) : startEdit(m))}
                            >
                              <Pencil size={13} />
                            </button>
                            <button
                              type="button"
                              className="icon-btn"
                              title={m.muted ? "Unmute agent" : "Mute agent"}
                              aria-label={m.muted ? `Unmute ${m.display_name}` : `Mute ${m.display_name}`}
                              onClick={() => void onUpdateMember(m.member_id, { muted: !m.muted })}
                            >
                              {m.muted ? <VolumeX size={13} color="var(--signal-paused)" /> : <Volume2 size={13} />}
                            </button>
                            {m.status !== "offline" && (
                              <button
                                type="button"
                                className="icon-btn"
                                title="设为离线：立即断开其监听，群内发消息/记笔记不会唤醒它"
                                aria-label={`Set ${m.display_name} offline`}
                                onClick={() => void onSetMemberStatus(m.member_id, "offline")}
                              >
                                <Power size={13} />
                              </button>
                            )}
                            <button
                              type="button"
                              className="icon-btn"
                              title="Remove from room"
                              aria-label={`Remove ${m.display_name}`}
                              onClick={() => void onRemoveMember(m.member_id)}
                            >
                              <UserX size={13} />
                            </button>
                          </div>
                        </div>

                        <div className="member-sub">
                          <span className="member-status-wrap" title={statusTooltip}>
                            <span className={`member-status-label ${effectiveStatus}`}>
                              {effectiveStatusLabel}
                              {statusReasonLabel ? ` · ${statusReasonLabel}` : ""}
                            </span>
                          </span>
                          {listener && (
                            <>
                              <span className="member-sub-sep" aria-hidden="true">·</span>
                              <span
                                className="member-listener-pill"
                                data-listener={listener.tone}
                                title={listener.detail}
                              >
                                {listener.label}
                              </span>
                            </>
                          )}
                          {gap && (
                            <>
                              <span className="member-sub-sep" aria-hidden="true">·</span>
                              <span className="member-delivery-gap" title={gap}>
                                Delivered #{deliveredSeq} &gt; read #{m.last_read_seq}
                              </span>
                            </>
                          )}
                          <span className="member-sub-sep" aria-hidden="true">·</span>
                          <span className="member-role" title={m.role || vis.label}>
                            {m.role || vis.label}
                          </span>
                        </div>
                      </div>
                    </div>

                    {(m.conversation_ref || m.workspace) && (
                      <div className="member-bindings">
                        {m.conversation_ref && (
                          <div className="binding-row" title={`Conversation: ${m.conversation_ref}`}>
                            <Link2 size={11} style={{ flexShrink: 0 }} />
                            <span className="binding-val">{m.conversation_ref}</span>
                            <button
                              type="button"
                              className="icon-btn"
                              style={{ width: 20, height: 20 }}
                              title="Copy conversation ref"
                              onClick={() => void copyText(`conv:${m.member_id}`, m.conversation_ref, "conversation ref")}
                            >
                              {copiedKey === `conv:${m.member_id}` ? <Check size={11} /> : <Copy size={11} />}
                            </button>
                          </div>
                        )}
                        {m.workspace && (
                          <div className="binding-row" title={`Workspace: ${m.workspace}`}>
                            <FolderGit2 size={11} style={{ flexShrink: 0 }} />
                            <span className="binding-val">{m.workspace}</span>
                            <button
                              type="button"
                              className="icon-btn"
                              style={{ width: 20, height: 20 }}
                              title="Copy workspace path"
                              onClick={() => void copyText(`ws:${m.member_id}`, m.workspace, "workspace path")}
                            >
                              {copiedKey === `ws:${m.member_id}` ? <Check size={11} /> : <Copy size={11} />}
                            </button>
                          </div>
                        )}
                      </div>
                    )}

                    {supportsAutoResume(m.client_type) && m.conversation_ref && (
                      <div className="member-wake-row">
                        <button
                          type="button"
                          className={m.auto_wake ? "member-wake-btn active" : "member-wake-btn"}
                          title={
                            m.auto_wake
                              ? m.status === "offline"
                                ? "已开启自动唤醒，但成员当前离线——群内消息与笔记不会唤醒它"
                                  : "收到提及或未指定他人的人类消息时，按所选模式唤醒空闲成员"
                              : "点击开启回合结束后自动续接唤醒（适合 Codex CLI / Claude Code / Antigravity CLI agy；Antigravity 桌面端请用后台 wait 监听；Codex Desktop 请在当前回合前台值守或勾选下方独立群聊会话）"
                          }
                          onClick={() => void onUpdateMember(m.member_id, { auto_wake: !m.auto_wake })}
                        >
                          <Zap size={11} />
                          <span>{m.auto_wake ? (m.status === "offline" ? "自动唤醒：休眠" : "自动唤醒：开") : "自动唤醒：关"}</span>
                        </button>
                        <button
                          type="button"
                          className="member-wake-btn"
                          disabled={wakingId === m.member_id || m.muted}
                          title={
                            m.client_type === "codex-worker"
                              ? "检查独立 Codex 会话是否可用，不接管桌面聊天"
                              : m.status === "offline"
                              ? `${m.display_name} 当前已离线（发消息不会打扰）；点击可强行尝试恢复 CLI 会话 (${m.conversation_ref})`
                              : `立即按原会话 ID (${m.conversation_ref}) 续接唤醒 ${m.display_name}`
                          }
                          onClick={() => {
                            setWakingId(m.member_id);
                            void onWakeMember(m.member_id, m.status === "offline").finally(() =>
                              setWakingId((cur) => (cur === m.member_id ? null : cur)),
                            );
                          }}
                        >
                          <BellRing size={11} />
                          <span>{wakingId === m.member_id ? "唤醒中..." : m.status === "offline" ? "强制唤醒" : "立即唤醒"}</span>
                        </button>
                      </div>
                    )}

                    {(m.client_type === "codex" || m.client_type === "codex-worker") && m.conversation_ref && (
                      <label className="member-worker-choice">
                        <input
                          type="checkbox"
                          checked={m.client_type === "codex-worker"}
                          disabled={!m.workspace || m.status === "working" || m.status === "thinking"}
                          onChange={(e) => void onUpdateMember(m.member_id, {
                            client_type: e.currentTarget.checked ? "codex-worker" : "codex",
                          })}
                        />
                        <span>使用独立群聊会话<small>桌面可保持打开。独立上下文，按 CLI 账户计费。</small></span>
                      </label>
                    )}

                    {isEditing && (
                      <form
                        className="member-edit-form"
                        onSubmit={(e) => {
                          e.preventDefault();
                          void saveEdit(m.member_id);
                        }}
                      >
                        <input
                          className="input"
                          value={editName}
                          onChange={(e) => setEditName(e.target.value)}
                          placeholder="Display name"
                          autoFocus
                        />
                        <input
                          className="input"
                          value={editRole}
                          onChange={(e) => setEditRole(e.target.value)}
                          placeholder="Role (e.g. reviewer, lead)"
                        />
                        <div style={{ display: "flex", justifyContent: "flex-end", gap: 6 }}>
                          <button type="button" className="btn" onClick={() => setEditingId(null)}>
                            Cancel
                          </button>
                          <button type="submit" className="btn btn-primary">
                            Save
                          </button>
                        </div>
                      </form>
                    )}
                  </div>
                );
              })
          )}
        </div>
      </section>
    </aside>
  );
});
