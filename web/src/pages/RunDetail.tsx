import { useEffect, useState } from "react";
import type { RunView } from "../api";
import { Bar, Link, useLoad, useShared } from "../App";
import { ChangeButtons, Changes, diffTotals, Rating, stepLines, Steps, useDiff, useEvents } from "../parts";
import { cliName, dayClock, Logo, pct, routeText, runTitle, shortID, span } from "../ui";
import { statusOf } from "./Runs";

export function RunDetail({ id }: { id: string }) {
  const { theme, tick, reloadRuns } = useShared();
  const v = useLoad<RunView>(`/v1/afk/runs/${encodeURIComponent(id)}`, [tick.runs]);
  const run = v.data?.run;
  const live = run?.status === "running";
  const [tab, setTab] = useState<"changes" | "steps" | "answer">("changes");
  const diff = useDiff(run?.changes ? id : null, [run?.ended, run?.changes]);
  const ev = useEvents(run?.events ? id : null, live);
  useEffect(() => {
    if (run && !run.changes && tab === "changes") setTab(run.events ? "steps" : "answer");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [run?.changes, run?.events]);

  if (v.error) {
    return (
      <>
        <Bar>
          <Link to="/runs" className="muted">Runs</Link>
          <span className="faint">/</span>
          <span className="mono">{shortID(id)}</span>
        </Bar>
        <div className="main"><div className="err">{v.error}</div></div>
      </>
    );
  }
  if (!run) return (<><Bar><span>Runs</span></Bar><div className="main"><div className="empty">Loading…</div></div></>);
  const rec = v.data?.record;
  const job = v.data?.job;
  const st = statusOf(run);
  const t = diffTotals(diff.files);
  const route = rec?.route;
  const lastTokens = [...ev.events].reverse().find((e) => e.kind === "tokens");
  // A running run has no record yet: its route is the one its events
  // say it was routed to.
  const routed = [...ev.events].reverse().find((e) => e.harness);
  const harness = run.harness || routed?.harness || "";
  const model = run.model || routed?.model || "";

  return (
    <>
      <Bar
        right={
          <div style={{ marginLeft: "auto" }}>
            <ChangeButtons run={run} after={() => { v.reload(); reloadRuns(); }} />
          </div>
        }
      >
        <Link to="/runs" className="muted" >Runs</Link>
        <span className="faint">/</span>
        <span className="mono">{shortID(id)}</span>
        {st.cls === "need" && (
          <span className="chip plain" style={{ color: "var(--warn)", borderColor: "color-mix(in srgb, var(--warn) 40%, var(--line))", background: "var(--warn-bg)" }}>
            <span className="dot" style={{ background: "var(--warn)" }} /> Changes wait for you
          </span>
        )}
        {live && <span className="chip plain"><span className="dot pulse" /> Running</span>}
      </Bar>
      <div className="rd">
        <div className="rmain">
          <div>
            <h1>{runTitle(run)}</h1>
            <div className="meta">
              {harness && (
                <span style={{ display: "inline-flex", gap: 8, alignItems: "center" }}>
                  <Logo h={harness} theme={theme} size="sm" />
                  {routeText(harness, model, route?.effort)}
                </span>
              )}
              <span>{run.where === "bg" ? "background" : run.where}</span>
              <span>{run.ended ? `finished ${dayClock(run.ended)}` : `started ${dayClock(run.started)}`}{rec?.duration_s ? ` · ${span(rec.duration_s)}` : ""}</span>
              {diff.files.length > 0 && (
                <span>
                  {diff.files.length} files <span className="good mono">+{t.add}</span> <span className="bad mono">−{t.del}</span>
                </span>
              )}
              {rec?.race?.check != null && (rec.race.check === 0 ? <span className="good">check passed</span> : <span className="bad">check failed</span>)}
              {rec?.race?.verdict && <span>Check · {rec.race.verdict}</span>}
              {rec?.adaptive && <span>Check · {rec.adaptive.verdict} · {rec.adaptive.reason}</span>}
              <span className={st.cls === "fail" ? "bad" : ""}>{st.label}</span>
            </div>
          </div>
          <div className="tabs" role="tablist">
            {run.changes && (
              <button className={"tab" + (tab === "changes" ? " on" : "")} type="button" role="tab" aria-selected={tab === "changes"} onClick={() => setTab("changes")}>
                Changes <span className="faint">{diff.files.length || ""}</span>
              </button>
            )}
            <button className={"tab" + (tab === "steps" ? " on" : "")} type="button" role="tab" aria-selected={tab === "steps"} onClick={() => setTab("steps")} disabled={!run.events}>
              Steps <span className="faint">{stepLines(ev.events).length || ""}</span>
            </button>
            <button className={"tab" + (tab === "answer" ? " on" : "")} type="button" role="tab" aria-selected={tab === "answer"} onClick={() => setTab("answer")}>
              Final message
            </button>
          </div>
          {tab === "changes" && <Changes files={diff.files} cut={diff.data?.cut} loading={diff.loading} error={diff.error} />}
          {tab === "steps" && (ev.error ? <div className="err">{ev.error}</div> : <Steps events={ev.events} live={live} />)}
          {tab === "answer" &&
            (job?.answer ? (
              <div className="outbox">{job.answer}</div>
            ) : (
              <div className="empty" style={{ textAlign: "left", padding: 0 }}>
                {run.where === "bg" ? (job?.error ? <span className="bad">{job.error}</span> : "No answer yet.") : "AFK keeps a background run's answer. A run in AFK showed its answer where it ran, and a served call's went to its caller: neither is kept."}
              </div>
            ))}
          {rec && !live && <Rating run={run} onRated={v.reload} />}
        </div>
        <aside className="rside">
          {job?.prompt && (
            <div className="sbox">
              <div className="sh">Task</div>
              <div className="task">{job.prompt}</div>
              <div className="faint" style={{ fontSize: 12 }}>Background runs keep the whole task on this computer.</div>
            </div>
          )}
          <div className="sbox">
            <div className="sh">Route</div>
            <div className="rt">
              {harness && <Logo h={harness} theme={theme} size="md" />}
              <div>
                <div style={{ fontWeight: 600 }}>{harness ? routeText(harness, model, route?.effort) : "Not routed yet"}</div>
                <div className="faint" style={{ fontSize: 12 }}>{rec?.pick === "afk" ? "AFK's pick" : rec?.pick === "yours" ? "your pick" : route?.cost_class ? route.cost_class : ""}</div>
              </div>
            </div>
            {rec?.passed_over && (
              <div className="rt" style={{ opacity: 0.85 }}>
                <Logo h={rec.passed_over.harness} theme={theme} size="md" />
                <div>
                  <div>{routeText(rec.passed_over.harness, rec.passed_over.model)}</div>
                  <div className="faint" style={{ fontSize: 12 }}>AFK's pick, passed over</div>
                </div>
              </div>
            )}
            {job?.mode && <div className="faint" style={{ fontSize: 12.5 }}>Permission mode <span className="mono">{job.mode}</span>.</div>}
          </div>
          {route?.entitlement_pool && (
            <div className="sbox">
              <div className="sh">Plan used <span className="basis">reported by {cliName(run.harness)}</span></div>
              <div><b>{route.entitlement_pool}</b></div>
              {rec?.pool_before != null || rec?.pool_after != null ? (
                <>
                  {rec?.pool_before != null && (
                    // Drawn only from figures the CLI gave: without the
                    // start there is nothing to draw.
                    <div className="bar2">
                      <span className="b1" style={{ width: `${Math.max(0, 100 - rec.pool_before)}%` }} />
                      {rec.pool_after != null && <span className="b2" style={{ width: `${Math.max(0, rec.pool_before - rec.pool_after)}%` }} />}
                    </div>
                  )}
                  <div style={{ display: "flex", fontSize: 12.5 }}>
                    <span>{pct(rec?.pool_before)} left at the start</span>
                    <span style={{ marginLeft: "auto" }}>{pct(rec?.pool_after)} left at the end</span>
                  </div>
                  <div className="faint" style={{ fontSize: 12.5 }}>Other work on the plan at the same time counts too, so not all of the difference is this run's.</div>
                </>
              ) : (
                <div className="faint" style={{ fontSize: 12.5 }}>The plan's figures weren't recorded for this run.</div>
              )}
            </div>
          )}
          <div className="sbox">
            <div className="sh">Tokens and context {rec?.tokens || lastTokens ? <span className="basis">reported by {cliName(harness)}</span> : null}</div>
            {rec?.tokens || lastTokens ? (
              <dl className="rkv">
                <dt>Input</dt>
                <dd className="mono">{num(rec?.tokens?.input ?? lastTokens?.input)}</dd>
                <dt>Output</dt>
                <dd className="mono">{num(rec?.tokens?.output ?? lastTokens?.output)}</dd>
                {lastTokens?.used ? (
                  <>
                    <dt>Context</dt>
                    <dd>{Math.round(lastTokens.used / 1000)}k{lastTokens.window ? ` of ${Math.round(lastTokens.window / 1000)}k` : ""}</dd>
                  </>
                ) : null}
              </dl>
            ) : (
              <div className="faint" style={{ fontSize: 12.5 }}>{cliName(harness) || "The CLI"} reported no token counts for this run.</div>
            )}
          </div>
          <div className="sbox">
            <div className="sh">Where</div>
            <dl className="rkv">
              {diff.data?.repo && (<><dt>Repo</dt><dd className="mono">{diff.data.repo}</dd></>)}
              {(rec?.worktree || diff.data?.branch) && (<><dt>Changes</dt><dd className="mono">{rec?.worktree || diff.data?.branch}{rec?.commits ? ` · ${rec.commits} commits` : ""}</dd></>)}
              {rec?.dir && (<><dt>Folder</dt><dd className="mono">{rec.dir}</dd></>)}
              <dt>Started</dt>
              <dd>{dayClock(run.started)}{rec?.duration_s ? ` · took ${span(rec.duration_s)}` : ""}</dd>
              <dt>Run</dt>
              <dd className="mono">{run.id}</dd>
            </dl>
          </div>
        </aside>
      </div>
    </>
  );
}

// num is a count the CLI gave, or "unknown" when it gave none.
function num(n: number | null | undefined): string {
  return n == null ? "unknown" : n.toLocaleString();
}
