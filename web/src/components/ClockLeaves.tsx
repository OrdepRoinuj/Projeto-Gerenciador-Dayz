import { memo } from "react";
import { clock, duration } from "../format";
import { useClockSecond } from "../hooks/useClockSecond";

export interface RestartCountdownProps {
  /** Timestamp epoch em ms do proximo restart agendado. */
  targetMs?: number | null;
  /** "clock" exibe HH:MM:SS; "duration" exibe formato curto (ex.: 4h 12m). */
  format?: "clock" | "duration";
  /** Prefixo opcional quando ha agendamento (ex.: "em "). */
  prefix?: string;
  /** Texto exibido quando nao ha agendamento. */
  empty?: string;
  className?: string;
}

const ActiveRestartCountdown = memo(function ActiveRestartCountdown({
  targetMs,
  format,
  prefix,
  className,
}: {
  targetMs: number;
  format: "clock" | "duration";
  prefix: string;
  className?: string;
}) {
  const now = useClockSecond();
  const text = `${prefix}${format === "clock" ? clock(targetMs - now) : duration(targetMs - now)}`;
  return (
    <span className={className ? `tabular-nums ${className}` : "tabular-nums"} style={{ fontVariantNumeric: "tabular-nums" }}>
      {text}
    </span>
  );
});

export const RestartCountdown = memo(function RestartCountdown({
  targetMs,
  format = "clock",
  prefix = "",
  empty = "—",
  className,
}: RestartCountdownProps) {
  if (!targetMs) {
    return (
      <span className={className ? `tabular-nums ${className}` : "tabular-nums"} style={{ fontVariantNumeric: "tabular-nums" }}>
        {empty}
      </span>
    );
  }
  return <ActiveRestartCountdown targetMs={targetMs} format={format} prefix={prefix} className={className} />;
});

export interface DaemonUptimeProps {
  /** Timestamp epoch em ms de inicio do processo/daemon. */
  startedAt?: number | null;
  empty?: string;
  className?: string;
}

const ActiveDaemonUptime = memo(function ActiveDaemonUptime({
  startedAt,
  className,
}: {
  startedAt: number;
  className?: string;
}) {
  const now = useClockSecond();
  return (
    <span className={className ? `tabular-nums ${className}` : "tabular-nums"} style={{ fontVariantNumeric: "tabular-nums" }}>
      {duration(Math.max(0, now - startedAt))}
    </span>
  );
});

export const DaemonUptime = memo(function DaemonUptime({
  startedAt,
  empty = "—",
  className,
}: DaemonUptimeProps) {
  if (!startedAt) {
    return (
      <span className={className ? `tabular-nums ${className}` : "tabular-nums"} style={{ fontVariantNumeric: "tabular-nums" }}>
        {empty}
      </span>
    );
  }
  return <ActiveDaemonUptime startedAt={startedAt} className={className} />;
});

const ActiveRestartRing = memo(function ActiveRestartRing({ targetMs }: { targetMs: number }) {
  const now = useClockSecond();
  const frac = Math.max(0, Math.min(1, (targetMs - now) / 86_400_000));
  const c = 2 * Math.PI * 28;
  return (
    <svg width="68" height="68" viewBox="0 0 68 68" aria-hidden="true" className="ring">
      <circle cx="34" cy="34" r="28" stroke="var(--line)" strokeWidth="6" fill="none" />
      <circle
        cx="34"
        cy="34"
        r="28"
        stroke="var(--red)"
        strokeWidth="6"
        fill="none"
        strokeLinecap="round"
        strokeDasharray={c}
        strokeDashoffset={c * (1 - frac)}
        transform="rotate(-90 34 34)"
      />
    </svg>
  );
});

export const RestartRing = memo(function RestartRing({ targetMs }: { targetMs?: number | null }) {
  if (!targetMs) {
    return (
      <svg width="68" height="68" viewBox="0 0 68 68" aria-hidden="true" className="ring">
        <circle cx="34" cy="34" r="28" stroke="var(--line)" strokeWidth="6" fill="none" />
      </svg>
    );
  }
  return <ActiveRestartRing targetMs={targetMs} />;
});
