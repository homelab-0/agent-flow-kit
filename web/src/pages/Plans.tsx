import { useMemo, useState } from "react";
import type { LimitRow, PlanRow, Reading, StatusView } from "../api";
import { Bar, Link, useLoad, useShared } from "../App";
import { cliName, dayClock, Logo, parseTime, pct, until } from "../ui";
import { MonthReport } from "./Report";
import { RouteRules } from "./Rules";

export interface StatusResp {
  view: StatusView;
  pools: Record<string, string>;
}

// The Plans page: the timeline of every limit, the month's report and
// the route rules.
export function Plans({ view }: { view: string }) {
  if (view === "report") return <MonthReport />;
  if (view === "rules") return <RouteRules />;
  return <Timeline />;
}

export function PlansTabs({ on }: { on: "timeline" | "report" | "rules" }) {
  const tabs: [string, string, string][] = [
    ["timeline", "/plans", "Timeline"],
    ["report", "/plans/report", "Month report"],
    ["rules", "/plans/rules", "Route rules"],
  ];
  return (
    <nav className="subtabs" aria-label="Sections">
      {tabs.map(([k, to, label]) => (
        <Link key={k} to={to} className={k === on ? "on" : ""}>
          {label}
        </Link>
      ))}
    </nav>
  );
}

// ---- One line per limit.

export interface Line {
  key: string;
  pool: string;
  name: string;
  sub: string;
  window: string;
  limit?: string;
  // plan: limit names a limit over the whole plan (a monthly credit
  // cap), not one on some models alone.
  plan?: boolean;
  left: number | null;
  resets: string;
  avoided?: boolean;
}

const windowText = (w: string) => (w === "5h" ? "5-hour" : w === "weekly" ? "weekly" : w === "monthly" ? "monthly" : w === "other" ? "another length" : "length not given");

// linesOf is a plan's limits as its CLI reports them: the plan's own
// windows, unless the CLI said the plan has none of that kind, then each
// limit on some models alone.
export function linesOf(p: PlanRow, pool: string): { lines: Line[]; none: string[]; reported: boolean } {
  const lines: Line[] = [];
  const none: string[] = [];
  const reset = (w: string) => (p.ResetsWindow === w && parseTime(p.Resets) ? p.Resets : "");
  if (!p.NoWeek) lines.push({ key: `${pool}/weekly`, pool, name: "All models", sub: "weekly", window: "weekly", left: p.Week, resets: reset("weekly") });
  else none.push("No weekly limit reported on this plan");
  if (!p.NoFiveHour) lines.push({ key: `${pool}/5h`, pool, name: "All models", sub: "5-hour", window: "5h", left: p.FiveHour, resets: reset("5h") });
  else none.push("No 5-hour limit reported on this plan");
  for (const l of p.Limits ?? []) lines.push(limitLine(pool, l));
  const reported = lines.some((l) => l.left != null) || p.NoWeek || p.NoFiveHour;
  return { lines, none, reported };
}

function limitLine(pool: string, l: LimitRow): Line {
  return {
    key: `${pool}/${l.Window}/${l.Label}`,
    pool,
    name: l.Label,
    sub: l.Plan ? `${windowText(l.Window)} · whole plan${l.Detail && l.Left != null ? ` · ${l.Detail} used` : ""}` : `${windowText(l.Window)} · scoped to these models`,
    window: l.Window,
    limit: l.Label,
    plan: l.Plan,
    left: l.Left,
    resets: parseTime(l.Resets) ? l.Resets : "",
    avoided: l.Avoided,
  };
}

export const readingsOf = (rs: Reading[], l: Line) =>
  rs.filter((r) => r.pool === l.pool && r.window === l.window && (r.limit ?? "") === (l.limit ?? ""));

const RANGES: Record<string, number> = { "24h": 24, "7d": 24 * 7, "30d": 24 * 30 };
// A stretch longer than this with no reading is shown as unknown.
const GAP_MS = 2 * 3600_000;
// How close to a reset the last reading must be to say what was left.
const NEAR_MS: Record<string, number> = { "5h": 3600_000, weekly: 12 * 3600_000 };

interface Track {
  line: string;
  area: string;
  hit: string;
  gaps: [number, number][];
  resets: number[];
  // On the same scale as track's Y: 4% above the bottom is 0% used,
  // 4% below the top is 100%.
  // Stretches of readings too short to see at this range (a few
  // minutes in a week): each is drawn as a mark at least a few pixels
  // wide, as high as the most used it read.
  short: { a: number; b: number; u: number }[];
}

// track draws one limit's readings over [t0, t1] as a path in a
// 1000 x 100 box. Nothing between two readings further apart than
// GAP_MS is drawn: that stretch is unknown.
function track(rs: Reading[], t0: number, t1: number, now: number): Track {
  const X = (t: number) => (((Math.max(t0, Math.min(t1, t)) - t0) / (t1 - t0)) * 1000).toFixed(1);
  const Y = (u: number) => (4 + (100 - Math.max(0, Math.min(100, u))) * 0.92).toFixed(1);
  const pts = rs
    .map((r) => ({ t: parseTime(r.observed_at)?.getTime() ?? 0, u: r.used_pct, reset: parseTime(r.resets_at)?.getTime() ?? 0 }))
    .filter((p) => p.t > 0)
    .sort((a, b) => a.t - b.t);
  // Keep the last reading before t0 so the line starts at the edge.
  const first = pts.findIndex((p) => p.t >= t0);
  const use = first < 0 ? pts.slice(-1) : pts.slice(Math.max(0, first - 1));
  const segs: [number, number][][] = [];
  const gaps: [number, number][] = [];
  const resets: number[] = [];
  let cur: [number, number][] = [];
  let prev: (typeof use)[number] | null = null;
  for (const p of use) {
    if (prev) {
      if (p.t - prev.t > GAP_MS) {
        if (cur.length) segs.push(cur);
        cur = [];
        gaps.push([prev.t, p.t]);
      } else if (prev.reset && prev.reset <= p.t && p.reset > prev.reset + 60_000) {
        // The window reset between the two readings: the line stops at
        // the reset and starts again at the next reading. No CLI said
        // what was used right after it, so nothing is drawn there.
        cur.push([prev.reset, prev.u]);
        segs.push(cur);
        cur = [];
        resets.push(prev.reset);
      }
    }
    cur.push([p.t, p.u]);
    prev = p;
  }
  if (cur.length) segs.push(cur);
  if (!use.length) gaps.push([t0, now]);
  else {
    if (use[0].t > t0 + GAP_MS) gaps.unshift([t0, use[0].t]);
    if (now - use[use.length - 1].t > GAP_MS) gaps.push([use[use.length - 1].t, now]);
  }
  let line = "",
    area = "",
    hit = "";
  const short: Track["short"] = [];
  for (const s of segs) {
    if (s[s.length - 1][0] - s[0][0] < (t1 - t0) * 0.01 && s[s.length - 1][0] >= t0) {
      short.push({ a: Math.max(t0, s[0][0]), b: s[s.length - 1][0], u: Math.max(...s.map((q) => q[1])) });
    }
    if (s.length === 1) s.push([Math.min(now, s[0][0] + 60_000), s[0][1]]);
    line += s.map((q, i) => (i ? "L" : "M") + X(q[0]) + " " + Y(q[1])).join("");
    area += "M" + X(s[0][0]) + " 100" + s.map((q) => "L" + X(q[0]) + " " + Y(q[1])).join("") + "L" + X(s[s.length - 1][0]) + " 100Z";
    let on = false;
    for (const q of s) {
      if (q[1] >= 100) {
        hit += (on ? "L" : "M") + X(q[0]) + " " + Y(100);
        on = true;
      } else on = false;
    }
  }
  return { line, area, hit, gaps, resets: resets.filter((r) => r >= t0 && r <= t1), short };
}

// leftAtLastReset is how much of a limit was left at its last reset in
// the readings, when a reading came close enough before it.
export function leftAtLastReset(rs: Reading[], window: string, now: number): number | null {
  // A window of no known length has no "close enough": say nothing.
  const near = NEAR_MS[window];
  if (near == null) return null;
  let best: { reset: number; at: number; u: number } | null = null;
  for (const r of rs) {
    const reset = parseTime(r.resets_at)?.getTime() ?? 0;
    const at = parseTime(r.observed_at)?.getTime() ?? 0;
    if (!reset || !at || reset > now || at > reset) continue;
    if (!best || reset > best.reset + 60_000 || (Math.abs(reset - best.reset) <= 60_000 && at > best.at)) best = { reset, at, u: r.used_pct };
  }
  if (!best || best.reset - best.at > near) return null;
  return Math.max(0, 100 - best.u);
}

function ticks(t0: number, t1: number, hours: number): { t: number; label: string }[] {
  const out: { t: number; label: string }[] = [];
  if (hours <= 24) {
    const d = new Date(t0);
    d.setMinutes(0, 0, 0);
    d.setHours(Math.ceil(d.getHours() / 3) * 3);
    for (let t = d.getTime(); t < t1; t += 3 * 3600_000) out.push({ t, label: new Date(t).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false }) });
    return out;
  }
  const d = new Date(t0);
  d.setHours(24, 0, 0, 0);
  const every = hours > 24 * 8 ? 5 : 1;
  for (let i = 0, t = d.getTime(); t < t1; i++) {
    const dt = new Date(t);
    out.push({ t, label: i % every === 0 ? `${dt.toLocaleDateString([], { weekday: "short" })} ${dt.getDate()}` : "" });
    dt.setDate(dt.getDate() + 1);
    t = dt.getTime();
  }
  return out;
}

// ---- The timeline.

function Timeline() {
  const { theme, tick } = useShared();
  const [range, setRange] = useState<string>(() => {
    try {
      return localStorage.getItem("afk.plans.range") || "7d";
    } catch {
      return "7d";
    }
  });
  const hours = RANGES[range] ?? RANGES["7d"];
  const st = useLoad<StatusResp>("/v1/afk/status", [tick.plans]);
  // The window is fixed when the range or the plans change, so the
  // history request stays the same between renders.
  const [now, t0, t1] = useMemo(() => {
    const n = Date.now();
    return [n, n - hours * 3600_000, n + hours * 3600_000 * 0.06];
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hours, tick.plans]);
  const from = new Date(t0 - GAP_MS).toISOString().replace(/\.\d+Z$/, "Z");
  const hist = useLoad<{ readings: Reading[] }>(`/v1/afk/usage/history?from=${encodeURIComponent(from)}`, [tick.plans]);
  const readings = hist.data?.readings ?? [];
  const pick = (r: string) => {
    setRange(r);
    try {
      localStorage.setItem("afk.plans.range", r);
    } catch {
      /* a convenience only */
    }
  };

  const plans = st.data?.view.Plans ?? [];
  const pools = st.data?.pools ?? {};
  const groups = plans.map((p) => {
    const pool = pools[p.Harness] ?? p.Harness;
    const g = linesOf(p, pool);
    // A limit AFK kept readings of, which the CLI doesn't report now (or
    // reports nothing at all), still gets its line: its history, with
    // no figure for now.
    const has = new Set(g.reported ? g.lines.map((l) => `${l.window}/${l.limit ?? ""}`) : []);
    const old = new Map<string, Line>();
    for (const r of readings) {
      const k = `${r.window}/${r.limit ?? ""}`;
      if (r.pool !== pool || has.has(k) || old.has(k)) continue;
      old.set(k, { key: `${pool}/${k}`, pool, name: r.limit || "All models", sub: r.limit && !r.whole_plan ? `${windowText(r.window)} · scoped to these models` : r.limit ? `${windowText(r.window)} · whole plan` : windowText(r.window), window: r.window, limit: r.limit, plan: r.whole_plan, left: null, resets: "" });
    }
    const extra = [...old.values()].sort((a, b) => (a.limit ?? "").localeCompare(b.limit ?? "") || b.window.localeCompare(a.window));
    if (!g.reported) {
      if (extra.length) return { p, pool, lines: extra, none: [], reported: true, now: false };
      return { p, pool, ...g, now: true };
    }
    return { p, pool, ...g, lines: [...g.lines, ...extra], now: true };
  });
  const all = groups.flatMap((g) => g.lines.map((l) => ({ l, p: g.p })));
  const axis = ticks(t0, t1, hours);
  const at = (t: number) => `${(((t - t0) / (t1 - t0)) * 100).toFixed(3)}%`;
  const nowLeft = at(now);

  return (
    <>
      <Bar>
        <span style={{ fontWeight: 600, fontSize: 15 }}>Plans</span>
        <PlansTabs on="timeline" />
      </Bar>
      <main className="main">
        <div style={{ display: "flex", alignItems: "flex-end", gap: 24, flexWrap: "wrap" }}>
          <div style={{ flex: 1, minWidth: 280 }}>
            <h1 style={{ margin: 0, fontSize: 24, fontWeight: 600, letterSpacing: "-.015em", lineHeight: 1.25 }}>{headline(all, st.data ? plans : null)}</h1>
            <p className="muted" style={{ margin: "8px 0 0", maxWidth: 720 }}>
              One line per limit, exactly as each CLI reports it, kept by afk host as it reads them. A drop is a reset. A plan shows only the limits its CLI reports, and a stretch with no reading stays striped: AFK never fills it in.
            </p>
          </div>
          <div style={{ display: "flex", flexDirection: "column", gap: 10, alignItems: "flex-end" }}>
            <div className="subtabs" role="group" aria-label="Range">
              {Object.keys(RANGES).map((r) => (
                <button key={r} type="button" className={r === range ? "on" : ""} aria-pressed={r === range} onClick={() => pick(r)}>
                  {r === "24h" ? "24 hours" : r === "7d" ? "7 days" : "30 days"}
                </button>
              ))}
            </div>
            <div className="legend">
              <span><span className="sw" style={{ background: "var(--win)", boxShadow: "inset 0 -2px 0 var(--use)" }} />used</span>
              <span><span className="sw" style={{ background: "repeating-linear-gradient(90deg,var(--del) 0 4px,transparent 4px 7px)", boxShadow: "inset 0 -1px 0 var(--bad)" }} />over 90%</span>
              <span><span className="sw" style={{ background: "var(--bad)", height: 4, verticalAlign: 2 }} />at the limit</span>
              <span><span className="sw" style={{ background: "repeating-linear-gradient(135deg,var(--h1) 0 3px,var(--h2) 3px 6px)", boxShadow: "inset 0 0 0 1px var(--line2)" }} />no reading</span>
              <span><span className="sw" style={{ width: 0, borderLeft: "1px dashed var(--fg3)", borderRadius: 0 }} />reset</span>
            </div>
          </div>
        </div>
        {st.error && <div className="err">{st.error}</div>}
        {hist.error && <div className="err">Usage history: {hist.error}</div>}
        {!st.data && !st.error && <div className="empty">Reading the plans…</div>}
        {st.data && groups.length === 0 && <div className="empty">No CLI with a plan is installed, so there is nothing to show.</div>}
        {groups.length > 0 && (
          <div>
            <div className="lim" style={{ padding: "0 0 4px" }}>
              <span />
              <div className="axis">
                {axis.map((d) => d.label && <span key={d.t} style={{ left: at(d.t) }}>{d.label}</span>)}
              </div>
              <span />
            </div>
            {groups.map(({ p, pool, lines, none, reported, now: hasNow }) => {
              const named = !hasNow ? [] : lines.filter((l) => l.left != null);
              return (
                <div className="plan" key={pool}>
                  <div className="phead">
                    <div style={{ display: "flex", gap: 10, alignItems: "center" }}>
                      <Logo h={p.Harness} theme={theme} size="md" />
                      <div>
                        <div style={{ fontWeight: 600 }}>{pool}</div>
                        <div className="lbl">{[p.Plan, p.SignIn].filter(Boolean).join(" · ")}</div>
                      </div>
                    </div>
                    <div className="reports">
                      {named.length ? (
                        <>
                          {cliName(p.Harness)} reports{" "}
                          {named.map((l, i) => (
                            <span key={l.key}>
                              {i > 0 && (i === named.length - 1 ? " and " : ", ")}
                              <b>{l.sub.split(" · ")[0]} · {l.name.toLowerCase() === "all models" ? "all models" : l.name}</b>
                            </span>
                          ))}
                        </>
                      ) : hasNow ? (
                        <>{/expired|signed out/.test(p.SignIn) ? `${cliName(p.Harness)}'s login ${p.SignIn === "signed out" ? "is signed out" : "has expired"}, so it reports no usage now, and AFK has no reading of it in this range.` : `${cliName(p.Harness)} reports no usage here, so AFK shows none`}</>
                      ) : (
                        <>{cliName(p.Harness)} reports no figure now. The lines are what it reported before.</>
                      )}
                    </div>
                    <span />
                  </div>
                  {!reported ? (
                    <div className="lim">
                      <div className="lname">
                        <span className="n">Limits</span>
                        <span className="lbl">not reported</span>
                      </div>
                      <div className="lt" role="img" aria-label={`${pool}: no usage reported`}>
                        <span className="gap" style={{ left: 0, right: 0, borderRadius: 6 }} />
                        <span className="now" style={{ left: nowLeft }} />
                      </div>
                      <div className="lstat">
                        <span className="num faint">unknown</span>
                        {p.RunsToday > 0 && <span className="lbl">{p.RunsToday} runs today</span>}
                        {p.Note && <span className={p.SetAside ? "note bad" : "lbl"}>{p.Note}</span>}
                      </div>
                    </div>
                  ) : (
                    lines.map((l, i) => (
                      <LimitLine key={l.key} l={l} p={i === 0 ? p : null} rs={readingsOf(readings, l)} t0={t0} t1={t1} now={now} axis={axis} at={at} />
                    ))
                  )}
                  {none.map((n) => (
                    <div className="none" key={n}>
                      <span className="ic">
                        <svg width="9" height="9" viewBox="0 0 24 24" fill="none" stroke="var(--fg3)" strokeWidth="2.6" strokeLinecap="round" aria-hidden="true">
                          <path d="M5 12h14" />
                        </svg>
                      </span>
                      {n}
                    </div>
                  ))}
                </div>
              );
            })}
          </div>
        )}
        {st.data && (
          <p className="faint" style={{ fontSize: 12.5, margin: 0 }}>
            The plans were read {dayClock(st.data.view.Updated)}. The month's view is in the <Link to="/plans/report">month report</Link>.
          </p>
        )}
      </main>
    </>
  );
}

function LimitLine({ l, p, rs, t0, t1, now, axis, at }: { l: Line; p: PlanRow | null; rs: Reading[]; t0: number; t1: number; now: number; axis: { t: number }[]; at: (t: number) => string }) {
  const tr = useMemo(() => track(rs, t0, t1, now), [rs, t0, t1, now]);
  const was = leftAtLastReset(rs, l.window, now);
  // The next reset: the one the CLI gave with the figure, else the one
  // its latest reading gave, while it is still ahead.
  const latest = rs.length ? rs[rs.length - 1] : null;
  const nextReset = l.resets || (latest && (parseTime(latest.resets_at)?.getTime() ?? 0) > now ? latest.resets_at : "");
  const nextAt = parseTime(nextReset)?.getTime() ?? 0;
  const aria = `${l.pool} ${l.name} ${l.sub}: ${l.left == null ? "unknown" : `${Math.round(l.left)}% left`}${rs.length ? `, ${rs.length} readings shown` : ", no readings in this range"}`;
  const out = l.left != null && l.left <= 0;
  return (
    <div className="lim">
      <div className="lname">
        <span className="n">{l.name}</span>
        <span className="lbl">{l.sub}</span>
      </div>
      <div className="lt" role="img" aria-label={aria}>
        {axis.map((d) => (
          <span key={d.t} className="day" style={{ left: at(d.t) }} />
        ))}
        <span className="band" title="over 90% used" />
        {tr.gaps.map(([a, b]) => (
          <span key={a} className="gap" style={{ left: at(Math.max(a, t0)), width: `calc(${at(Math.min(b, now))} - ${at(Math.max(a, t0))})` }} title="no reading in this stretch" />
        ))}
        <span className="future" style={{ left: at(now) }} />
        <svg viewBox="0 0 1000 100" preserveAspectRatio="none" aria-hidden="true">
          <path className="ar" d={tr.area || "M0 0"} />
          <path className="ln" d={tr.line || "M0 0"} />
          <path className="hit" d={tr.hit || "M0 0"} />
        </svg>
        {tr.short.map((m) => (
          <span key={m.a} className={"blip" + (m.u >= 100 ? " full" : "")} style={{ left: at(m.a), width: `max(3px, calc(${at(m.b)} - ${at(m.a)}))`, height: `${4 + Math.max(0, Math.min(100, m.u)) * 0.92}%` }} title={`${Math.round(m.u)}% used`} />
        ))}
        {tr.resets.map((r) => (
          // A label near the right edge sits to the left of its mark, so
          // it stays inside the chart.
          <span key={r} className={"rs" + ((r - t0) / (t1 - t0) > 0.9 ? " end" : "")} style={{ left: at(r) }}>reset</span>
        ))}
        {/* The next reset, past now: only its mark, since the figure
            beside the chart says when. */}
        {nextAt > now && nextAt <= t1 && <span className="rs next" style={{ left: at(nextAt) }} title={`resets ${until(nextReset)}`} />}
        <span className="now" style={{ left: at(now) }} />
        {l.left != null && (
          // The figure the CLI reports now, on the now line.
          <span className={"nowv" + (l.left <= 0 ? " full" : "")} style={{ left: at(now), bottom: `${4 + Math.max(0, Math.min(100, 100 - l.left)) * 0.92}%` }} title={`${Math.round(100 - l.left)}% used now`} />
        )}
      </div>
      <div className="lstat">
        <div style={{ display: "flex", alignItems: "baseline", gap: 8 }}>
          <span className={"num" + (l.left == null ? " faint" : out ? " bad" : "")}>{pct(l.left)}</span>
          <span className="lbl">{l.left == null ? "now" : "left"}{nextReset ? ` · resets ${until(nextReset)}` : ""}</span>
        </div>
        {l.avoided && <span className="note warn">90% or more used: AFK keeps off these models until it resets.</span>}
        {p?.SetAside && <span className="note bad">{p.Note || "Set aside after a failed run"}</span>}
        {p && !p.SetAside && p.Note && <span className="lbl">{p.Note}</span>}
        {p && !p.SetAside && p.Pace && <span className="lbl">{p.Pace}</span>}
        {was != null && <span className="lbl">{Math.round(was)}% was left at the last reset</span>}
      </div>
    </div>
  );
}

// scoped is a limit on some models alone, as against the plan's own
// windows and the limits a vendor names over the whole plan.
const scoped = (l: Line) => !!l.limit && !l.plan;

// headline says the one thing worth knowing about the plans now.
function headline(all: { l: Line; p: PlanRow }[], plans: PlanRow[] | null): string {
  if (!plans) return "Plans";
  const atLimit = all.filter(({ l }) => l.left != null && l.left <= 0);
  const kept = all.filter(({ l }) => l.avoided && !(l.left != null && l.left <= 0));
  const first = atLimit[0] ?? kept[0];
  if (first) {
    const { l } = first;
    const when = l.resets ? ` Until it resets ${until(l.resets)},` : " Until it resets,";
    const what = scoped(l) ? `${l.name} work goes to another model` : "AFK routes around it";
    if (atLimit.length && scoped(l)) return `${l.name} has used its ${windowText(l.window)} limit.${when} ${what}.`;
    if (atLimit.length) return `${l.pool} has used its ${l.plan ? l.name.toLowerCase() : `${windowText(l.window)} limit`}.${when} ${what}.`;
    const name = scoped(l) ? l.name : l.pool;
    return `${name} has 10% or less left of its ${l.plan ? l.name.toLowerCase() : `${windowText(l.window)} limit`}.${when} ${what}.`;
  }
  const aside = plans.find((p) => p.SetAside);
  if (aside) return `${cliName(aside.Harness)}'s plan is set aside${aside.Note ? `: ${aside.Note}` : "."}`;
  // Room on a plan is said from its own windows only: a limit on some
  // models alone says nothing about the rest of the plan.
  const known = all.filter(({ l }) => l.left != null && !scoped(l));
  if (!known.length) return all.some(({ l }) => l.left != null) ? "No CLI reports a plan-wide figure right now, only limits on some models." : all.length ? "No CLI reports a figure right now. The lines are what they reported before." : "No CLI has reported its usage yet.";
  const fullest = known.reduce((a, b) => ((b.l.left ?? 100) < (a.l.left ?? 100) ? b : a));
  const every = new Set(known.map(({ p }) => p.Harness)).size === plans.length ? "Every plan has room." : "The plans that report a figure have room.";
  return `${every} The fullest limit is ${fullest.l.pool} · ${fullest.l.name.toLowerCase() === "all models" ? fullest.l.sub : fullest.l.name}, with ${Math.round(fullest.l.left ?? 0)}% left.`;
}
