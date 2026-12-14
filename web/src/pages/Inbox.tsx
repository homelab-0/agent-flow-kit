import { useEffect, useMemo, useState } from "react";
import { post, type PlanRow, type RunItem, type StatusView } from "../api";
import { Bar, Link, navigate, useLoad, useShared } from "../App";
import { ChangeButtons, Changes, diffTotals, Rating, Steps, useChangeActions, useDiff, useEvents } from "../parts";
import { clock, cliName, dayClock, Icon, Kbd, Logo, parseTime, routeText, runTitle, shortID, shortSpan, since, span, until } from "../ui";

// What needs you: runs whose changes wait, races to settle, plans set
// aside. The rail's badge counts the first two (the plans need a read of
// every CLI's usage, which the inbox does when it opens).
export function inboxCount(runs: RunItem[] | null): number {
  if (!runs) return 0;
  return waitingChanges(runs).length + races(runs).length;
}

function waitingChanges(runs: RunItem[]): RunItem[] {
  return runs.filter((r) => r.changes && r.where !== "race" && !["running", "queued"].includes(r.status));
}

interface Race {
  id: string;
  blind: boolean;
  a: RunItem;
  b: RunItem;
  ended: string;
}

function races(runs: RunItem[]): Race[] {
  const by = new Map<string, RunItem[]>();
  for (const r of runs) {
    const rc = r.record?.race;
    if (!rc || rc.kept != null) continue;
    const l = by.get(rc.id) ?? [];
    l.push(r);
    by.set(rc.id, l);
  }
  const out: Race[] = [];
  for (const [id, sides] of by) {
    const a = sides.find((s) => s.record?.race?.side === "a");
    const b = sides.find((s) => s.record?.race?.side === "b");
    if (!a || !b) continue;
    if (!a.changes && !b.changes) continue;
    const blind = !!(a.record?.race?.blind || b.record?.race?.blind);
    out.push({ id, a, b, blind, ended: [a.ended, b.ended].sort().reverse()[0] ?? "" });
  }
  return out;
}

type Sel = { kind: "run"; id: string } | { kind: "race"; id: string } | { kind: "plan"; id: string } | null;

export function Inbox() {
  const { runs, lastLooked, theme, tick, canManage } = useShared();
  const status = useLoad<{ view: StatusView }>("/v1/afk/status", [tick.plans]);
  const [sel, setSel] = useState<Sel>(null);
  const [phoneDetail, setPhoneDetail] = useState(false);
  // picked is whether you chose the item shown (a click, j or k): a or d
  // act only on an item you chose, never on the one the page opened on.
  const [picked, setPicked] = useState(false);

  const changes = useMemo(() => (runs ? waitingChanges(runs).sort((a, b) => (b.ended ?? "").localeCompare(a.ended ?? "")) : []), [runs]);
  const raceList = useMemo(() => (runs ? races(runs) : []), [runs]);
  const aside = useMemo(() => (status.data?.view.Plans ?? []).filter((p) => p.SetAside), [status.data]);
  const avoided = useMemo(() => {
    const out: { plan: PlanRow; label: string; resets: string; window: string }[] = [];
    for (const p of status.data?.view.Plans ?? []) for (const l of p.Limits ?? []) if (l.Avoided) out.push({ plan: p, label: l.Label, resets: l.Resets, window: l.Window });
    return out;
  }, [status.data]);
  const running = (runs ?? []).filter((r) => r.status === "running");
  const queued = (runs ?? []).filter((r) => r.status === "queued");

  // Since you last looked: what ended, and how.
  const lookedAt = lastLooked || Date.now() - 24 * 3600 * 1000;
  const ended = (runs ?? []).filter((r) => r.ended && (parseTime(r.ended)?.getTime() ?? 0) > lookedAt);
  const failed = ended.filter((r) => r.status === "failed");
  const clean = ended.filter((r) => r.status === "done");
  const stopped = ended.filter((r) => r.status === "stopped");
  const unrated = ended.filter((r) => r.record && !r.record.outcome && r.where !== "serve");

  const needList: Sel[] = [...changes.map((r) => ({ kind: "run", id: r.id }) as Sel), ...raceList.map((r) => ({ kind: "race", id: r.id }) as Sel), ...aside.map((p) => ({ kind: "plan", id: p.Harness }) as Sel)];

  useEffect(() => {
    if (!sel && needList.length) setSel(needList[0]);
    if (sel && !needList.some((n) => n && n.kind === sel.kind && n.id === sel.id)) setSel(needList[0] ?? null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [needList.map((n) => n?.kind + ":" + n?.id).join(",")]);

  // j/k move, a apply, d discard, 1-3 rate, e done (next).
  const selRun = sel?.kind === "run" ? changes.find((r) => r.id === sel.id) ?? null : null;
  const { act } = useChangeActions(selRun);
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLElement && ["INPUT", "TEXTAREA", "SELECT"].includes(e.target.tagName)) return;
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      const i = needList.findIndex((n) => n && sel && n.kind === sel.kind && n.id === sel.id);
      if (e.key === "j" || e.key === "e") {
        setSel(needList[Math.min(i + 1, needList.length - 1)] ?? null);
        setPicked(true);
      } else if (e.key === "k") {
        setSel(needList[Math.max(i - 1, 0)] ?? null);
        setPicked(true);
      } else if (e.key === "a" && selRun && canManage && picked) act("apply");
      else if (e.key === "d" && selRun && canManage && picked) act("discard");
      else if (e.key === "Enter" && selRun && !(e.target instanceof HTMLElement && e.target.closest("button, a"))) navigate("/runs/" + selRun.id);
    };
    window.addEventListener("keydown", on);
    return () => window.removeEventListener("keydown", on);
  });

  const looked = lastLooked ? `since you last looked, ${dayClock(new Date(lastLooked))}` : "everything that needs you";
  const pick = (s: Sel) => {
    setSel(s);
    setPicked(true);
    setPhoneDetail(true);
  };

  return (
    <>
      <Bar>
        <span style={{ fontWeight: 600, fontSize: 15 }}>Inbox</span>
        <span className="faint" style={{ fontSize: 12.5 }}>{looked}</span>
      </Bar>
      <div className="panes">
        <section className={"list" + (phoneDetail ? " hide-phone" : "")} aria-label="Inbox items">
          {(running.length > 0 || queued.length > 0) && (
            <Link to="/runs" className="livebar">
              {running.length > 0 && <span className="dot pulse" />}
              <span style={{ color: "var(--fg)" }}>{running.length} running</span>
              {queued.length > 0 && <span className="faint">· {queued.length} queued</span>}
              {/* A blind ballot's ID is side A's run ID. The live event has no blind flag yet. */}
              {running.filter((r) => r.where !== "race").slice(0, 3).map((r) => (
                <span key={r.id} style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                  <Logo h={r.harness} theme={theme} />
                  <span className="mono" style={{ fontSize: 12 }}>
                    {shortID(r.id)} · {shortSpan(since(r.started))}
                  </span>
                </span>
              ))}
              <span style={{ marginLeft: "auto" }} className="faint">Watch ›</span>
            </Link>
          )}

          <div className="sec" style={{ padding: "8px 12px 6px" }}>Needs you · {needList.length}</div>
          {needList.length === 0 && <div className="faint" style={{ padding: "4px 12px 10px", fontSize: 13 }}>Nothing waits for you. Changes to apply, races to settle and plans set aside show up here.</div>}

          {changes.map((r) => (
            <button key={r.id} type="button" className={"item" + (sel?.kind === "run" && sel.id === r.id ? " sel" : "")} onClick={() => pick({ kind: "run", id: r.id })}>
              <span style={{ marginTop: 1 }}><Logo h={r.harness} theme={theme} /></span>
              <span style={{ flex: 1, minWidth: 0 }}>
                <span style={{ display: "flex" }}>
                  <span className="ititle">{r.record?.adaptive ? "Review patch · " + r.record.adaptive.verdict : "Changes ready to apply"}</span>
                  <span className="itime mono">{clock(r.ended)}</span>
                </span>
                <span className="imeta"><span>{runTitle(r)}</span></span>
                <span className="imeta">
                  <span className="mono" style={{ fontSize: 12 }}>{r.record?.worktree || "afk/" + shortID(r.id)}</span>
                  {r.record?.files_changed != null && <span>{r.record.files_changed} files</span>}
                  <span>{r.where === "bg" ? "bg" : r.where}{r.record?.duration_s ? " · " + shortSpan(r.record.duration_s) : ""}</span>
                </span>
              </span>
            </button>
          ))}

          {raceList.map((rc) => {
            const ca = rc.a.record?.race?.check;
            const cb = rc.b.record?.race?.check;
            const said = ca != null || cb != null ? `${cliName(rc.a.harness)} ${ca === 0 ? "passed" : ca == null ? "didn't run" : "failed"} the check, ${cliName(rc.b.harness)} ${cb === 0 ? "passed" : cb == null ? "didn't run it" : "failed it"}` : `${cliName(rc.a.harness)} against ${cliName(rc.b.harness)}`;
            return (
              <button key={rc.id} type="button" className={"item" + (sel?.kind === "race" && sel.id === rc.id ? " sel" : "")} onClick={() => pick({ kind: "race", id: rc.id })}>
                <span style={{ marginTop: 1 }}>{rc.blind ? <Icon name="race" /> : <Logo h={ca === 0 ? rc.a.harness : cb === 0 ? rc.b.harness : rc.a.harness} theme={theme} />}</span>
                <span style={{ flex: 1, minWidth: 0 }}>
                  <span style={{ display: "flex" }}>
                    <span className="ititle">{rc.blind ? "Blind patch review" : "Race finished, pick a side"}</span>
                    {!rc.blind && <span className="itime mono">{clock(rc.ended)}</span>}
                  </span>
                  <span className="imeta"><span>{rc.blind ? `A · ${rc.a.record?.race?.verdict ?? "unchecked"} / B · ${rc.b.record?.race?.verdict ?? "unchecked"}` : said}</span></span>
                </span>
              </button>
            );
          })}

          {aside.map((p) => (
            <button key={p.Harness} type="button" className={"item" + (sel?.kind === "plan" && sel.id === p.Harness ? " sel" : "")} onClick={() => pick({ kind: "plan", id: p.Harness })}>
              <span className="mark" style={{ background: "var(--del)", color: "var(--bad)" }}><Icon name="pause" size={13} /></span>
              <span style={{ flex: 1, minWidth: 0 }}>
                <span style={{ display: "flex" }}><span className="ititle">{p.Plan || cliName(p.Harness)} set aside</span></span>
                <span className="imeta"><span>{p.Note || "A failed run set it aside."}</span></span>
              </span>
            </button>
          ))}

          <div className="sec" style={{ padding: "20px 12px 6px" }}>{lastLooked ? `Since ${clock(new Date(lastLooked))}` : "Today"}</div>
          {avoided.map((a, i) => (
            <div key={i} className="item still">
              <span className="mark" style={{ background: "var(--mint-bg)", color: "var(--mint-ink)" }}><Icon name="swap" size={13} /></span>
              <span style={{ flex: 1, minWidth: 0 }}>
                <span style={{ display: "flex" }}><span className="ititle">{a.label} has used 90% or more of its {a.window === "5h" ? "5-hour" : a.window === "weekly" ? "weekly" : ""} limit</span></span>
                <span className="imeta"><span>AFK keeps off it on {a.plan.Plan || a.plan.Harness}{parseTime(a.resets) ? <>; it resets <b style={{ color: "var(--fg)", fontWeight: 600 }}>{until(a.resets)}</b></> : null}</span></span>
              </span>
            </div>
          ))}
          {ended.length > 0 ? (
            <Link to="/runs" className="item">
              <span className="mark" style={{ background: "var(--add)", color: "var(--good)" }}><Icon name="check" size={13} /></span>
              <span style={{ flex: 1, minWidth: 0 }}>
                <span style={{ display: "flex" }}>
                  <span className="ititle">{ended.length} {ended.length === 1 ? "run" : "runs"} finished</span>
                  <span className="itime mono">{clock(ended[ended.length - 1]?.ended)}–{clock(ended[0]?.ended)}</span>
                </span>
                <span className="imeta"><span>{clean.length} ended cleanly{failed.length ? `, ${failed.length} failed` : ""}{stopped.length ? `, ${stopped.length} stopped` : ""}.{unrated.length ? ` ${unrated.length} still unrated` : ""}</span></span>
              </span>
            </Link>
          ) : (
            <div className="faint" style={{ padding: "4px 12px", fontSize: 13 }}>No run ended since then.</div>
          )}
          {status.error && <div className="faint" style={{ padding: "8px 12px", fontSize: 12.5 }}>The plans couldn't be read: {status.error}</div>}
        </section>

        <section className={"review" + (phoneDetail ? "" : " hide-phone")} aria-label="Review">
          <button type="button" className="btn ghost sm phone-only" onClick={() => setPhoneDetail(false)}>
            <Icon name="back" size={14} /> Inbox
          </button>
          {sel?.kind === "run" && selRun && <ReviewRun key={selRun.id} run={selRun} />}
          {sel?.kind === "race" && raceList.find((r) => r.id === sel.id) && <ReviewRace key={sel.id} race={raceList.find((r) => r.id === sel.id)!} />}
          {sel?.kind === "plan" && aside.find((p) => p.Harness === sel.id) && <ReviewPlan plan={aside.find((p) => p.Harness === sel.id)!} reload={status.reload} />}
          {!sel && <div className="empty" style={{ marginTop: 60 }}>Pick something on the left. Nothing waits for you now.</div>}
          <div className="foot" style={{ marginTop: "auto" }}>
            <span><Kbd>J</Kbd> <Kbd>K</Kbd> move</span>
            <span><Kbd>A</Kbd> apply</span>
            <span><Kbd>D</Kbd> discard</span>
            <span><Kbd>E</Kbd> done</span>
            <span><Kbd>1</Kbd>–<Kbd>3</Kbd> rate</span>
            <span style={{ marginLeft: "auto" }}>Same actions as the TUI, recorded in the audit log</span>
          </div>
        </section>
      </div>
    </>
  );
}

function ReviewRun({ run }: { run: RunItem }) {
  const { theme } = useShared();
  const [tab, setTab] = useState<"changes" | "timeline" | "record">("changes");
  const diff = useDiff(run.id, [run.ended]);
  const ev = useEvents(tab === "timeline" ? run.id : null, false);
  const rec = run.record;
  const t = diffTotals(diff.files);
  const route = rec?.route;
  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 18 }}>
      <div style={{ display: "flex", alignItems: "flex-start", gap: 16, flexWrap: "wrap" }}>
        <div style={{ flex: 1, minWidth: 260 }}>
          <div className="faint" style={{ fontSize: 12.5 }}>
            {run.where === "bg" ? "Background run" : "Run"} <Link to={"/runs/" + run.id} className="mono">{shortID(run.id)}</Link>
            {run.ended ? ` · finished ${clock(run.ended)}` : ""}
            {rec?.duration_s ? ` after ${span(rec.duration_s)}` : ""} · <Link to={"/runs/" + run.id}>open the run ›</Link>
          </div>
          <h1 style={{ margin: "6px 0 0", fontSize: 22, fontWeight: 600, letterSpacing: "-.01em", lineHeight: 1.25 }}>{runTitle(run)}</h1>
        </div>
        <ChangeButtons run={run} />
      </div>
      {rec?.adaptive && <div>Check · <b>{rec.adaptive.verdict}</b> · {rec.adaptive.reason}. Applying retains the worktree for review.</div>}
      <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
        <span className="chip">
          <Logo h={run.harness} theme={theme} size="sm" />
          {routeText(run.harness, run.model, route?.effort)}
        </span>
        {route?.entitlement_pool && (
          <span className="chip plain">
            {route.entitlement_pool}
            {rec?.pool_before != null && rec?.pool_after != null ? (
              <span className="mono" style={{ fontSize: 12, color: "var(--fg)" }}>{rec.pool_before}% → {rec.pool_after}% left</span>
            ) : null}
          </span>
        )}
        {rec?.pick && <span className="chip plain">{rec.pick === "afk" ? "AFK's pick" : "your pick"}</span>}
        <span className="chip plain mono" style={{ fontSize: 12 }}>{rec?.worktree || "afk/" + shortID(run.id)}</span>
        {diff.files.length > 0 && (
          <span className="chip plain mono" style={{ fontSize: 12 }}>
            <span className="good">+{t.add}</span> <span className="bad">−{t.del}</span>
          </span>
        )}
      </div>
      <div className="tabs" role="tablist">
        <button className={"tab" + (tab === "changes" ? " on" : "")} type="button" role="tab" aria-selected={tab === "changes"} onClick={() => setTab("changes")}>
          Changes <span className="faint">{diff.files.length || ""}</span>
        </button>
        <button className={"tab" + (tab === "timeline" ? " on" : "")} type="button" role="tab" aria-selected={tab === "timeline"} onClick={() => setTab("timeline")} disabled={!run.events} title={run.events ? undefined : "This run has no steps recorded"}>
          Timeline
        </button>
        <button className={"tab" + (tab === "record" ? " on" : "")} type="button" role="tab" aria-selected={tab === "record"} onClick={() => setTab("record")}>
          Record
        </button>
      </div>
      {tab === "changes" && <Changes files={diff.files} cut={diff.data?.cut} loading={diff.loading} error={diff.error} />}
      {tab === "timeline" && (ev.error ? <div className="err">{ev.error}</div> : <Steps events={ev.events} />)}
      {tab === "record" && <RecordKV run={run} repo={diff.data?.repo} />}
      <Rating run={run} keys />
    </div>
  );
}

export function RecordKV({ run, repo }: { run: RunItem; repo?: string }) {
  const r = run.record;
  if (!r) return <div className="empty">No run record yet.</div>;
  const rows: [string, React.ReactNode][] = [
    ["Run", <span className="mono">{r.id}</span>],
    ["Where", r.where],
    ["Route", routeText(r.route.harness, r.route.model, r.route.effort)],
    ["Plan", r.route.entitlement_pool || "—"],
    ["Started", dayClock(r.started_at)],
    ["Took", r.duration_s ? span(r.duration_s) : "—"],
    ["Exit", String(r.exit)],
    ["Files changed", r.files_changed == null ? "not recorded" : String(r.files_changed)],
    ["Commits", r.commits == null ? "not recorded" : String(r.commits)],
    ["Rating", r.outcome ?? "not rated"],
  ];
  if (r.adaptive) rows.push(["Adaptive check", r.adaptive.verdict], ["Stopped", r.adaptive.reason]);
  if (r.race?.verdict) rows.push(["Patch check", r.race.verdict]);
  if (repo) rows.push(["Checkout", <span className="mono">{repo}</span>]);
  if (r.dir) rows.push(["Folder", <span className="mono">{r.dir}</span>]);
  if (r.tokens) rows.push(["Tokens", `${r.tokens.input.toLocaleString()} in · ${r.tokens.output.toLocaleString()} out`]);
  return (
    <dl className="kv">
      {rows.map(([k, v]) => (
        <div key={k} style={{ display: "contents" }}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  );
}

function ReviewRace({ race }: { race: Race }) {
  const { theme, canManage, say, reloadRuns } = useShared();
  const [busy, setBusy] = useState("");
  const { blind } = race;
  const ev = { a: useEvents(blind ? null : race.a.id, false), b: useEvents(blind ? null : race.b.id, false) };
  const [inspect, setInspect] = useState<"a" | "b" | null>(null);
  const diff = useDiff(inspect ? race[inspect].id : null);
  const keep = async (side: string) => {
    if (side === "none" && !window.confirm(blind ? "Keep neither side? The patches remain available for review." : "Keep neither side? Both worktrees are removed.")) return;
    setBusy(side);
    try {
      const r = await post<{ applied: string[]; warnings: string[] }>(`/v1/afk/races/${encodeURIComponent(race.id)}/keep`, { side });
      const result = side === "none" ? "Kept neither side." : `Kept side ${side}. Applied ${r.applied.length} files as uncommitted changes.`;
      const reveal = blind ? ` A · ${cliName(race.a.harness)} / B · ${cliName(race.b.harness)}. Patches retained for review.` : "";
      say(result + reveal + (r.warnings.length ? " " + r.warnings.join(" ") : ""), r.warnings.length > 0);
      reloadRuns();
    } catch (e: any) {
      say(e.message, true);
    } finally {
      setBusy("");
    }
  };
  const col = (side: "a" | "b", r: RunItem) => {
    const check = r.record?.race?.check;
    return (
      <div className={"racecol" + (check === 0 ? " win" : "")}>
        <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
          {!blind && <Logo h={r.harness} theme={theme} />}
          <b style={{ fontWeight: 600 }}>Side {side}</b>
          {!blind && <span className="muted">{routeText(r.harness, r.model)}</span>}
        </div>
        <div className="faint" style={{ fontSize: 12.5 }}>
          {blind ? r.record?.race?.verdict ?? "unchecked" : check == null ? "no check ran" : check === 0 ? <span className="good">passed the check</span> : <span className="bad">failed the check (exit {check})</span>}
          {blind && r.record?.exit !== 0 && <span className="bad"> · agent failed</span>}
          {r.record?.files_changed != null ? ` · ${r.record.files_changed} files` : ""}
          {!blind && r.record?.duration_s ? ` · ${span(r.record.duration_s)}` : ""}
        </div>
        {!blind && <Steps events={ev[side].events} max={6} />}
        <div style={{ display: "flex", gap: 8 }}>
          {blind ? <button className="btn sm" type="button" disabled={!r.changes} onClick={() => setInspect(inspect === side ? null : side)}>{inspect === side ? "Hide patch" : "Inspect patch"}</button> : <Link to={"/runs/" + r.id} className="btn sm">Look at its changes</Link>}
          <button className="btn sm pri" type="button" disabled={!canManage || !!busy || (blind && !r.changes)} onClick={() => keep(side)}>
            {busy === side ? "Keeping…" : "Keep " + side}
          </button>
        </div>
      </div>
    );
  };
  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 18 }}>
      <div>
        <div className="faint" style={{ fontSize: 12.5 }}>Race <span className="mono">{shortID(race.id)}</span>{!blind && ` · finished ${clock(race.ended)}`}</div>
        <h1 style={{ margin: "6px 0 0", fontSize: 22, fontWeight: 600 }}>{blind ? "Blind patch review" : runTitle(race.a)}</h1>
        {blind && <p className="muted">Inspecting a patch may reveal its author. Your decision keeps the worktrees with changes.</p>}
      </div>
      <div className="racecols">
        {col("a", race.a)}
        {col("b", race.b)}
      </div>
      {inspect && <div><h2>Patch {inspect}</h2><Changes files={diff.files} cut={diff.data?.cut} loading={diff.loading} error={diff.error} /></div>}
      <div>
        <button className="btn danger" type="button" disabled={!canManage || !!busy} onClick={() => keep("none")}>Keep neither</button>
      </div>
    </div>
  );
}

function ReviewPlan({ plan, reload }: { plan: PlanRow; reload: () => void }) {
  const { canManage, say } = useShared();
  const [busy, setBusy] = useState(false);
  const clear = async () => {
    setBusy(true);
    try {
      const r = await post<{ said: string }>("/v1/afk/plans/clear-marks");
      say(r.said || "Cleared.");
      reload();
    } catch (e: any) {
      say(e.message, true);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 16 }}>
      <div>
        <div className="faint" style={{ fontSize: 12.5 }}>Plan set aside</div>
        <h1 style={{ margin: "6px 0 0", fontSize: 22, fontWeight: 600 }}>{plan.Plan || plan.Harness}</h1>
      </div>
      <p className="muted" style={{ margin: 0, maxWidth: 620 }}>
        {plan.Note || "A run failed on this plan, so AFK routes around it for a while."} AFK comes back to it by itself when the mark runs out. If you know it works again, clear the marks now.
      </p>
      <div>
        <button className="btn" type="button" disabled={!canManage || busy} onClick={clear}>{busy ? "Clearing…" : "Clear the marks"}</button>
      </div>
    </div>
  );
}
