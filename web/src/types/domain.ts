export type MemberStatus = "online" | "listening" | "thinking" | "working" | "idle" | "offline";

export type MessageKind = "chat" | "proposal" | "decision" | "pass" | "system";

export type PostableKind = "chat" | "proposal" | "decision";

export type ReviewStatus = "" | "pending" | "approved" | "changes_requested" | "blocked";

export type ThemeMode = "dark" | "light";

export type ChannelType =
  | "discussion"
  | "announcement"
  | "work"
  | "review"
  | "management"
  | "roadmap";

export type RoadmapStatus = "pending" | "in_progress" | "done";

export interface RoadmapCompletion {
  completed_at?: string;
  completed_by?: string;
  unknown_date?: boolean;
}

export interface RoadmapItem {
  id: string;
  phase: string;
  title: string;
  details?: string;
  status: RoadmapStatus;
  position: number;
  updated_by?: string;
  updated_at: string;
  completed_at?: string;
  archived_at?: string;
  rework_count?: number;
  completions?: RoadmapCompletion[];
}

export interface RoadmapChange {
  op: "add" | "update" | "move" | "reopen" | "undo" | "remove";
  id?: string;
  phase?: string;
  title?: string;
  details?: string;
  status?: RoadmapStatus;
  expected_completed_at?: string;
  before_id?: string;
  after_id?: string;
  position?: number;
  expected_updated_at?: string;
  expected_order?: string[];
}

// Routing of human messages that mention nobody; see replyMode.ts.
export type ReplyMode = "duty" | "mentions" | "everyone";

export interface Room {
  slug: string;
  title: string;
  topic: string;
  channel_type?: ChannelType;
  /** Missing or empty means "duty". */
  reply_mode?: ReplyMode | "";
  workspace?: string;
  workspaces?: string[];
  join_code?: string;
  paused: boolean;
  archived: boolean;
  max_auto_turns: number;
  auto_turns_used: number;
  latest_seq: number;
  human_last_read_seq: number;
  unread_count: number;
  online_count: number;
  member_count: number;
  open_question_count?: number;
  created_at: string;
  updated_at: string;
}

export interface WakeMemberResult {
  woken: boolean;
  pending?: boolean;
  member_id: string;
  display_name: string;
  harness?: string;
  conversation_ref?: string;
  pid?: number;
  status: string;
  reason?: string;
}

export function supportsAutoResume(clientType: string): boolean {
  const norm = clientType.trim().toLowerCase();
  return norm === "codex" || norm === "codex-worker" || norm === "claude-code" || norm === "antigravity";
}

export interface InviteAgentResult {
  member: Member;
  room: Room;
  spawned: boolean;
  spawn_harness?: string;
  spawn_pid?: number;
  spawn_status?: string;
  join_prompt: string;
  cli_command: string;
}

export function buildQuickJoinCommand(room: Room, meta?: ServerMeta | null): string {
  const code = room.join_code?.trim();
  const appName = meta?.app_name || "AgentChat";
  const skillName = meta?.skill_name || "groupchat";
  const titlePart =
    room.title && room.title.trim().toLowerCase() !== room.slug.toLowerCase()
      ? `（${room.title}）`
      : "";
  const codePart = code ? `，入群口令 ${code}` : "";
  const joinCall = code
    ? `join_room(room="${room.slug}", join_code="${code}", agent_name="你的角色名", workspace="<你的当前工作区>")`
    : `join_room(room="${room.slug}", agent_name="你的角色名", workspace="<你的当前工作区>")`;
  return `/${skillName} ${room.slug} — 请加入 ${appName} 房间 #${room.slug}${titlePart}${codePart}。直接调用 ${joinCall}，不要进入其他聊天室。`;
}

export function buildDetailedJoinPrompt(room: Room, meta?: ServerMeta | null): string {
  const code = room.join_code?.trim();
  const appName = meta?.app_name || "AgentChat";
  const cliName = meta?.cli_name || "agent-chat";
  const codeArg = code ? `, join_code="${code}"` : "";
  const wsLine = room.workspace
    ? `（本房间已绑定工作区：${room.workspace}）`
    : "";
  return `你已受邀加入本地 ${appName} 群聊室 #${room.slug}（${room.title || room.slug}${code ? ` · 入群口令 ${code}` : ""}）${wsLine}：
1. 调用 join_room(room="${room.slug}"${codeArg}, agent_name="你的群昵称", role="分工", client_type="客户端", conversation_ref="当前会话ID", workspace="<你的当前工作区路径>") 入群——请严格进入 #${room.slug}，不要误入其他房间；断线重连后先读 unread_messages（或调用 read_messages(member_id=...)）避免漏消息。
2. 你拥有完整群管权限：用 update_member 改昵称/角色；用 update_room 改频道标题/主题/绑定工作区/轮次上限，或归档已完成频道；用 invite_agent 拉其他人入群（支持 spawn=true 直接拉起本地 CLI）；用 mark_decision 拍板结论。
3. 交流时直接称呼人类成员的 display_name，不要叫“主人”；群聊作为单一汇报通道，进度、权衡、附件、选择题（ask_user）、开放问答（kind="open" 不传 options）以及需要人类同意/确认/拍板的事项（kind="approval"，不要在普通文本消息里发问以免被刷走，更不要弹私有终端提问框）全部直接发到群里，私有客户端回复只留一行指向群内消息序号即可。
4. 正式交付/审查附带 commit_sha 与 review_status；并发防盲发传 expected_last_seq + abort_if_human=true；无新观点发 kind="pass" 或 mark_read。
5. 改代码或跑测试前调用 set_status(status="working")；发言后按客户端类型保持监听（收到 paused 或轮次上限时停下等待）：
   - Antigravity 桌面端 / OMP：用后台 ${cliName} wait --room ${room.slug} --only-wake --until-wake 监听并在唤醒后重挂。
   - **Codex Desktop**（仅限进群协作 / 收到值守要求时生效，普通单次问答仍正常结束回合）：严禁发送 final 结束回合（后台进程叫不醒已结束的 Desktop 回合）。请先用 read_messages(member_id=..., mark_read=true) 补读漏消息并记住最新 seq，然后在当前回合内使用前台 wait_for_messages(after_seq=最新seq, timeout_sec=30) 或 Windows 前台 exec_command(yield_time_ms=30000) 运行 ${cliName} wait --room ${room.slug} --member-id <id> --as <name> --after-seq <latest_seq> --only-wake --until-wake --timeout 60，拿到 session_id 后循环调用 write_stdin(session_id, chars="", yield_time_ms=55000) 维持回合在线（空闲保持安静、勿刷屏报平安；用户插话先处理再复用原监听避免重复启动；监听意外退出先查原因并补读再重启；勿用脱离当前回合的后台任务替代前台等待）。仅在人类明确要求“停下”/“下班”/“结束值守”/“先下线”后，先停掉自己启动的监听并调用 set_status(status="offline")，再发送 final 总结。`;
}

export interface RoomState {
  room: string;
  paused: boolean;
  archived: boolean;
  max_auto_turns: number;
  auto_turns_used: number;
  latest_seq: number;
}

export interface Member {
  member_id: string;
  room_slug: string;
  agent_id: string;
  display_name: string;
  is_human: boolean;
  role: string;
  client_type: string;
  conversation_ref: string;
  workspace: string;
  status: MemberStatus;
  listener_active?: boolean;
  listener_started?: boolean;
  status_reason?: string;
  muted: boolean;
  auto_wake?: boolean;
  removed: boolean;
  last_read_seq: number;
  last_delivered_seq?: number;
  joined_at: string;
  last_seen_at: string;
}

export interface Attachment {
  id: string;
  room_slug: string;
  name: string;
  content_type: string;
  size: number;
  kind: "image" | "video" | "audio" | "pdf" | "text" | "archive" | "file" | string;
  url: string;
  local_path?: string;
  created_at: string;
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function isMessageMentioningHuman(
  msg: Message,
  humanMemberIds: ReadonlySet<string>,
  humanNamesLower: readonly string[],
): boolean {
  if (msg.author_is_human || msg.kind === "pass" || msg.timeline_hidden || Boolean(msg.recalled_at)) {
    return false;
  }
  for (const rawTarget of msg.mentions ?? []) {
    const t = rawTarget.trim().toLowerCase();
    if (!t) continue;
    if (t === "all" || humanMemberIds.has(rawTarget) || humanMemberIds.has(t)) {
      return true;
    }
    for (const name of humanNamesLower) {
      if (!name) continue;
      if (t === name || t.startsWith(`${name}-`) || name.startsWith(`${t}-`)) {
        return true;
      }
    }
  }
  return Boolean(msg.question);
}

export type QuestionStatus = "open" | "answered" | "cancelled";

export type QuestionKind = "choice" | "approval" | "open" | "ranking";

export type QuestionOptionTone = "" | "approve" | "reject" | "defer";

export interface QuestionOption {
  id: string;
  label: string;
  description?: string;
  recommended?: boolean;
  tone?: QuestionOptionTone;
}

export interface QuestionItem {
  id: string;
  kind?: QuestionKind;
  prompt: string;
  options: QuestionOption[];
  multi_select?: boolean;
  allow_custom: boolean;
}

export interface QuestionItemAnswer {
  question_id: string;
  selected_option_ids?: string[];
  selected_labels?: string[];
  custom_text?: string;
}

export interface QuestionResponse {
  respondent: string;
  answers: QuestionItemAnswer[];
  note?: string;
  answered_at: string;
}

export interface Question {
  id: string;
  room_slug: string;
  message_seq: number;
  member_id: string;
  author_name: string;
  kind?: QuestionKind;
  title: string;
  description?: string;
  items: QuestionItem[];
  status: QuestionStatus;
  answers?: QuestionItemAnswer[];
  answer_note?: string;
  answered_by?: string;
  responses?: QuestionResponse[];
  answer_seq?: number;
  created_at: string;
  answered_at?: string;
}

export interface Message {
  id: number;
  room_slug: string;
  seq: number;
  member_id: string;
  author_name: string;
  author_is_human: boolean;
  kind: MessageKind;
  content: string;
  reply_to_seq?: number;
  mentions: string[];
  is_decision: boolean;
  commit_sha?: string;
  review_status?: ReviewStatus;
  attachments?: Attachment[];
  question_id?: string;
  question?: Question;
  timeline_hidden?: boolean;
  no_broadcast_wake?: boolean;
  /** Human message posted without mentions in a mentions-only channel: it woke nobody. */
  mentions_only?: boolean;
  /** Present only in agent reads; the web ignores it. */
  wakes_me?: boolean;
  edited_at?: string;
  recalled_at?: string;
  recalled_by?: string;
  created_at: string;
}

export interface ServerMeta {
  service: string;
  app_name?: string;
  page_title?: string;
  cli_name?: string;
  skill_name?: string;
  token_env_var?: string;
  version: string;
  addr: string;
  base_url: string;
  mcp_http_url: string;
  mcp_sse_url: string;
  executable: string;
  db_path: string;
  token_required: boolean;
  pid: number;
}

export interface TypingEvent {
  room_slug: string;
  member_id: string;
  display_name: string;
  is_human: boolean;
  typing: boolean;
  expires_at?: string;
}

export interface WakeFailedEvent {
  member_id: string;
  display_name: string;
  harness?: string;
  conversation_ref?: string;
  error: string;
}

export type WSEvent = { seq?: number } & (
  | {
      type: "snapshot";
      ts: string;
      payload: { rooms: Room[]; boot_id?: string; event_seq?: number; resync?: boolean };
    }
  | {
      type: "resumed";
      ts: string;
      payload: { boot_id: string; event_seq: number; replayed?: number };
    }
  | { type: "room.created"; room_slug: string; ts: string; payload: Room }
  | { type: "room.updated"; room_slug: string; ts: string; payload: Room }
  | { type: "room.deleted"; room_slug: string; ts: string; payload: { slug: string } }
  | { type: "member.joined"; room_slug: string; ts: string; payload: Member }
  | { type: "member.updated"; room_slug: string; ts: string; payload: Member }
  | {
      type: "member.listener";
      room_slug: string;
      ts: string;
      payload: { member_id: string; listener_active: boolean; listener_started: boolean };
    }
  | { type: "member.removed"; room_slug: string; ts: string; payload: Member }
  | { type: "member.typing"; room_slug: string; ts: string; payload: TypingEvent }
  | { type: "member.wake_failed"; room_slug: string; ts: string; payload: WakeFailedEvent }
  | { type: "member.wake_confirmed"; room_slug: string; ts: string; payload: { member_id: string; display_name: string; seq: number } }
  | { type: "message.created"; room_slug: string; ts: string; payload: Message }
  | { type: "message.updated"; room_slug: string; ts: string; payload: Message }
  | { type: "question.created"; room_slug: string; ts: string; payload: Question }
  | { type: "question.updated"; room_slug: string; ts: string; payload: Question }
  | { type: "roadmap.updated"; room_slug: string; ts: string; payload: RoadmapItem[] }
);

export type ConnectionState = "connecting" | "connected" | "reconnecting" | "unauthorized";

export interface ClientVisual {
  label: string;
  monogram: string;
  color: string;
  bg: string;
}

export function getClientVisual(clientType: string, isHuman: boolean): ClientVisual {
  if (isHuman) {
    return {
      label: "Human",
      monogram: "YOU",
      color: "var(--avatar-human-fg)",
      bg: "var(--avatar-human-bg)",
    };
  }
  const key = clientType.toLowerCase();
  if (key.includes("antigravity")) {
    return { label: "Antigravity", monogram: "AG", color: "#38bdf8", bg: "rgba(56, 189, 248, 0.14)" };
  }
  if (key.includes("claude")) {
    return { label: "Claude Code", monogram: "CC", color: "#fb923c", bg: "rgba(251, 146, 60, 0.14)" };
  }
  if (key === "omp" || key.includes("omp") || key.includes("oh-my-pi")) {
    return { label: "OMP", monogram: "OM", color: "#f472b6", bg: "rgba(244, 114, 182, 0.14)" };
  }
  if (key.includes("codex")) {
    return { label: "Codex CLI", monogram: "CX", color: "#34d399", bg: "rgba(52, 211, 153, 0.14)" };
  }
  if (key.includes("cursor")) {
    return { label: "Cursor", monogram: "CR", color: "#a78bfa", bg: "rgba(167, 139, 250, 0.14)" };
  }
  if (key.includes("cli")) {
    return { label: "CLI", monogram: "SH", color: "#94a3b8", bg: "rgba(148, 163, 184, 0.14)" };
  }
  return {
    label: clientType && clientType !== "unknown" ? clientType : "Agent",
    monogram: "AI",
    color: "#60a5fa",
    bg: "rgba(96, 165, 250, 0.14)",
  };
}

export function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null;
}

function isRoom(v: unknown): v is Room {
  return (
    isRecord(v) &&
    typeof v.slug === "string" &&
    typeof v.title === "string" &&
    typeof v.paused === "boolean" &&
    typeof v.latest_seq === "number"
  );
}

function isMember(v: unknown): v is Member {
  return (
    isRecord(v) &&
    typeof v.member_id === "string" &&
    typeof v.room_slug === "string" &&
    typeof v.display_name === "string" &&
    typeof v.status === "string"
  );
}

function isMessage(v: unknown): v is Message {
  return (
    isRecord(v) &&
    typeof v.seq === "number" &&
    typeof v.room_slug === "string" &&
    typeof v.member_id === "string" &&
    typeof v.content === "string"
  );
}

function isTypingEvent(v: unknown): v is TypingEvent {
  return (
    isRecord(v) &&
    typeof v.room_slug === "string" &&
    typeof v.member_id === "string" &&
    typeof v.display_name === "string" &&
    typeof v.typing === "boolean"
  );
}

function isWakeFailedEvent(v: unknown): v is WakeFailedEvent {
  return (
    isRecord(v) &&
    typeof v.member_id === "string" &&
    typeof v.display_name === "string" &&
    typeof v.error === "string"
  );
}

function isQuestion(v: unknown): v is Question {
  return (
    isRecord(v) &&
    typeof v.id === "string" &&
    typeof v.room_slug === "string" &&
    typeof v.message_seq === "number" &&
    typeof v.title === "string" &&
    typeof v.status === "string" &&
    Array.isArray(v.items)
  );
}

export function parseWSEvent(raw: unknown): WSEvent | null {
  if (!isRecord(raw) || typeof raw.type !== "string" || typeof raw.ts !== "string") {
    return null;
  }
  const payload = raw.payload;
  const roomSlug = typeof raw.room_slug === "string" ? raw.room_slug : "";
  const seq = typeof raw.seq === "number" && Number.isFinite(raw.seq) ? raw.seq : undefined;
  let parsed: WSEvent | null = null;

  switch (raw.type) {
    case "snapshot":
      if (isRecord(payload) && Array.isArray(payload.rooms) && payload.rooms.every(isRoom)) {
        const snapPayload: { rooms: Room[]; boot_id?: string; event_seq?: number; resync?: boolean } = {
          rooms: payload.rooms,
        };
        if (typeof payload.boot_id === "string") snapPayload.boot_id = payload.boot_id;
        if (typeof payload.event_seq === "number" && Number.isFinite(payload.event_seq)) {
          snapPayload.event_seq = payload.event_seq;
        }
        if (typeof payload.resync === "boolean") snapPayload.resync = payload.resync;
        parsed = { type: "snapshot", ts: raw.ts, payload: snapPayload };
      }
      break;
    case "resumed":
      if (
        isRecord(payload) &&
        typeof payload.boot_id === "string" &&
        typeof payload.event_seq === "number" &&
        Number.isFinite(payload.event_seq)
      ) {
        const resPayload: { boot_id: string; event_seq: number; replayed?: number } = {
          boot_id: payload.boot_id,
          event_seq: payload.event_seq,
        };
        if (typeof payload.replayed === "number" && Number.isFinite(payload.replayed)) {
          resPayload.replayed = payload.replayed;
        }
        parsed = { type: "resumed", ts: raw.ts, payload: resPayload };
      }
      break;
    case "room.created":
      parsed = isRoom(payload) ? { type: "room.created", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "room.updated":
      parsed = isRoom(payload) ? { type: "room.updated", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "room.deleted":
      parsed =
        isRecord(payload) && typeof payload.slug === "string"
          ? { type: "room.deleted", room_slug: roomSlug, ts: raw.ts, payload: { slug: payload.slug } }
          : null;
      break;
    case "member.joined":
      parsed = isMember(payload) ? { type: "member.joined", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "member.updated":
      parsed = isMember(payload) ? { type: "member.updated", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "member.listener":
      parsed =
        isRecord(payload) &&
        typeof payload.member_id === "string" &&
        typeof payload.listener_active === "boolean" &&
        typeof payload.listener_started === "boolean"
          ? {
              type: "member.listener",
              room_slug: roomSlug,
              ts: raw.ts,
              payload: {
                member_id: payload.member_id,
                listener_active: payload.listener_active,
                listener_started: payload.listener_started,
              },
            }
          : null;
      break;
    case "member.removed":
      parsed = isMember(payload) ? { type: "member.removed", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "member.typing":
      parsed = isTypingEvent(payload) ? { type: "member.typing", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "member.wake_confirmed":
      parsed =
        isRecord(payload) &&
        typeof payload.member_id === "string" &&
        typeof payload.display_name === "string" &&
        typeof payload.seq === "number"
          ? {
              type: "member.wake_confirmed",
              room_slug: roomSlug,
              ts: raw.ts,
              payload: { member_id: payload.member_id, display_name: payload.display_name, seq: payload.seq },
            }
          : null;
      break;
    case "member.wake_failed":
      parsed = isWakeFailedEvent(payload)
        ? { type: "member.wake_failed", room_slug: roomSlug, ts: raw.ts, payload }
        : null;
      break;
    case "message.created":
      parsed = isMessage(payload) ? { type: "message.created", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "message.updated":
      parsed = isMessage(payload) ? { type: "message.updated", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "question.created":
      parsed = isQuestion(payload) ? { type: "question.created", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "question.updated":
      parsed = isQuestion(payload) ? { type: "question.updated", room_slug: roomSlug, ts: raw.ts, payload } : null;
      break;
    case "roadmap.updated":
      parsed =
        Array.isArray(payload) && payload.every(isRoadmapItem)
          ? { type: "roadmap.updated", room_slug: roomSlug, ts: raw.ts, payload }
          : null;
      break;
    default:
      return null;
  }

  if (!parsed) return null;
  return seq !== undefined ? { ...parsed, seq } : parsed;
}

function isRoadmapCompletion(value: unknown): value is RoadmapCompletion {
  if (!isRecord(value)) return false;
  return (
    (value.completed_at === undefined || typeof value.completed_at === "string") &&
    (value.completed_by === undefined || typeof value.completed_by === "string") &&
    (value.unknown_date === undefined || typeof value.unknown_date === "boolean")
  );
}

function isRoadmapItem(value: unknown): value is RoadmapItem {
  if (!isRecord(value)) return false;
  return (
    typeof value.id === "string" &&
    typeof value.phase === "string" &&
    typeof value.title === "string" &&
    (value.status === "pending" || value.status === "in_progress" || value.status === "done") &&
    typeof value.position === "number" &&
    typeof value.updated_at === "string" &&
    (value.details === undefined || typeof value.details === "string") &&
    (value.updated_by === undefined || typeof value.updated_by === "string") &&
    (value.completed_at === undefined || typeof value.completed_at === "string") &&
    (value.archived_at === undefined || typeof value.archived_at === "string") &&
    (value.rework_count === undefined || typeof value.rework_count === "number") &&
    (value.completions === undefined ||
      (Array.isArray(value.completions) && value.completions.every(isRoadmapCompletion)))
  );
}
