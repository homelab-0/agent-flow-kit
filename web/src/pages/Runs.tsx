import { useMemo, useState } from "react";
import { post, type PlanRow, type RunItem, type StatusView } from "../api";
import { Bar, Link, navigate, useLoad, useShared } from "../App";
import { Steps, useEvents } from "../parts";
import { clock, cliName, dayClock, Icon, Logo, pct, routeText, runTitle, shortID, shortSpan, since, span } from "../ui";

const whereName: Record<string, string> = { bg: "background", here: "here", serve: "served", race: "race", acp: "editor (ACP)", mcp: "MCP" };

export function statusOf(r: RunItem): { label: string; cls: string; icon: string } {
  if (r.status === "running") return { label: "Running", cls: "", icon: "dot" };
  if (r.status === "queued") return { label: "Queued", cls: "", icon: "pause" };
  if (r.changes && r.where !== "race") return { label: "Review changes", cls: "need", icon: "file" };
  if (r.record?.race && r.record.race.kept == null && r.changes) return { label: "Pick a side", cls: "need", icon: "race" };
  switch (r.status) {
    case "done":
      return { label: "Done", cls: "", icon: "check" };
    case "failed":
      return { label: "Failed", cls: "fail", icon: "x" };
    case "stopped":
      return { label: "Stopped", cls: "", icon: "pause" };
  }
  return { label: "Unknown", cls: "", icon: "warn" };
}

export function Runs() {
  const { runs, runsError, theme, tick, canManage, canStart } = useShared();
  const status = useLoad<{ view: StatusView }>("/v1/afk/status", [tick.plans]);
  const [filter, setFilter] = useState<"all" | "changes" | "unrated" | "failed">("all");
  const [cli, setCli] = useState("");
  const [where, setWhere] = useState("");
  const [starting, setStarting] = useState(false);
  // The table draws 300 rows at a time; Show more draws the next 300.
  const [rows, setRows] = useState(300);

  const list = runs ?? [];
  const running = list.filter((r) => r.status === "running");
  const queued = list.filter((r) => r.status === "queued");
  const history = list.filter((r) => r.status !== "running" && r.status !== "queued");
  const clis = [...new Set(history.map((r) => r.harness).filter(Boolean))] as string[];
  const wheres = [...new Set(history.map((r) => r.where).filter(Boolean))] as string[];
  const counts = {
    changes: history.filter((r) => r.changes).length,
    unrated: history.filter((r) => r.record && !r.record.outcome && r.where !== "serve").length,
    failed: history.filter((r) => r.status === "failed").length,
  };
  const shown = history.filter((r) => {
    if (filter === "changes" && !r.changes) return false;
    if (filter === "unrated" && !(r.record && !r.record.outcome && r.where !== "serve")) return false;
    if (filter === "failed" && r.status !== "failed") return false;
    if (cli && r.harness !== cli) return false;
    if (where && r.where !== where) return false;
    return true;
  });
  const [main, ...others] = running;

  return (
    <>
      <Bar>
        <span style={{ fontWeight: 600, fontSize: 15 }}>Runs</span>
        <span className="faint" style={{ fontSize: 12.5 }}>
          {running.length} running · {queued.length} queued · {history.length} recorded in 30 days
        </span>
      </Bar>
      <div className="main">
        {runsError && <div className="err">{runsError}</div>}
        {canStart && (
          <div>
            {starting ? <StartRun close={() => setStarting(false)} /> : <button className="btn" type="button" onClick={() => setStarting(true)}><Icon name="plus" size={14} /> New background run</button>}
          </div>
        )}
        {(running.length > 0 || queued.length > 0) && (
          <div className="live">
            {main ? <LiveCard run={main} /> : <div className="runcard"><div className="empty">Nothing is running. {queued.length} queued.</div></div>}
            <div className="side">
              {main?.record?.route?.entitlement_pool || main?.pool ? <PlanCard run={main} plans={status.data?.view.Plans ?? []} /> : null}
              {others.map((r) => (
                <Link key={r.id} to={"/runs/" + r.id} className="mini" >
                  <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                    <span className="dot pulse" />
                    <Logo h={r.harness} model={r.model} theme={theme} size="sm" />
                    <b style={{ fontWeight: 600 }}>{runTitle(r)}</b>
                    <span className="faint mono" style={{ marginLeft: "auto", fontSize: 12 }}>{shortID(r.id)} · {shortSpan(since(r.started))}</span>
                  </div>
                  <div className="muted" style={{ fontSize: 13, marginTop: 8 }}>{routeText(r.harness, r.model)} · {whereName[r.where ?? ""] ?? r.where}</div>
                </Link>
              ))}
              {queued.map((r) => (
                <div key={r.id} className="mini">
                  <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                    <span className="dot" style={{ background: "var(--warn)" }} />
                    <b style={{ fontWeight: 600 }}>Queued</b>
                    <span className="faint mono" style={{ marginLeft: "auto", fontSize: 12 }}>{shortID(r.id)}</span>
                  </div>
                  <div className="muted" style={{ fontSize: 13, marginTop: 8 }}>{runTitle(r)}</div>
                  {r.waiting && <div className="faint" style={{ fontSize: 12.5, marginTop: 4 }}>{r.waiting}</div>}
                  {canManage && <StopButton run={r} />}
                </div>
              ))}
            </div>
          </div>
        )}

        <section>
          <div style={{ display: "flex", alignItems: "center", gap: 14, flexWrap: "wrap", marginBottom: 14 }}>
            <h2 style={{ margin: 0, fontSize: 15, fontWeight: 600 }}>History</h2>
            <div className="filters">
              {(
                [
                  ["all", "All", 0],
                  ["changes", "Changes waiting", counts.changes],
                  ["unrated", "Not rated", counts.unrated],
                  ["failed", "Failed", counts.failed],
                ] as const
              ).map(([k, label, n]) => (
                <button key={k} type="button" className={"f" + (filter === k ? " on" : "")} aria-pressed={filter === k} onClick={() => setFilter(k)}>
                  {label} {k !== "all" && <span className="faint">{n}</span>}
                </button>
              ))}
              <select className="f" value={cli} onChange={(e) => setCli(e.target.value)} aria-label="CLI">
                <option value="">CLI ▾</option>
                {clis.map((c) => <option key={c} value={c}>{cliName(c)}</option>)}
              </select>
              <select className="f" value={where} onChange={(e) => setWhere(e.target.value)} aria-label="Where">
                <option value="">Where ▾</option>
                {wheres.map((w) => <option key={w} value={w}>{whereName[w] ?? w}</option>)}
              </select>
            </div>
          </div>
          <div className="tblwrap">
            <table className="tbl runs-tbl">
              <thead>
                <tr>
                  <th>Status</th>
                  <th>Task</th>
                  <th>Route</th>
                  <th>Where</th>
                  <th>Started</th>
                  <th>Took</th>
                  <th>Changes</th>
                  <th>Rating</th>
                </tr>
              </thead>
              <tbody>
                {shown.slice(0, rows).map((r) => {
                  const st = statusOf(r);
                  const rec = r.record;
                  return (
                    <tr key={r.id} className={"click" + (st.cls === "need" ? " need" : "")} onClick={() => navigate("/runs/" + r.id)}>
                      <td>
                        <span className={"st " + st.cls}>
                          <span className="i"><Icon name={st.icon} size={11} /></span>
                          {st.label}
                          {st.cls === "need" && <span className="go">›</span>}
                          {r.status === "failed" && rec && rec.exit > 0 && <span className="x">{rec.exit}</span>}
                        </span>
                      </td>
                      <td style={{ maxWidth: 380, overflow: "hidden", textOverflow: "ellipsis" }} title={runTitle(r)}>
                        <Link to={"/runs/" + r.id} className="rowlink">{runTitle(r)}</Link>
                      </td>
                      <td>
                        <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
                          <Logo h={r.harness} model={r.model} theme={theme} size="sm" />
                          {routeText(r.model || r.harness, rec?.route?.effort)}
                        </span>
                      </td>
                      <td className="muted">{whereName[r.where ?? ""] ?? r.where}</td>
                      <td className="mono">{dayClock(r.started)}</td>
                      <td className="mono">{rec?.duration_s ? span(rec.duration_s) : "—"}</td>
                      <td>{changesCell(r)}</td>
                      <td className="muted">{rec?.outcome ? { solved: "Solved", partly: "Partly", "wrong-pick": "Wrong pick" }[rec.outcome] ?? rec.outcome : "—"}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
            {shown.length === 0 && <div className="empty">{runs ? "No runs match." : "Loading…"}</div>}
            {shown.length > rows && (
              <div style={{ padding: 12, textAlign: "center" }}>
                <button className="btn sm" type="button" onClick={() => setRows((n) => n + 300)}>
                  Show more ({shown.length - rows} left)
                </button>
              </div>
            )}
          </div>
          <p className="faint" style={{ fontSize: 12.5 }}>
            A task's name is its first line, kept on this computer while runs.titles is on. Served calls never keep one.
          </p>
        </section>
      </div>
    </>
  );
}

function changesCell(r: RunItem) {
  const rec = r.record;
  if (r.where === "serve") return <span className="muted">answer only</span>;
  if (r.changes) return <span className="mint">waiting{rec?.files_changed != null ? ` · ${rec.files_changed} files` : ""}</span>;
  if (rec?.commits) return <span className="mono">{rec.commits} {rec.commits === 1 ? "commit" : "commits"}</span>;
  if (rec?.files_changed) return <span className="mono">{rec.files_changed} files</span>;
  if (rec?.files_changed === 0) return <span className="muted">none</span>;
  return <span className="faint">—</span>;
}

function LiveCard({ run }: { run: RunItem }) {
  const { theme, canManage } = useShared();
  const { events } = useEvents(run.id, true);
  return (
    <div className="runcard">
      <div className="rhead">
        <Logo h={run.harness} model={run.model} theme={theme} size="md" />
        <div style={{ flex: 1, minWidth: 220 }}>
          <div className="muted" style={{ fontSize: 12.5, display: "flex", gap: 6, alignItems: "center" }}>
            <span className="dot pulse" /> Running {span(since(run.started))} · {whereName[run.where ?? ""] ?? run.where} · <span className="mono">{shortID(run.id)}</span>
          </div>
          <Link to={"/runs/" + run.id} className="" >
            <div style={{ fontSize: 17, fontWeight: 600, marginTop: 4 }}>{runTitle(run)}</div>
          </Link>
          <div className="faint" style={{ fontSize: 12.5, marginTop: 4 }}>{routeText(run.harness, run.model)}</div>
        </div>
        <div style={{ display: "flex", gap: 8 }}>
          {run.where === "bg" && canManage && <StopButton run={run} />}
        </div>
      </div>
      <div className="prog"><span style={{ width: "100%", opacity: 0.35 }} /></div>
      {run.events ? <Steps events={events} live max={12} /> : <div className="empty">This run reports no steps.</div>}
    </div>
  );
}

function StopButton({ run }: { run: RunItem }) {
  const { say, reloadRuns } = useShared();
  const [busy, setBusy] = useState(false);
  return (
    <button
      className="btn danger sm"
      type="button"
      disabled={busy}
      onClick={async () => {
        if (!window.confirm(`Stop ${run.id}? A run that has started stops after saving what it did.`)) return;
        setBusy(true);
        try {
          await post(`/v1/afk/runs/${encodeURIComponent(run.id)}/stop`);
          say(`Asked ${run.id} to stop.`);
          reloadRuns();
        } catch (e: any) {
          say(e.message, true);
        } finally {
          setBusy(false);
        }
      }}
    >
      Stop
    </button>
  );
}

function PlanCard({ run, plans }: { run: RunItem; plans: PlanRow[] }) {
  const { theme } = useShared();
  const plan = useMemo(() => plans.find((p) => p.Harness === run.harness), [plans, run.harness]);
  if (!plan) return null;
  // The run's figure is the plan's headroom, which is its tightest
  // window: compare it with the same.
  const fiveTighter = plan.FiveHour != null && (plan.Week == null || plan.FiveHour < plan.Week);
  const left = fiveTighter ? plan.FiveHour : plan.Week;
  const win = fiveTighter ? "5h" : plan.Week != null ? "week" : "";
  const before = run.record?.pool_before;
  return (
    <div className="mini">
      <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
        <Logo h={plan.Harness} theme={theme} size="sm" />
        <b style={{ fontWeight: 600 }}>{plan.Plan || plan.Harness}</b>
        <span className="faint" style={{ marginLeft: "auto", fontSize: 12 }}>{win}</span>
      </div>
      <div style={{ display: "flex", alignItems: "baseline", gap: 8, marginTop: 10 }}>
        {left == null ? <span className="hatch" style={{ width: 60, height: 16 }} title="The CLI reports no figure" /> : <span className="num">{pct(left)}</span>}
        <span className="faint" style={{ fontSize: 12.5 }}>{left == null ? "unknown: the CLI reports no figure" : "left" + (before != null ? ` · was ${before}% when ${shortID(run.id)} started at ${clock(run.started)}` : "")}</span>
      </div>
      {left != null && <div className={"meter" + (left < 10 ? " out" : left < 25 ? " low" : "")} style={{ marginTop: 10 }}><span style={{ width: `${left}%` }} /></div>}
      {plan.Note && <div className="faint" style={{ fontSize: 12, marginTop: 8 }}>{plan.Note}</div>}
      {(plan.Limits ?? []).filter((l) => l.Avoided).map((l, i) => (
        <div key={i} className="warn" style={{ fontSize: 12.5, marginTop: 10 }}>{l.Label} is 90% or more used, so AFK keeps off it</div>
      ))}
    </div>
  );
}

function StartRun({ close }: { close: () => void }) {
  const { say, reloadRuns } = useShared();
  const repos = useLoad<{ repos: string[] }>("/v1/afk/repos");
  const [prompt, setPrompt] = useState("");
  const [repo, setRepo] = useState("");
  // "" is no mode picked: edits, unless the checkout's own
  // permissions.default is narrower (as afk bg without --mode).
  const [mode, setMode] = useState("");
  const [busy, setBusy] = useState(false);
  const list = repos.data?.repos ?? [];
  const lookupFailed = !!repos.error && !repos.data;
  const chosen = repo || list[0] || "";
  const go = async () => {
    setBusy(true);
    try {
      const r = await post<{ run: string }>("/v1/afk/runs", { prompt, repo: chosen, mode });
      say(`Queued ${r.run}. It starts as soon as a plan has room.`);
      reloadRuns();
      close();
    } catch (e: any) {
      say(e.message, true);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="box" style={{ padding: 16, display: "flex", flexDirection: "column", gap: 12, maxWidth: 760 }}>
      <b>New background run</b>
      <textarea className="input" rows={4} placeholder="What should it do?" value={prompt} onChange={(e) => setPrompt(e.target.value)} />
      <div style={{ display: "flex", gap: 10, flexWrap: "wrap", alignItems: "center" }}>
        <select className="input" value={chosen} onChange={(e) => setRepo(e.target.value)} aria-label="Checkout" style={{ flex: "1 1 280px" }}>
          {list.length === 0 && <option value="">{lookupFailed ? "Couldn't list the checkouts" : repos.loading && !repos.data ? "Reading the checkouts…" : "No checkout yet: start the first run in one from the terminal"}</option>}
          {list.map((r) => <option key={r} value={r}>{r}</option>)}
        </select>
        {lookupFailed && (
          <button className="btn sm ghost" type="button" onClick={repos.reload} title={repos.error}>
            Try again
          </button>
        )}
        <div className="seg" role="group" aria-label="Mode">
          {[["", "checkout's default"], ["read-only", "read-only"], ["edits", "edits"]].map(([m, label]) => (
            <button key={m} type="button" className={mode === m ? "on" : ""} aria-pressed={mode === m} onClick={() => setMode(m)}>{label}</button>
          ))}
        </div>
      </div>
      <div className="faint" style={{ fontSize: 12.5 }}>The checkout's default is edits, or read-only where the checkout's permissions say so. It runs in a worktree of its own, from your last commit; its changes wait here for you. AFK picks the route.</div>
      <div style={{ display: "flex", gap: 8 }}>
        <button className="btn pri" type="button" disabled={busy || !prompt.trim() || !chosen} onClick={go}>{busy ? "Queueing…" : "Queue it"}</button>
        <button className="btn ghost" type="button" onClick={close}>Cancel</button>
      </div>
    </div>
  );
}
