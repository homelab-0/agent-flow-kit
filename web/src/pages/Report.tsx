import { useState } from "react";
import type { Reading } from "../api";
import { Bar, useLoad, useShared } from "../App";
import { Logo, parseTime, span } from "../ui";
import { PlansTabs, type StatusResp } from "./Plans";

interface Tokens {
  input: number;
  output: number;
}

interface ReportWindow {
  window: string;
  limit?: string;
  resets_at: string;
  used_pct: number | null;
  last_reading: string;
  before_reset_s: number;
}

interface ReportPlan {
  pool: string;
  plan?: string;
  runs: number;
  seconds: number;
  windows: ReportWindow[];
  days: { date: string; window: string; limit?: string; used_pct: number; last_reading: string }[];
  tokens: Tokens | null;
  token_runs: number;
  barely_touched?: string;
}

interface Report {
  month: string;
  from: string;
  to: string;
  plans: ReportPlan[];
  outside_plans: { runs: number; seconds: number };
  prices: string;
}

interface ReportResp {
  report: Report;
  readings: Reading[];
  now: string;
}

type Cell = { st: "unk" | "future" } | { st: "hit" | "m"; v: number };

interface Lane {
  key: string;
  pool: string;
  harness: string;
  name: string;
  window: string;
  limit?: string;
  // plan: limit is a vendor's name for a limit over the whole plan.
  plan?: boolean;
  cells: Cell[];
  resetDays: Set<number>;
  windows: ReportWindow[];
}

const thisMonth = () => {
  const d = new Date();
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`;
};
const shift = (m: string, by: number) => {
  const [y, mo] = m.split("-").map(Number);
  const d = new Date(y, mo - 1 + by, 1);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`;
};
const monthName = (m: string) => {
  const [y, mo] = m.split("-").map(Number);
  return new Date(y, mo - 1, 1).toLocaleDateString([], { month: "long", year: "numeric" });
};
const winText = (w: string) => (w === "5h" ? "5-hour" : w === "weekly" ? "weekly" : w === "monthly" ? "monthly" : "another length");
const median = (xs: number[]) => {
  if (!xs.length) return null;
  const s = [...xs].sort((a, b) => a - b);
  const m = Math.floor(s.length / 2);
  return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2;
};
const tok = (n: number) => (n >= 1_000_000 ? `${(n / 1_000_000).toFixed(1)}M` : n >= 1000 ? `${Math.round(n / 1000)}k` : String(n));

// dayIndex is which day of the month t falls on, counted in calendar
// days from the month's first, so a day of 23 or 25 hours (a clock
// change) is still one day.
function dayIndex(from: Date, t: number): number {
  const d = new Date(t);
  return Math.round((new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime() - new Date(from.getFullYear(), from.getMonth(), from.getDate()).getTime()) / 86400_000);
}

// lanesOf turns the month's readings into one lane per limit: for each
// day, the share used at that day's last reading, or unknown.
function lanesOf(rep: Report, rs: Reading[], harnessOf: Record<string, string>, now: number): Lane[] {
  const from = parseTime(rep.from)!;
  const days = Math.round((parseTime(rep.to)!.getTime() - from.getTime()) / 86400_000);
  const dayOf = (t: number) => dayIndex(from, t);
  // Days after today have no reading yet: they are left empty, not
  // striped.
  const today = dayOf(now);
  const byKey = new Map<string, Lane>();
  const lane = (pool: string, window: string, limit?: string) => {
    const key = `${pool}/${window}/${limit ?? ""}`;
    let l = byKey.get(key);
    if (!l) {
      l = { key, pool, harness: harnessOf[pool] ?? "", name: limit || "All models", window, limit, cells: Array.from({ length: days }, (_, i) => ({ st: i > today ? "future" : "unk" }) as Cell), resetDays: new Set(), windows: [] };
      byKey.set(key, l);
    }
    return l;
  };
  // The readings give only where each window reset; each day's figure
  // is the report's own, so the page and its JSON say the same.
  for (const r of rs) {
    const reset = parseTime(r.resets_at)?.getTime() ?? 0;
    const l = lane(r.pool, r.window, r.limit);
    if (r.whole_plan) l.plan = true;
    if (reset && reset <= now) {
      const rd = dayOf(reset);
      if (rd >= 0 && rd < days) l.resetDays.add(rd);
    }
  }
  for (const p of rep.plans) {
    for (const x of p.days ?? []) {
      const [y, m, dd] = x.date.split("-").map(Number);
      const d = dayOf(new Date(y, m - 1, dd).getTime());
      if (d < 0 || d >= days) continue;
      lane(p.pool, x.window, x.limit || undefined).cells[d] = x.used_pct >= 100 ? { st: "hit", v: 100 } : { st: "m", v: x.used_pct };
    }
    for (const w of p.windows) lane(p.pool, w.window, w.limit).windows.push(w);
  }
  // The plan's own limits first, the weekly before the 5-hour.
  return [...byKey.values()].sort((a, b) => a.pool.localeCompare(b.pool) || (a.limit ?? "").localeCompare(b.limit ?? "") || b.window.localeCompare(a.window));
}

export function MonthReport() {
  const { theme, tick } = useShared();
  const [month, setMonth] = useState(thisMonth);
  const r = useLoad<ReportResp>(`/v1/afk/report?month=${month}`, [tick.plans]);
  const st = useLoad<StatusResp>("/v1/afk/status", []);
  const pools = st.data?.pools ?? {};
  const harnessOf: Record<string, string> = Object.fromEntries(Object.entries(pools).map(([h, p]) => [p, h]));
  // Only the month asked for: never another month's figures under its name.
  const rep = r.data?.report?.month === month ? r.data.report : undefined;
  const now = parseTime(r.data?.now)?.getTime() ?? Date.now();
  const lanes = rep && r.data ? lanesOf(rep, r.data.readings, harnessOf, now) : [];
  // A plan whose CLI is installed but has no reading this month still
  // gets a row: its usage is unknown, not zero.
  const shown = new Set(lanes.map((l) => l.pool));
  const silent = (st.data?.view.Plans ?? []).map((p) => ({ p, pool: pools[p.Harness] ?? p.Harness })).filter((x) => !shown.has(x.pool));
  const days = lanes[0]?.cells.length ?? (rep ? Math.round((parseTime(rep.to)!.getTime() - parseTime(rep.from)!.getTime()) / 86400_000) : 30);
  const from = rep ? parseTime(rep.from)! : new Date();
  const todayIdx = dayIndex(from, now);

  const runs = rep ? rep.plans.reduce((a, p) => a + p.runs, 0) : 0;
  const secs = rep ? rep.plans.reduce((a, p) => a + p.seconds, 0) : 0;
  const tIn = rep ? rep.plans.reduce((a, p) => a + (p.tokens?.input ?? 0), 0) : 0;
  const tOut = rep ? rep.plans.reduce((a, p) => a + (p.tokens?.output ?? 0), 0) : 0;
  const tRuns = rep ? rep.plans.reduce((a, p) => a + p.token_runs, 0) : 0;
  // Days, not limits: two limits at 100% on one day is one day.
  const hitDays = new Set(lanes.flatMap((l) => l.cells.flatMap((c, i) => (c.st === "hit" ? [i] : [])))).size;
  const hitWho = lanes.filter((l) => l.cells.some((c) => c.st === "hit"));

  const download = () => {
    if (!rep) return;
    const url = URL.createObjectURL(new Blob([JSON.stringify(rep, null, 2)], { type: "application/json" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `afk-report-${month}.json`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  return (
    <>
      <Bar
        right={
          <span style={{ marginLeft: "auto", display: "flex", alignItems: "center", gap: 8 }}>
            <button className="btn sm ghost" type="button" aria-label="Month before" onClick={() => setMonth(shift(month, -1))}>‹</button>
            <b style={{ fontWeight: 500 }}>{monthName(month)}</b>
            <button className="btn sm ghost" type="button" aria-label="Month after" disabled={month >= thisMonth()} onClick={() => setMonth(shift(month, 1))}>›</button>
            <button className="btn sm" type="button" onClick={download} disabled={!rep}>Download JSON</button>
          </span>
        }
      >
        <span style={{ fontWeight: 600, fontSize: 15 }}>Plans</span>
        <PlansTabs on="report" />
      </Bar>
      <main className="main">
        {r.error && <div className="err">{r.error}</div>}
        {!rep && !r.error && <div className="empty">Reading the month…</div>}
        {rep && (
          <>
            <div>
              <h1 style={{ margin: 0, fontSize: 24, fontWeight: 600, letterSpacing: "-.015em", maxWidth: 900, lineHeight: 1.25 }}>{headline(month, lanes)}</h1>
              <p className="muted" style={{ margin: "8px 0 0", maxWidth: 860 }}>
                Each bar is one day: the share of a limit used at that day's last reading. A tick marks a reset. A striped day has no reading, and a CLI that reports no usage keeps its row striped. AFK never guesses a figure.
              </p>
            </div>
            <section className="kpis">
              <div className="kp">
                <div className="faint">Runs</div>
                <div className="mono big">{(runs + rep.outside_plans.runs).toLocaleString()}</div>
                <div className="faint sm">{runs.toLocaleString()} on a plan · {rep.outside_plans.runs.toLocaleString()} not on a plan</div>
              </div>
              <div className="kp">
                <div className="faint">Time on plans</div>
                <div className="mono big">{secs ? span(secs) : "0"}</div>
                <div className="faint sm">as the run records give it</div>
              </div>
              <div className="kp">
                <div className="faint">Tokens <span className="basis">reported</span></div>
                <div className="mono big">
                  {tok(tIn)} <span className="faint" style={{ fontSize: 14 }}>in</span> · {tok(tOut)} <span className="faint" style={{ fontSize: 14 }}>out</span>
                </div>
                <div className="faint sm">reported for {tRuns} of {runs} runs on a plan</div>
              </div>
              <div className="kp">
                <div className="faint">Days at a limit</div>
                <div className="mono big">{hitDays}</div>
                <div className="faint sm">{hitWho.length ? hitWho.map((l) => `${l.pool} · ${l.name}`).join(", ") : "no limit ran out on a day AFK read"}</div>
              </div>
            </section>
            <section className="box" style={{ padding: "18px 20px 14px" }}>
              <div style={{ display: "flex", alignItems: "center", gap: 16, flexWrap: "wrap", marginBottom: 6 }}>
                <h2 style={{ margin: 0, fontSize: 15, fontWeight: 600 }}>Every limit, day by day</h2>
                <div className="legend2">
                  <span><span className="b" style={{ height: 6 }} /><span className="b" style={{ height: 10 }} /><span className="b" style={{ height: 14 }} />used</span>
                  <span><span className="b hit" style={{ height: 14 }} />at the limit</span>
                  <span><span className="tick" />reset</span>
                  <span><span className="b unk" style={{ height: 14 }} />no reading</span>
                </div>
              </div>
              {lanes.length === 0 && silent.length === 0 && <div className="empty">No usage readings this month.</div>}
              {lanes.map((l) => {
                const known = l.windows.filter((w) => w.used_pct != null).map((w) => 100 - (w.used_pct as number));
                const typical = median(known);
                const read = l.cells.filter((c) => c.st === "m" || c.st === "hit").length;
                const unknown = l.cells.filter((c) => c.st === "unk").length;
                const hits = l.cells.filter((c) => c.st === "hit").length;
                return (
                  <div className="lane2" key={l.key}>
                    <div className="ln2">
                      <Logo h={l.harness} theme={theme} size="md" />
                      <div>
                        <b>{l.pool}</b>
                        <div style={{ fontSize: 12.5 }}>{l.name} · {winText(l.window)}</div>
                        {l.limit && <div className="faint" style={{ fontSize: 12 }}>{l.plan ? "whole plan" : "scoped to these models"}</div>}
                      </div>
                    </div>
                    <Strip cells={l.cells} resets={l.resetDays} />
                    <div className="lstat">
                      <div>
                        <span className={"mono big" + (typical != null && typical <= 0 ? " bad" : "")}>{typical == null ? "unknown" : `${Math.round(typical)}%`}</span>
                        <span className="faint"> left at a typical reset</span>
                      </div>
                      <div className="faint" style={{ fontSize: 12 }}>
                        {read} {read === 1 ? "day" : "days"} read · {unknown} unknown · {hits ? `${hits} at the limit` : "never at the limit"}
                      </div>
                    </div>
                  </div>
                );
              })}
              {silent.map(({ p, pool }) => (
                <div className="lane2" key={pool}>
                  <div className="ln2">
                    <Logo h={p.Harness} theme={theme} size="md" />
                    <div>
                      <b>{pool}</b>
                      <div style={{ fontSize: 12.5 }}>Limits not kept</div>
                      <div className="faint" style={{ fontSize: 12 }}>{p.Plan}</div>
                    </div>
                  </div>
                  <div>
                    <Strip cells={Array.from({ length: days }, (_, i) => ({ st: i > todayIdx ? "future" : "unk" }) as Cell)} resets={new Set()} />
                    <div className="lnote">{pool === "antigravity-pool" ? "Antigravity's figures are its fullest model group's, so AFK keeps no history of them." : "No usage reading this month, so AFK shows none."}</div>
                  </div>
                  <div className="lstat">
                    <div className="faint">No readings</div>
                    <div className="faint" style={{ fontSize: 12 }}>{rep.plans.find((x) => x.pool === pool)?.runs ?? 0} runs, usage unknown</div>
                  </div>
                </div>
              ))}
              <div className="lane2" style={{ border: 0, paddingTop: 4 }}>
                <div />
                <div className="strip ax">
                  {Array.from({ length: days }, (_, i) => {
                    const d = new Date(from.getFullYear(), from.getMonth(), from.getDate() + i);
                    return (
                      <div className="dcol" key={i}>
                        <span>{d.getDay() === 1 ? `${d.toLocaleDateString([], { weekday: "short" })} ${d.getDate()}` : ""}</span>
                      </div>
                    );
                  })}
                </div>
                <div />
              </div>
            </section>
            <section className="box" style={{ overflow: "hidden" }}>
              <div style={{ overflowX: "auto" }}>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>Limit</th>
                      <th style={{ textAlign: "right" }}>Resets read</th>
                      <th style={{ textAlign: "right" }}>Left at a typical reset</th>
                      <th style={{ textAlign: "right" }}>Days at the limit</th>
                      <th>Left at each reset</th>
                    </tr>
                  </thead>
                  <tbody>
                    {lanes.map((l) => {
                      const known = l.windows.filter((w) => w.used_pct != null);
                      const typical = median(known.map((w) => 100 - (w.used_pct as number)));
                      return (
                        <tr key={l.key}>
                          <td>
                            <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
                              <Logo h={l.harness} theme={theme} size="sm" />
                              {l.pool} · {l.name === "All models" ? `all models, ${winText(l.window)}` : `${l.name}, ${winText(l.window)}`}
                            </span>
                          </td>
                          <td className="mono" style={{ textAlign: "right" }}>{known.length} of {l.windows.length}</td>
                          <td className={typical == null ? "faint" : "mono"} style={{ textAlign: "right" }}>{typical == null ? "unknown" : `${Math.round(typical)}%`}</td>
                          <td className="mono" style={{ textAlign: "right" }}>{l.cells.filter((c) => c.st === "hit").length}</td>
                          <td>
                            <span className="wkb">
                              {l.windows.slice(-8).map((w) =>
                                w.used_pct == null ? (
                                  <span key={w.resets_at} className="unk" style={{ height: 26 }} title={`reset ${w.resets_at}: last reading ${span(w.before_reset_s)} before, too early to say`} />
                                ) : (
                                  <span
                                    key={w.resets_at}
                                    style={w.used_pct >= 100 ? { height: 3, background: "var(--bad)", opacity: 1 } : { height: Math.max(3, (100 - w.used_pct) * 0.3) }}
                                    title={`${Math.round(100 - w.used_pct)}% left`}
                                  />
                                ),
                              )}
                              {l.windows.length === 0 && <span className="faint" style={{ fontSize: 12 }}>none reset this month</span>}
                            </span>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
              <div className="kfoot faint">
                A reset counts as read when AFK had the CLI's own figure close before it (an hour for a 5-hour limit, 12 hours for a weekly one). "Typical" is the median. {rep.prices.charAt(0).toUpperCase() + rep.prices.slice(1)}. The same month in a terminal: <span className="mono">afk report --month {month}</span>.
              </div>
            </section>
          </>
        )}
      </main>
    </>
  );
}

function Strip({ cells, resets }: { cells: Cell[]; resets: Set<number> }) {
  return (
    <div className="strip" style={{ gridTemplateColumns: `repeat(${cells.length}, minmax(0, 1fr))` }}>
      {cells.map((c, i) => (
        <div key={i} className={"dcol" + (resets.has(i) ? " rs" : "")}>
          {c.st === "future" ? null : c.st === "unk" ? (
            <span className="b unk" title="no reading" />
          ) : c.st === "hit" ? (
            <span className="b hit" style={{ height: "100%" }} title="at the limit" />
          ) : (
            "v" in c && <span className="b" style={{ height: `${Math.max(3, c.v)}%` }} title={`${Math.round(c.v)}% used`} />
          )}
        </div>
      ))}
    </div>
  );
}

function headline(month: string, lanes: Lane[]): string {
  const name = monthName(month).split(" ")[0];
  if (!lanes.length) return `AFK has no usage readings for ${name}.`;
  const hit = lanes
    .map((l) => ({ l, n: l.windows.filter((w) => (w.used_pct ?? 0) >= 100).length, of: l.windows.filter((w) => w.used_pct != null).length, days: l.cells.filter((c) => c.st === "hit").length }))
    .filter((x) => x.n > 0 || x.days > 0)
    .sort((a, b) => b.n - a.n || b.days - a.days);
  if (!hit.length) return `In ${name}, no limit ran out on a day or at a reset AFK read.`;
  const top = hit[0];
  const who = top.l.limit ? `${top.l.pool}'s ${top.l.name}${top.l.plan ? "" : " limit"}` : `${top.l.pool}'s ${winText(top.l.window)} limit`;
  const parts: string[] = [];
  if (top.n) parts.push(`was used up at ${top.n} of the ${top.of} resets AFK read`);
  if (top.days) parts.push(`was at the limit on ${top.days} day${top.days === 1 ? "" : "s"}`);
  const tail = hit.length === 1 ? " No other limit ran out." : ` ${hit.length - 1} other limit${hit.length > 2 ? "s" : ""} ran out too.`;
  return `In ${name}, ${who} ${parts.join(" and ")}.${tail}`;
}
