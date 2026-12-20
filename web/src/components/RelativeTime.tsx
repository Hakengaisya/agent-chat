import React, { useState, useSyncExternalStore } from "react";
import {
  formatFullDateTime,
  formatRelativeTime,
  getRelativeClockNow,
  subscribeRelativeClock,
} from "../relativeTime";

interface RelativeTimeProps {
  iso: string;
  className?: string;
  style?: React.CSSProperties;
  prefix?: string;
}

export const RelativeTime: React.FC<RelativeTimeProps> = React.memo(({
  iso,
  className,
  style,
  prefix,
}) => {
  const [expanded, setExpanded] = useState(false);
  const label = useSyncExternalStore(
    subscribeRelativeClock,
    () => formatRelativeTime(iso, getRelativeClockNow()),
    () => formatRelativeTime(iso, getRelativeClockNow()),
  );
  const full = formatFullDateTime(iso);
  const title = prefix ? `${prefix} ${full}` : full;
  const cls = className ? `relative-time ${className}` : "relative-time";

  return (
    <time
      className={cls}
      style={style}
      dateTime={iso}
      title={title}
      tabIndex={0}
      role="button"
      aria-label={title}
      aria-pressed={expanded}
      onClick={() => setExpanded((v) => !v)}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          setExpanded((v) => !v);
        }
      }}
    >
      {expanded ? full : label}
    </time>
  );
});
