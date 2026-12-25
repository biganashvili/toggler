import { useState } from "react";
import type { components } from "../api/schema";
import { when } from "./text";
import { Badge, Table, cx, hint, muted } from "../ui";

type Usage = components["schemas"]["FlagUsage"];

/** How long without an evaluation makes a flag stale, unless the user picks another. */
export const DEFAULT_STALE_DAYS = 30;

const DAY_MS = 24 * 60 * 60 * 1000;

/**
 * The server's stale rule (GET .../flags?stale=true): no evaluation for days
 * days, counting from creation if there has never been one.
 */
export function isStale(f: { created_at: string; last_evaluated_at: string | null; archived_at: string | null }, days: number, now = Date.now()) {
  if (f.archived_at !== null) return false;
  return new Date(f.last_evaluated_at ?? f.created_at).getTime() < now - days * DAY_MS;
}

export function StaleBadge({ days }: { days: number }) {
  return (
    <Badge tone="warning" title={`No evaluations reported for ${days} days`}>
      Stale
    </Badge>
  );
}

/** "Last evaluated …", or why there is no such time. */
export function LastEvaluated({ at }: { at: string | null }) {
  if (!at) {
    return <p className={muted}>Never evaluated, or not since usage was last kept. Providers with usage reporting off report nothing.</p>;
  }
  return (
    <p>
      Last evaluated <time dateTime={at}>{when(at)}</time>
    </p>
  );
}

type Day = { day: string; total: number; byEnv: Map<string, number> };

/** Every day from usage.from to usage.to, with zero for days with no evaluations. */
function days(usage: Usage): Day[] {
  const out: Day[] = [];
  const byDay = new Map<string, Day>();
  for (let t = Date.parse(usage.from + "T00:00:00Z"); t <= Date.parse(usage.to + "T00:00:00Z"); t += DAY_MS) {
    const d = { day: new Date(t).toISOString().slice(0, 10), total: 0, byEnv: new Map<string, number>() };
    out.push(d);
    byDay.set(d.day, d);
  }
  for (const u of usage.daily) {
    const d = byDay.get(u.day);
    if (!d) continue;
    d.total += u.evaluations;
    d.byEnv.set(u.environment, (d.byEnv.get(u.environment) ?? 0) + u.evaluations);
  }
  return out;
}

const count = (n: number) => n.toLocaleString();
const dayLabel = (day: string) => new Date(day + "T00:00:00Z").toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });

// Chart geometry, in SVG user units (the chart scales to its container).
const W = 640;
const H = 160;
const TOP = 16; // room for the maximum's label
const BAR_MAX = 24;

/**
 * Daily evaluations, all environments together, as columns over the period.
 * One series, so no legend; each day's split by environment is in its
 * tooltip and in the table view.
 */
export function UsageChart({ usage, envName }: { usage: Usage; envName: (key: string) => string }) {
  const series = days(usage);
  const [active, setActive] = useState<number>();
  const max = Math.max(0, ...series.map((d) => d.total));
  if (max === 0) return <p className={muted}>No evaluations reported in the last {series.length} days.</p>;

  const band = W / series.length;
  const bar = Math.min(BAR_MAX, band * 0.6);
  const y = (n: number) => H - (n / max) * (H - TOP);
  const envs = [...new Set(usage.daily.map((u) => u.environment))];
  const shown = active === undefined ? undefined : series[active];

  return (
    <figure className="grid gap-1.5">
      <div className="relative">
        <svg
          className="block h-auto w-full overflow-visible"
          viewBox={`0 0 ${W} ${H}`}
          role="group"
          aria-label={`Daily evaluations, ${dayLabel(usage.from)} to ${dayLabel(usage.to)}`}
        >
          <line className="stroke-border [stroke-dasharray:2_3]" x1={0} x2={W} y1={y(max)} y2={y(max)} />
          <text className="fill-muted-foreground text-[11px]" x={0} y={y(max) - 4}>
            {count(max)}
          </text>
          <line className="stroke-border" x1={0} x2={W} y1={H} y2={H} />
          {series.map((d, i) => {
            const x = i * band + (band - bar) / 2;
            const top = y(d.total);
            const r = Math.min(4, (H - top) / 2, bar / 2);
            return (
              <g key={d.day}>
                {d.total > 0 && (
                  <path
                    className={i === active ? "fill-chart brightness-115" : "fill-chart"}
                    d={`M${x},${H} V${top + r} Q${x},${top} ${x + r},${top} H${x + bar - r} Q${x + bar},${top} ${x + bar},${top + r} V${H} Z`}
                  />
                )}
                {/* The hit target is the whole day's band, not just the bar. */}
                <rect
                  className="fill-transparent outline-none focus-visible:stroke-ring"
                  x={i * band}
                  y={0}
                  width={band}
                  height={H}
                  tabIndex={d.total > 0 ? 0 : undefined}
                  aria-label={`${dayLabel(d.day)}: ${count(d.total)} evaluations`}
                  onPointerEnter={() => setActive(i)}
                  onPointerLeave={() => setActive(undefined)}
                  onFocus={() => setActive(i)}
                  onBlur={() => setActive(undefined)}
                />
              </g>
            );
          })}
        </svg>
        {shown && (
          <div
            role="tooltip"
            className="pointer-events-none absolute top-6 z-10 grid gap-0.5 rounded-lg border border-border bg-card px-3 py-2 text-xs whitespace-nowrap shadow-md"
            // Beside the day's bar, on whichever side has room.
            style={
              active! < series.length / 2
                ? { left: `calc(${((active! + 1) / series.length) * 100}% + 4px)` }
                : { right: `calc(${(1 - active! / series.length) * 100}% + 4px)` }
            }
          >
            <span>
              <strong>{count(shown.total)}</strong> evaluations
            </span>
            <span className={muted}>{dayLabel(shown.day)}</span>
            {[...shown.byEnv].map(([env, n]) => (
              <span key={env}>
                <strong>{count(n)}</strong> {envName(env)}
              </span>
            ))}
          </div>
        )}
      </div>
      <figcaption className={cx("flex justify-between", hint)}>
        <span>{dayLabel(usage.from)}</span>
        <span>Today (UTC)</span>
      </figcaption>
      <details className="mt-2 grid gap-3">
        <summary>Show as table</summary>
        <div className="mt-3">
          <Table aria-label="Daily evaluations">
            <thead>
              <tr>
                <th>Day</th>
                {envs.map((e) => (
                  <th key={e}>{envName(e)}</th>
                ))}
                <th>Total</th>
              </tr>
            </thead>
            <tbody>
              {series
                .filter((d) => d.total > 0)
                .map((d) => (
                  <tr key={d.day}>
                    <td>{dayLabel(d.day)}</td>
                    {envs.map((e) => (
                      <td key={e}>{count(d.byEnv.get(e) ?? 0)}</td>
                    ))}
                    <td>{count(d.total)}</td>
                  </tr>
                ))}
            </tbody>
          </Table>
        </div>
      </details>
    </figure>
  );
}
