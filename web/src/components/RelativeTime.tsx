import React, { useSyncExternalStore } from "react";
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
  const label = useSyncExternalStore(
    subscribeRelativeClock,
    () => formatRelativeTime(iso, getRelativeClockNow()),
    () => formatRelativeTime(iso, getRelativeClockNow()),
  );
  const full = formatFullDateTime(iso);
  const title = prefix ? `${prefix} ${full}` : full;

  return (
    <time className={className} style={style} dateTime={iso} title={title}>
      {label}
    </time>
  );
});
