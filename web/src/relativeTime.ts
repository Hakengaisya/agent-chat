const RELATIVE_TICK_MS = 30_000;

export function formatRelativeTime(iso: string, nowMs = Date.now()): string {
  if (!iso) return "";
  const ts = new Date(iso).getTime();
  if (Number.isNaN(ts)) return "";

  const diffSec = Math.floor((nowMs - ts) / 1000);
  if (diffSec < 60) return "Just now";
  if (diffSec < 3600) {
    const mins = Math.floor(diffSec / 60);
    return mins === 1 ? "1 min ago" : `${mins} mins ago`;
  }
  if (diffSec < 86400) {
    const hours = Math.floor(diffSec / 3600);
    return hours === 1 ? "1 hour ago" : `${hours} hours ago`;
  }

  const diffDays = Math.floor(diffSec / 86400);
  if (diffDays < 30) {
    return diffDays === 1 ? "1 day ago" : `${diffDays} days ago`;
  }
  if (diffDays < 365) {
    const months = Math.min(11, Math.floor(diffDays / 30));
    return months === 1 ? "1 month ago" : `${months} months ago`;
  }
  const years = Math.floor(diffDays / 365);
  return years === 1 ? "1 year ago" : `${years} years ago`;
}

function normalizeUTCOffset(raw: string): string {
  const s = raw.trim();
  if (!s || s === "GMT" || s === "UTC") return "UTC+00:00";
  const m = /^(?:GMT|UTC)([+-])(\d{1,2})(?::(\d{2}))?$/.exec(s);
  if (!m || !m[1] || !m[2]) return s;
  return `UTC${m[1]}${m[2].padStart(2, "0")}:${m[3] ?? "00"}`;
}

export function formatFullDateTime(iso: string, opts?: { timeZone?: string }): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;

  try {
    const tz = opts?.timeZone || Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
    const parts = new Intl.DateTimeFormat("en-CA", {
      timeZone: tz,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hourCycle: "h23",
      timeZoneName: "shortOffset",
    }).formatToParts(d);

    const get = (type: Intl.DateTimeFormatPartTypes) =>
      parts.find((p) => p.type === type)?.value ?? "";
    const year = get("year");
    const month = get("month");
    const day = get("day");
    const hour = get("hour");
    const minute = get("minute");
    const second = get("second");
    const offset = normalizeUTCOffset(get("timeZoneName"));
    return `${year}-${month}-${day} ${hour}:${minute}:${second} ${offset} (${tz})`;
  } catch {
    return d.toISOString();
  }
}

let clockNow = Date.now();
let clockTimer: number | null = null;
const listeners = new Set<() => void>();

function tickClock(): void {
  if (typeof document !== "undefined" && document.hidden) return;
  clockNow = Date.now();
  for (const listener of listeners) {
    listener();
  }
}

function handleVisibilityChange(): void {
  if (typeof document !== "undefined" && !document.hidden) {
    tickClock();
  }
}

export function getRelativeClockNow(): number {
  return clockNow;
}

export function subscribeRelativeClock(listener: () => void): () => void {
  if (listeners.size === 0) {
    const now = Date.now();
    if (Math.abs(now - clockNow) >= 1000) {
      clockNow = now;
    }
  }
  listeners.add(listener);
  if (listeners.size === 1 && typeof window !== "undefined") {
    clockTimer = window.setInterval(tickClock, RELATIVE_TICK_MS);
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", handleVisibilityChange);
    }
  }
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) {
      if (clockTimer !== null && typeof window !== "undefined") {
        window.clearInterval(clockTimer);
        clockTimer = null;
      }
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", handleVisibilityChange);
      }
    }
  };
}
