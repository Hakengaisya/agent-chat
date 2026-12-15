export interface UpdateBuild {
  version: string;
  build_id: string;
  commit?: string;
  built_at?: string;
  published_at?: string;
  notes?: string;
  size?: number;
}

export type UpdateState =
  | "idle"
  | "checking"
  | "downloading"
  | "verifying"
  | "installing"
  | "restarting"
  | "failed";

export interface UpdateResult {
  status: "updated" | "rolled_back" | "failed";
  from: string;
  to: string;
  error?: string;
  finished_at: string;
}

export interface UpdateInfo {
  current: UpdateBuild;
  supported: boolean;
  available: boolean;
  reason?: string;
  state: UpdateState;
  checked_at?: string | null;
  latest?: UpdateBuild | null;
  progress?: { done: number; total: number } | null;
  last_result?: UpdateResult | null;
  error?: string;
}

export type UpdatePhase =
  | UpdateState
  | "loading"
  | "reconnecting"
  | "updated"
  | "rolled_back"
  | "offline";

const BUILD_ID_RE = /^[0-9a-f]{64}$/;
const VALID_STATES = new Set<string>([
  "idle",
  "checking",
  "downloading",
  "verifying",
  "installing",
  "restarting",
  "failed",
]);

export const ACTIVE_UPDATE_PHASES = new Set<UpdatePhase>([
  "checking",
  "downloading",
  "verifying",
  "installing",
  "restarting",
  "reconnecting",
]);

export function isBuildID(id: unknown): id is string {
  return typeof id === "string" && BUILD_ID_RE.test(id);
}

export function parseUpdateInfo(raw: unknown): UpdateInfo {
  const data = raw as UpdateInfo;
  if (
    !data ||
    typeof data !== "object" ||
    typeof data.supported !== "boolean" ||
    typeof data.available !== "boolean" ||
    !VALID_STATES.has(data.state) ||
    (data.available && !data.latest) ||
    (data.reason != null && typeof data.reason !== "string") ||
    (data.error != null && typeof data.error !== "string") ||
    (data.current?.commit != null && typeof data.current.commit !== "string") ||
    (data.checked_at != null && typeof data.checked_at !== "string") ||
    (data.latest?.notes != null && typeof data.latest.notes !== "string") ||
    (data.latest?.published_at != null && typeof data.latest.published_at !== "string") ||
    (data.latest?.size != null && !Number.isFinite(data.latest.size)) ||
    (data.progress &&
      (!Number.isFinite(data.progress.done) || !Number.isFinite(data.progress.total))) ||
    (data.last_result?.error != null && typeof data.last_result.error !== "string") ||
    typeof data.current?.version !== "string" ||
    (data.current?.build_id != null && typeof data.current.build_id !== "string") ||
    (data.last_result &&
      (typeof data.last_result.finished_at !== "string" ||
        !["updated", "rolled_back", "failed"].includes(data.last_result.status))) ||
    (data.supported && !isBuildID(data.current.build_id)) ||
    (data.latest && (!isBuildID(data.latest.build_id) || typeof data.latest.version !== "string"))
  ) {
    throw new Error("服务端返回的更新信息不完整，请重试。");
  }
  return data;
}

export function canInstallUpdate(info?: UpdateInfo | null): boolean {
  return Boolean(
    info?.supported &&
      info.state === "idle" &&
      !info.error &&
      info.available &&
      info.latest &&
      info.latest.build_id !== info.current.build_id &&
      isBuildID(info.current.build_id) &&
      isBuildID(info.latest.build_id),
  );
}

export function observeUpdate(
  info: UpdateInfo,
  targetID?: string,
  startedAt = 0,
): UpdatePhase {
  if (ACTIVE_UPDATE_PHASES.has(info.state)) return info.state;
  const result = info.last_result;
  const finished = result ? Date.parse(result.finished_at) : Number.NaN;
  const fresh =
    Boolean(result) &&
    (targetID
      ? result!.to === targetID && finished >= startedAt - 1000
      : !info.checked_at || finished >= Date.parse(info.checked_at));
  if (info.state === "failed" || info.error) return "failed";
  if (fresh && result?.status === "rolled_back" && result.from === info.current.build_id) {
    return "rolled_back";
  }
  if (fresh && result?.status === "failed") return "failed";
  if (!targetID) return "idle";
  return info.current.build_id === targetID ? "updated" : "reconnecting";
}

export function formatBytes(bytes?: number): string {
  if (!bytes || !Number.isFinite(bytes) || bytes <= 0) return "";
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}
