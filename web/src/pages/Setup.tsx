import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import { post } from "../api";
import { SigninBox, useSignin } from "./RemoteSignIn";
import type { APIView, CatalogView, ConfigData, ConfigRow, GGUFFit, GPUNow, GPUNowView, HarnessRow, LocalEngine, LocalModelsView, LocalRun, Machine, MachineGPU, ModelFit, ModelSource, SearchReport } from "../api";
import { Bar, Link, navigate, useLoad, useShared } from "../App";
import { cliName, dayClock, familyLogo, Icon, Logo, routeText, shortID, span, Toggle } from "../ui";

export function Setup({ view }: { view: string }) {
  if (view === "keys") return <Keys />;
  if (view === "settings") return <Settings />;
  if (view === "machine") return <ThisMachine />;
  if (view === "models") return <LocalModels />;
  if (view === "engines") return <LocalEngines />;
  return <Tools />;
}

function SetupTabs({ on }: { on: "tools" | "keys" | "settings" | "machine" | "models" | "engines" }) {
  const tabs: [string, string, string][] = [
    ["tools", "/setup", "CLIs and tools"],
    ["keys", "/setup/keys", "Keys and serve"],
    ["settings", "/setup/settings", "Settings"],
    ["machine", "/setup/machine", "This machine"],
    ["models", "/setup/models", "Local models"],
    ["engines", "/setup/engines", "Engines"],
  ];
  // On a narrow screen the strip scrolls; keep the open section in view.
  const nav = useRef<HTMLElement>(null);
  useEffect(() => {
    nav.current?.querySelector<HTMLElement>("a.on")?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [on]);
  return (
    <nav ref={nav} className="subtabs" aria-label="Sections">
      {tabs.map(([k, to, label]) => (
        <Link key={k} to={to} className={k === on ? "on" : ""}>
          {label}
        </Link>
      ))}
    </nav>
  );
}

function LockLine({ children }: { children: React.ReactNode }) {
  return (
    <div className="lockline">
      <span className="lockic"><Icon name="lock" size={12} /></span>
      <span>{children}</span>
    </div>
  );
}

// ---- CLIs and tools.

interface HarnessesResp {
  view: { Rows: HarnessRow[] | null; AutoDiscover: boolean };
}

interface Matrix {
  Source: string;
  Cols: string[] | null;
  Unsupported: string[] | null;
  Rows: { Name: string; Via?: string; Cells: Record<string, string> | null; Notes?: Record<string, string> | null; Project?: boolean; Status?: string; Tools?: number }[] | null;
  Drift: { Skill?: string; Server?: string; Harness: string; Project?: boolean; Lines?: number; Modified?: string }[] | null;
  Pending: number;
  Problems: string[] | null;
}

const cellClass = (c: string) => {
  switch (c) {
    case "synced":
    case "native":
    case "global":
      return ["m on", "in sync"];
    case "drifted":
    case "conflict":
      return ["m drift", c === "conflict" ? "an entry of the CLI's own with this name" : "edited in the CLI since AFK wrote it"];
    case "off":
      return ["m off", "off for this CLI"];
    case "pending":
      return ["m pend", "written at the next sync"];
    case "unsupported":
    case "error":
      return ["m na", "this CLI can't load it"];
  }
  return ["m na", c || "not there"];
};

function Tools() {
  const { theme, tick, canManage, canStart, say } = useShared();
  const h = useLoad<HarnessesResp>("/v1/afk/harnesses", [tick.config]);
  const si = useSignin(() => h.reload());
  const sk = useLoad<{ view: Matrix }>("/v1/afk/skills", [tick.config]);
  const mcp = useLoad<{ view: Matrix }>("/v1/afk/mcp", [tick.config]);
  const [panel, setPanel] = useState<"mcp" | "skills">("mcp");
  const [busy, setBusy] = useState(false);
  const rows = h.data?.view.Rows ?? [];
  const installed = rows.filter((r) => r.Installed);
  const missing = rows.filter((r) => !r.Installed);
  const drifts = (sk.data?.view.Drift?.length ?? 0) + (mcp.data?.view.Drift?.length ?? 0);
  const signedOut = installed.filter((r) => /signed out|expired|no login/i.test(r.SignIn));
  const look = drifts + signedOut.length;

  const act = async (kind: "skills" | "mcp", op: string, name = "", cli = "") => {
    setBusy(true);
    try {
      const r = await post<{ said: string }>(`/v1/afk/${kind}/${op}`, { name, cli });
      say(r.said || "Done.");
      (kind === "skills" ? sk : mcp).reload();
    } catch (e) {
      say(String((e as Error).message ?? e), true);
    } finally {
      setBusy(false);
    }
  };
  const m = panel === "mcp" ? mcp : sk;
  const mv = m.data?.view;

  return (
    <>
      <Bar
        right={
          <span style={{ marginLeft: "auto", display: "flex", alignItems: "center", gap: 10 }}>
            <button className="btn sm" type="button" onClick={() => { h.reload(); sk.reload(); mcp.reload(); }}>Ask again</button>
          </span>
        }
      >
        <span style={{ fontWeight: 600, fontSize: 15 }}>Setup</span>
        <SetupTabs on="tools" />
      </Bar>
      <main className="main">
        <div>
          <h1 style={{ margin: 0, fontSize: 22, fontWeight: 600, letterSpacing: "-.015em" }}>
            {h.data ? `${installed.length} CLI${installed.length === 1 ? "" : "s"} installed.${look ? ` ${look} thing${look === 1 ? " needs" : "s need"} a look.` : " Nothing needs a look."}` : "CLIs and tools"}
          </h1>
          <p className="muted" style={{ margin: "6px 0 0", maxWidth: 760 }}>
            What AFK found on this computer, as each CLI reports it. Installing and updating run code, so they stay in a terminal or the TUI's CLIs tab. {canStart ? "Sign in runs a CLI's own sign-in here and shows you the vendor's link, to open on any computer." : "Signing in from here needs web.control set to manage+start-runs."}
          </p>
        </div>
        {h.error && <div className="err">{h.error}</div>}
        <SigninBox flow={si.flow} err={si.err} setFlow={si.setFlow} setErr={si.setErr} />
        <section className="box" style={{ overflow: "hidden" }}>
          <div style={{ overflowX: "auto" }}>
            <table className="tbl clis">
              <thead>
                <tr>
                  <th>CLI</th>
                  <th>Signed in</th>
                  <th>Routes</th>
                  <th>Models</th>
                  <th>Version</th>
                  <th>Usage</th>
                </tr>
              </thead>
              <tbody>
                {installed.map((r) => (
                  <tr key={r.Name}>
                    <td>
                      <span className="clin"><Logo h={r.Name} theme={theme} size="md" /><b>{r.Display || cliName(r.Name)}</b></span>
                    </td>
                    <td>
                      <div>{r.SignIn}</div>
                      {r.Note && <div className="faint" style={{ fontSize: 12 }}>{r.Note}</div>}
                      {/signed out|expired|no login/i.test(r.SignIn) && (r.Login || r.LoginNote) && !(r.Remote && canStart) && (
                        <div className="faint" style={{ fontSize: 12 }}>{r.Login ? <>sign in: <span className="mono">{r.Login}</span></> : r.LoginNote}</div>
                      )}
                      {r.Remote && canStart && (
                        <button className={/signed out|expired|no login/i.test(r.SignIn) ? "btn sm pri" : "btn sm ghost"} type="button" style={{ marginTop: 4 }} disabled={si.busy} title={si.busy ? "another sign-in is going on" : undefined} onClick={() => si.start(r.Name)}>
                          {/signed out|expired|no login/i.test(r.SignIn) ? "Sign in" : "Sign in again"}
                        </button>
                      )}
                    </td>
                    <td className="muted">{r.Routes}</td>
                    <td className="mono" title={(r.Models ?? []).join(", ")}>{(r.Models ?? []).length || "—"}</td>
                    <td>
                      <span className="mono">{r.Version || "unknown"}</span>
                      {r.Update && <div className="faint" style={{ fontSize: 12 }}>update: <span className="mono">{r.Update}</span></div>}
                    </td>
                    <td className="muted" style={{ fontSize: 12.5 }}>{r.Usage || "unknown"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {missing.length > 0 && (
            <div className="kfoot faint" style={{ display: "flex", gap: 10, flexWrap: "wrap", alignItems: "center", borderRadius: 0 }}>
              <span>Not installed:</span>
              {missing.map((r) => (
                <span key={r.Name} className="chip plain" title={r.Install ? `install: ${r.Install}` : "no install path AFK knows here"}>
                  {r.Display || r.Name}
                </span>
              ))}
              <span>Add one with <span className="mono">afk harness add</span>.</span>
            </div>
          )}
        </section>

        <section className="box" style={{ minWidth: 0 }}>
          <div className="boxh">
            <div className="subtabs" role="tablist">
              <button type="button" role="tab" aria-selected={panel === "mcp"} className={panel === "mcp" ? "on" : ""} onClick={() => setPanel("mcp")}>
                MCP servers {mcp.data?.view.Drift?.length ? <span className="warn">· {mcp.data.view.Drift.length}</span> : null}
              </button>
              <button type="button" role="tab" aria-selected={panel === "skills"} className={panel === "skills" ? "on" : ""} onClick={() => setPanel("skills")}>
                Skills {sk.data?.view.Drift?.length ? <span className="warn">· {sk.data.view.Drift.length}</span> : null}
              </button>
            </div>
            <span className="faint" style={{ fontSize: 12.5 }}>
              {mv ? `${mv.Rows?.length ?? 0} from ${mv.Source}, written into each CLI's own ${panel === "mcp" ? "config" : "format"}` : ""}
            </span>
            {canManage && (
              <span style={{ marginLeft: "auto" }}>
                <button className="btn sm" type="button" disabled={busy || !mv} onClick={() => act(panel, "sync")}>
                  Sync{mv?.Pending ? ` ${mv.Pending}` : ""}
                </button>
              </span>
            )}
          </div>
          <div className="pbody">
            {m.error && <div className="err">{m.error}</div>}
            {mv && (mv.Rows?.length ?? 0) === 0 && <div className="empty" style={{ textAlign: "left", padding: 0 }}>None yet. {panel === "mcp" ? "afk mcp add" : "afk skills add"} adds one.</div>}
            {mv && (mv.Rows?.length ?? 0) > 0 && (
              <div style={{ overflowX: "auto" }}>
                <table className="mx">
                  <thead>
                    <tr>
                      <th style={{ textAlign: "left" }} />
                      {(mv.Cols ?? []).map((c) => (
                        <th key={c} title={cliName(c)}><Logo h={c} theme={theme} size="sm" /></th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {(mv.Rows ?? []).map((r) => (
                      <tr key={(r.Project ? "p:" : "") + r.Name}>
                        <th>
                          <span className="mono">{r.Name}</span>
                          <span className="faint">{[r.Via, r.Project ? "this project" : "", r.Status && r.Status !== "untested" ? r.Status : ""].filter(Boolean).join(" · ")}</span>
                        </th>
                        {(mv.Cols ?? []).map((c) => {
                          const v = r.Cells?.[c] ?? "";
                          const [cls, why] = cellClass(v);
                          const note = r.Notes?.[c];
                          return (
                            <td key={c}>
                              <span className={cls} title={note || why}>{cls.includes("na") ? "–" : ""}</span>
                            </td>
                          );
                        })}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
            <div className="legend" style={{ color: "var(--fg3)" }}>
              <span><span className="m on" />in sync</span>
              <span><span className="m drift" />edited in the CLI</span>
              <span><span className="m pend" />at the next sync</span>
              <span><span className="m off" />off for that CLI</span>
              <span><span className="m na">–</span>can't load it</span>
            </div>
            {(mv?.Drift ?? []).map((d) => {
              const name = d.Skill ?? d.Server ?? "";
              return (
                <div className="det" key={name + d.Harness + (d.Project ? "p" : "")}>
                  <div className="deth">
                    <span className="m drift" />
                    <b>{name}</b> in <Logo h={d.Harness} theme={theme} size="sm" /> {cliName(d.Harness)} was edited since AFK wrote it
                  </div>
                  {d.Lines ? <div className="muted" style={{ fontSize: 13 }}>{d.Lines} lines differ{d.Modified ? `, changed ${dayClock(d.Modified)}` : ""}.</div> : null}
                  {canManage && !d.Project && (
                    <div className="acts">
                      <button className="btn sm" type="button" disabled={busy} onClick={() => act(panel, "restore", name, d.Harness)}>Restore AFK's copy</button>
                      <button className="btn sm" type="button" disabled={busy} onClick={() => act(panel, "keep", name, d.Harness)}>Keep {cliName(d.Harness)}'s</button>
                      <button className="btn sm ghost" type="button" disabled={busy} onClick={() => act(panel, "disable", name, d.Harness)}>Switch off for {cliName(d.Harness)}</button>
                    </div>
                  )}
                </div>
              );
            })}
            {(mv?.Problems ?? []).map((p) => (
              <div className="warn" key={p} style={{ fontSize: 12.5 }}>{p}</div>
            ))}
            <LockLine>
              {panel === "mcp" ? "Adding a server, changing its command or switching one on runs code on this computer, so that's done in the TUI (MCP tab) or with afk mcp." : "Skill text is edited in your editor, and switching a skill on is done in the TUI (Skills tab) or with afk skills."}
            </LockLine>
          </div>
        </section>
      </main>
    </>
  );
}

// ---- Keys and serve.

function Keys() {
  const { theme, tick, canManage, say, runs } = useShared();
  const k = useLoad<{ view: APIView }>("/v1/afk/keys", [tick.config]);
  const v = k.data?.view;
  const keys = v?.Keys ?? [];
  const served = (runs ?? []).filter((r) => r.where === "serve");
  const today = new Date().toDateString();
  const servedToday = served.filter((r) => r.started && new Date(r.started).toDateString() === today);
  const revoke = async (name: string) => {
    try {
      const r = await post<{ said: string }>(`/v1/afk/keys/${encodeURIComponent(name)}/revoke`);
      say(r.said);
      k.reload();
    } catch (e) {
      say(String((e as Error).message ?? e), true);
    }
  };
  const limit = (n: number, per: string) => (n > 0 ? `${n} a ${per}` : "");
  return (
    <>
      <Bar
        right={<span className="faint hide-phone" style={{ fontSize: 12.5, marginLeft: "auto" }}>the model API your gateways and apps call</span>}
      >
        <span style={{ fontWeight: 600, fontSize: 15 }}>Setup</span>
        <SetupTabs on="keys" />
      </Bar>
      <main className="main">
        {k.error && <div className="err">{k.error}</div>}
        {v && (
          <section className="serve">
            <div>
              <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                <span className={"dot" + (v.Server.Running ? " pulse" : "")} style={v.Server.Running ? undefined : { background: "var(--fg3)" }} />
                <b style={{ fontSize: 15 }}>{v.Server.Running ? "afk serve is answering" : "afk serve is off"}</b>
              </div>
              <div className="mono" style={{ fontSize: 20, marginTop: 8 }}>{v.Server.Addr || v.Server.Listen}</div>
              <div className="faint" style={{ fontSize: 12.5, marginTop: 4 }}>
                {v.Server.Open ? "reachable from the network" : "this computer only"}
                {v.Server.Running && v.Server.Since ? ` · up ${span((Date.now() - new Date(v.Server.Since).getTime()) / 1000)}` : ""}
              </div>
            </div>
            <div className="kpi">
              <div className="faint">Calls today</div>
              <div className="mono big">{servedToday.length}{(runs?.length ?? 0) >= 500 ? "+" : ""}</div>
              <div className="faint sm">{(runs?.length ?? 0) >= 500 ? "at least: counted in the last 500 runs AFK keeps" : "that reached a model, from the run records"}</div>
            </div>
            <div className="kpi">
              <div className="faint">Your subscriptions</div>
              <div style={{ fontWeight: 500, marginTop: 6 }}>{v.PlanRuns ? "Served calls may use them" : "Never used by served calls"}</div>
              <div className="faint sm" style={{ marginTop: 4 }}>
                {v.PlanRuns ? "serve.plan_runs is on: a call may run on a CLI's plan." : "With serve.plan_runs off, a call is answered only by local models, a gateway or a free pool."}
              </div>
              <div style={{ marginTop: 8 }}>
                <LockLine>It lets outside callers spend your plans, so it's changed in the TUI.</LockLine>
              </div>
            </div>
          </section>
        )}
        <section className="box" style={{ overflow: "hidden" }}>
          <div className="boxh">
            <h2>API keys</h2>
            <span className="faint" style={{ fontSize: 12.5 }}>{keys.length} key{keys.length === 1 ? "" : "s"} · each one can call only what it lists</span>
            <span style={{ marginLeft: "auto" }}>
              <LockLine>A new key is shown once, so it's made in the TUI (afk keys add) and never passes through the browser.</LockLine>
            </span>
          </div>
          <div style={{ overflowX: "auto" }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>Key</th>
                  <th>Can call</th>
                  <th>Limit</th>
                  <th>Last used</th>
                  <th style={{ textAlign: "right" }}>Calls, 24 hours</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {keys.map((key) => (
                  <tr key={key.Name} style={key.Revoked ? { opacity: 0.55 } : undefined}>
                    <td>
                      <span style={{ display: "inline-flex", alignItems: "center", gap: 9 }}>
                        <span className="keyic"><Icon name="key" size={13} /></span>
                        <b style={{ fontWeight: 500 }}>{key.Name}</b>
                        <span className="mono faint" style={{ fontSize: 11.5 }}>{key.Hint}</span>
                        {key.Revoked && <span className="chip plain">revoked</span>}
                      </span>
                    </td>
                    <td>
                      {key.Kind === "harness" ? (
                        <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
                          <Logo h={key.Harness} theme={theme} size="sm" />
                          {key.Display || cliName(key.Harness)}
                          {key.Models?.length ? <span className="faint mono" style={{ fontSize: 12 }}>{key.Models.join(", ")}</span> : null}
                        </span>
                      ) : (
                        <span className="mono" style={{ fontSize: 12 }}>{key.Asks || "afk routes"}</span>
                      )}
                    </td>
                    <td className="muted">{[limit(key.PerMinute, "minute"), limit(key.PerDay, "day"), key.Concurrent > 0 ? `${key.Concurrent} at once` : ""].filter(Boolean).join(" · ") || "none"}</td>
                    <td className="muted">{key.LastRun && new Date(key.LastRun).getFullYear() > 2000 ? dayClock(key.LastRun) : "not in the last day"}</td>
                    <td className="mono" style={{ textAlign: "right" }}>{key.Runs}</td>
                    <td style={{ textAlign: "right" }}>
                      {canManage && !key.Revoked && (
                        <button className="btn sm ghost danger" type="button" onClick={() => revoke(key.Name)}>Revoke</button>
                      )}
                    </td>
                  </tr>
                ))}
                {keys.length === 0 && (
                  <tr>
                    <td colSpan={6} className="faint">No keys yet. afk keys add makes one.</td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
          <div className="kfoot faint" style={{ borderRadius: 0 }}>Revoking works here because it only takes access away. Making or rotating a key shows the new secret once, so that happens in the TUI.</div>
        </section>
        <section className="box" style={{ overflow: "hidden" }}>
          <div className="boxh">
            <h2>Served calls</h2>
            <span className="faint" style={{ fontSize: 12.5 }}>the last {Math.min(20, served.length)} of {served.length} AFK has records for</span>
          </div>
          <div style={{ overflowX: "auto" }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Key</th>
                  <th>Answered by</th>
                  <th>Tokens, as reported</th>
                  <th>Took</th>
                  <th>Result</th>
                </tr>
              </thead>
              <tbody>
                {served.slice(0, 20).map((r) => (
                  <tr key={r.id} onClick={() => navigate(`/runs/${encodeURIComponent(r.id)}`)} style={{ cursor: "pointer" }}>
                    <td className="mono muted" style={{ fontSize: 12 }}>{dayClock(r.started)}</td>
                    <td>
                      <Link to={`/runs/${encodeURIComponent(r.id)}`} className="rowlink">{r.record?.key || <span className="faint">unknown key</span>}</Link>
                    </td>
                    <td>
                      <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
                        <Logo h={r.harness} theme={theme} size="sm" />
                        <span className="mono" style={{ fontSize: 12 }}>{routeText(r.harness, r.model)}</span>
                      </span>
                    </td>
                    <td className={"mono" + (r.record?.tokens ? "" : " faint")} style={{ fontSize: 12 }}>
                      {r.record?.tokens ? `${r.record.tokens.input.toLocaleString()} in · ${r.record.tokens.output.toLocaleString()} out` : "—"}
                    </td>
                    <td className="mono" style={{ fontSize: 12 }}>{r.record?.duration_s ? span(r.record.duration_s) : "—"}</td>
                    <td className={r.record && r.record.exit !== 0 && r.record.exit !== 130 ? "bad" : r.record?.exit === 130 ? "faint" : "good"}>{r.status === "running" ? "running" : r.record ? (r.record.exit === 0 ? "answered" : r.record.exit === 130 ? "stopped (the caller went away)" : `failed (${r.record.exit})`) : r.status}</td>
                  </tr>
                ))}
                {served.length === 0 && (
                  <tr>
                    <td colSpan={6} className="faint">No served calls in the records.</td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
          <div className="kfoot faint" style={{ borderRadius: 0 }}>
            AFK keeps no prompt or answer for a served call: only who called, what answered, the tokens the CLI or engine reported, and how it ended. A dash means nothing was reported. Run <span className="mono">{served[0] ? shortID(served[0].id) : "r-…"}</span> and the rest open in Runs.
          </div>
        </section>
      </main>
    </>
  );
}

// ---- Settings.

const isRuleKey = (k: string) => k.startsWith("route.rule.") || k.startsWith("project rule.") || k.startsWith("pack rule.") || k === "route rule (add)";
const onOff = (c?: string[]) => !!c && c.length === 2 && c.includes("on") && c.includes("off");

function current(r: ConfigRow): string {
  if (r.choices?.length) return r.choices.includes(r.value) ? r.value : r.input ?? r.value;
  return r.input ?? "";
}

function Settings() {
  const { tick, canManage, say } = useShared();
  const c = useLoad<ConfigData>("/v1/afk/config", [tick.config]);
  const want = new URLSearchParams(location.search).get("key") ?? "";
  const [group, setGroup] = useState("");
  const [q, setQ] = useState("");
  const shownWant = useRef("");
  const [edits, setEdits] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);
  const rows = useMemo(() => (c.data?.rows ?? []).filter((r) => !isRuleKey(r.key)), [c.data]);
  const groups = useMemo(() => (c.data?.groups ?? []).filter((g) => rows.some((r) => r.group === g)), [c.data, rows]);
  useEffect(() => {
    if (!c.data) return;
    // A setting asked for by its key is shown, whatever the search says.
    if (want && shownWant.current !== want) setQ("");
    shownWant.current = want;
    const g = want ? rows.find((r) => r.key === want)?.group : "";
    setGroup((cur) => g || cur || groups[0] || "");
    if (want) setTimeout(() => document.getElementById("set-" + want)?.scrollIntoView({ block: "center" }), 50);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [c.data, want]);

  const words = q.toLowerCase().split(/\s+/).filter(Boolean);
  const shown = words.length ? rows.filter((r) => words.every((w) => `${r.label} ${r.key} ${r.desc ?? ""}`.toLowerCase().includes(w))) : rows.filter((r) => r.group === group);
  const changed = Object.keys(edits);
  const byKey = Object.fromEntries(rows.map((r) => [r.key, r]));
  const set = (r: ConfigRow, v: string) =>
    setEdits((e) => {
      const n = { ...e };
      if (v === current(r)) delete n[r.key];
      else n[r.key] = v;
      return n;
    });
  const save = async () => {
    setSaving(true);
    // What Save sends; an edit made while it saves stays unsaved.
    const sent = { ...edits };
    const done: string[] = [];
    const keepUnsaved = () => setEdits((cur) => Object.fromEntries(Object.entries(cur).filter(([k, v]) => !(done.includes(k) && sent[k] === v))));
    try {
      for (const k of Object.keys(sent)) {
        await post(`/v1/afk/config/${k.split(".").map(encodeURIComponent).join(".")}`, { value: sent[k] });
        done.push(k);
      }
      say(`Saved ${done.length} setting${done.length === 1 ? "" : "s"} to config.toml.`);
      keepUnsaved();
    } catch (e) {
      say(`${done.length ? `Saved ${done.join(", ")}, then: ` : ""}${String((e as Error).message ?? e)}`, true);
      keepUnsaved();
    } finally {
      setSaving(false);
      c.reload();
    }
  };
  const editableIn = (g: string) => rows.some((r) => r.group === g && r.editable && !r.locked);
  const changedIn = (g: string) => changed.filter((k) => byKey[k]?.group === g).length;

  return (
    <>
      <Bar
        right={
          <label className="input" style={{ marginLeft: "auto", width: 280, maxWidth: "45vw", display: "flex", alignItems: "center", gap: 8 }}>
            <Icon name="search" size={14} />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={`Search ${rows.length} settings`} aria-label="Search settings" style={{ border: 0, background: "none", color: "inherit", font: "inherit", outline: "none", flex: 1, minWidth: 0 }} />
          </label>
        }
      >
        <span style={{ fontWeight: 600, fontSize: 15 }}>Setup</span>
        <SetupTabs on="settings" />
      </Bar>
      {c.error && <div className="main"><div className="err">{c.error}</div></div>}
      <div className="sbody">
        <nav className="gnavs" aria-label="Setting groups">
          {groups.map((g) => (
            <button key={g} type="button" className={"gnav" + (g === group && !words.length ? " on" : "")} onClick={() => { setGroup(g); setQ(""); }}>
              <span>{g}</span>
              {changedIn(g) ? <span className="cnt">{changedIn(g)} changed</span> : !editableIn(g) ? <span className="lockic faint"><Icon name="lock" size={12} /></span> : null}
            </button>
          ))}
          <Link to="/plans/rules" className="gnav">
            <span>Route rules</span>
            <span className="faint">›</span>
          </Link>
          <div className="navfoot faint">
            Everything with a lock, such as gateways with their keys, is changed in the TUI's Config tab or with <span className="mono">afk config</span>.
          </div>
        </nav>
        <div className="sform">
          <div className="sgroup">
            <div className="gh">
              <h2>{words.length ? `Settings matching "${q}"` : group}</h2>
              {c.data && <span className="faint mono" style={{ fontSize: 12 }}>{c.data.path}</span>}
            </div>
            {!canManage && (
              <div className="note">
                <span className="lockic"><Icon name="lock" size={12} /></span>
                <span>This browser may look only (web.control is look). Settings are changed in the TUI.</span>
              </div>
            )}
            {(c.data?.warnings ?? []).map((w) => (
              <div className="note warn" key={w}>{w}</div>
            ))}
            {shown.map((r) => (
              <SettingRow key={r.key} r={r} value={edits[r.key] ?? current(r)} changed={r.key in edits} canManage={canManage} hi={r.key === want} onChange={(v) => set(r, v)} />
            ))}
            {shown.length === 0 && <div className="empty" style={{ textAlign: "left" }}>No setting matches.</div>}
          </div>
        </div>
      </div>
      {changed.length > 0 && (
        <div className="savebar">
          <span className="dot" style={{ background: "var(--warn)" }} />
          <b style={{ fontWeight: 500 }}>{changed.length} unsaved change{changed.length === 1 ? "" : "s"}</b>
          <span className="faint mono hide-phone" style={{ fontSize: 12 }}>
            {changed.map((k) => `${k} ${(byKey[k] ? current(byKey[k]) : "gone") || "∅"} → ${edits[k] || "∅"}`).join(" · ")}
          </span>
          <span style={{ marginLeft: "auto", display: "flex", gap: 8, alignItems: "center" }}>
            <span className="faint hide-phone" style={{ fontSize: 12 }}>Saved to config.toml, the same as the TUI. The audit log notes it came from the web.</span>
            <button className="btn sm" type="button" disabled={saving} onClick={() => setEdits({})}>Discard</button>
            <button className="btn sm pri" type="button" disabled={saving} onClick={save}>{saving ? "Saving…" : "Save"}</button>
          </span>
        </div>
      )}
    </>
  );
}

function SettingRow({ r, value, changed, canManage, hi, onChange }: { r: ConfigRow; value: string; changed: boolean; canManage: boolean; hi: boolean; onChange: (v: string) => void }) {
  const locked = !r.editable || !!r.locked || !canManage;
  let control: React.ReactNode;
  if (!r.editable) control = <span className="muted" style={{ fontSize: 13 }}>{r.value || "not set"}</span>;
  else if (onOff(r.choices)) control = <Toggle on={value === "on"} locked={locked} onChange={(v) => onChange(v ? "on" : "off")} label={r.label} />;
  else if (r.choices?.length && r.choices.length <= 5 && r.choices.every((x) => x.length <= 14))
    control = (
      <div className="seg" role="radiogroup" aria-label={r.label}>
        {r.choices.map((x) => (
          <button key={x} type="button" role="radio" aria-checked={x === value} className={x === value ? "on" : ""} disabled={locked} onClick={() => onChange(x)}>
            {x}
          </button>
        ))}
      </div>
    );
  else if (r.choices?.length)
    control = (
      <select className="input" value={value} disabled={locked} onChange={(e) => onChange(e.target.value)} aria-label={r.label}>
        {!r.choices.includes(value) && <option value={value}>{value || "not set"}</option>}
        {r.choices.map((x) => (
          <option key={x} value={x}>{x}</option>
        ))}
      </select>
    );
  else control = <input className="input" style={{ minWidth: 200 }} value={value} disabled={locked} placeholder={r.hint} onChange={(e) => onChange(e.target.value)} aria-label={r.label} />;
  return (
    <div id={"set-" + r.key} className={"srow" + (changed ? " changed" : "")} style={hi ? { background: "var(--mint-bg)" } : undefined}>
      <div className="sl">
        <div className="sname">{r.label || r.key}</div>
        <div className="mono skey">{r.key}</div>
        {r.desc && <div className="shelp">{r.desc}</div>}
      </div>
      <div className="sc">
        <div className="sccol">
          {control}
          {changed && <span className="was">was {r.value || "not set"}</span>}
          {r.editable && r.locked && <LockLine>{r.locked.charAt(0).toUpperCase() + r.locked.slice(1)}.</LockLine>}
          {!r.locked && r.hint && !r.choices?.length && <span className="faint" style={{ fontSize: 12 }}>{r.hint}</span>}
        </div>
      </div>
    </div>
  );
}

// ---- This machine: what afk local hw reads.

function gib(n?: number): string {
  if (n == null) return "unknown";
  const units: [number, string][] = [[2 ** 40, "TiB"], [2 ** 30, "GiB"], [2 ** 20, "MiB"], [2 ** 10, "KiB"]];
  for (const [u, name] of units) if (n >= u) return name === "MiB" || name === "KiB" ? `${Math.floor(n / u)} ${name}` : `${(n / u).toFixed(1)} ${name}`;
  return `${n} B`;
}

function gpuMemory(g: MachineGPU): string {
  if (g.unified) {
    const own = g.vram_known && g.vram_total ? `${gib(g.vram_total)} of its own · ` : "";
    if (g.shared_limit) return `${own}may take up to ${gib(g.shared_limit)} of the machine's memory${g.shared_used_known ? `, ${gib(g.shared_used ?? 0)} of it in use` : ""}`;
    return `${own}uses the machine's memory${g.vendor === "apple" ? ", up to a share macOS doesn't report" : ""}`;
  }
  if (g.vram_known && g.used_known) return `${gib(g.vram_total)} · ${gib(Math.max((g.vram_total ?? 0) - (g.vram_used ?? 0), 0))} free`;
  if (g.vram_known) return gib(g.vram_total);
  return "unknown";
}

// GPUUsers is what each GPU is doing now and whose programs hold it:
// AFK's servers, engines AFK didn't start, and other programs (afk local
// gpu).
function GPUUsers() {
  const r = useLoad<{ view: GPUNowView }>("/v1/afk/local/gpu");
  const v = r.data?.view;
  return (
    <section className="box" style={{ padding: "12px 16px" }}>
      <div style={{ display: "flex", alignItems: "baseline", gap: 8 }}>
        <b style={{ fontWeight: 600 }}>Using the GPUs now</b>
        <span className="faint" style={{ fontSize: 12.5 }}>· who holds each GPU, as afk local gpu reads it</span>
        <button className="btn sm" type="button" style={{ marginLeft: "auto" }} disabled={r.loading} onClick={() => r.reload()}>{r.loading ? "Reading…" : "Read again"}</button>
      </div>
      {r.error && <div className="err">{r.error}</div>}
      {!v && r.loading && <div className="faint" style={{ marginTop: 8 }}>Reading the GPUs…</div>}
      {v?.gpus.map((g, i) => <GPUUse key={g.pci || g.name + i} g={g} />)}
      {v?.notes?.map((n) => <div key={n} className="faint" style={{ fontSize: 12.5, marginTop: 6 }}>{n}</div>)}
    </section>
  );
}

function GPUUse({ g }: { g: GPUNow }) {
  const busy = g.util_reads === 0 ? "how busy: unknown" : g.util_reads === 1 ? `busy ${g.util_avg}%` : `busy ${g.util_avg}% on average, ${g.util_max}% at most over ${g.util_reads} reads`;
  const o = g.others;
  const others = o.programs === 0 ? (o.partial ? "none listed, but the list can't show every program" : "none") : [`${o.partial ? "at least " : ""}${o.programs} program${o.programs === 1 ? "" : "s"}`, o.util_known && `${o.util ?? 0}% of the cores`, o.mem_known && gib(o.mem ?? 0)].filter(Boolean).join(", ");
  return (
    <div style={{ marginTop: 12 }}>
      <div>
        <b style={{ fontWeight: 600 }}>{g.name}</b>
        <span className="muted"> · {busy}</span>
        {g.procs_known && <span className="muted"> · other programs: {others}</span>}
      </div>
      {!g.procs_known ? (
        <div className="faint" style={{ fontSize: 12.5 }}>{g.vendor === "apple" ? "macOS doesn't say which program uses the GPU." : "Which programs use it is unknown."}</div>
      ) : g.procs.length === 0 && !g.unlisted_known ? (
        <div className="faint" style={{ fontSize: 12.5 }}>No programs listed ({g.procs_source}).</div>
      ) : (
        <div style={{ overflowX: "auto" }}>
          <table className="tbl" style={{ marginTop: 6 }}>
            <thead><tr><th>PID</th><th>Program</th><th>Memory</th><th>Cores</th><th>Whose</th></tr></thead>
            <tbody>
              {g.procs.map((p, j) => (
                <tr key={`${p.pid}:${j}`}>
                  <td className="mono">{p.pid}</td>
                  <td className="mono wrap">{p.name}</td>
                  <td className="mono">{p.mem_known ? gib(p.mem ?? 0) : "?"}</td>
                  <td className="mono">{p.util_known ? `${p.util ?? 0}%` : "?"}</td>
                  <td className={g.owners[j]?.kind === "other" ? "wrap" : "muted wrap"}>{g.owners[j]?.label}</td>
                </tr>
              ))}
              {g.unlisted_known && (g.unlisted ?? 0) > 0 && (
                <tr>
                  <td></td>
                  <td className="faint">not listed</td>
                  <td className="mono">{gib(g.unlisted ?? 0)}</td>
                  <td></td>
                  <td className="faint wrap">the driver, the desktop, or programs {g.procs_source?.startsWith("nvidia-smi") ? "nvidia-smi" : "the kernel"} can't see</td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      )}
      {o.compute_only && <div className="faint" style={{ fontSize: 12.5 }}>nvidia-smi pmon didn't answer, so graphics programs (games, the desktop) aren't listed.</div>}
      {g.procs_partial && <div className="faint" style={{ fontSize: 12.5 }}>Only this user's programs are listed: the kernel shows others' to root.</div>}
    </div>
  );
}

function ThisMachine() {
  const m = useLoad<{ view: Machine }>("/v1/afk/machine");
  const v = m.data?.view;
  const counted = v ? v.gpus.filter((g) => g.counts) : [];
  const cpu = v?.cpu;
  const mem = v?.memory;
  const rows: [string, React.ReactNode, string][] = [];
  if (v && cpu && mem) {
    const cores = cpu.cores ? `${cpu.cores} cores, ${cpu.threads} threads` : `${cpu.threads} threads`;
    const off = cpu.present && cpu.online && cpu.present > cpu.online ? ` · ${cpu.online} of ${cpu.present} CPUs online` : "";
    const lim = cpu.limit ? ` · limited to ${cpu.limit.toFixed(1)} CPUs` : "";
    rows.push(["CPU", <>{cpu.model ? <b style={{ fontWeight: 600 }}>{cpu.model}</b> : null}{cpu.model ? " · " : ""}{cores}{off}{lim}{cpu.features?.length ? ` · ${cpu.features.join(", ")}` : ""}</>, cpu.source]);
    rows.push(["Memory", <>{mem.total ? gib(mem.total) : "unknown"}{mem.available_known ? ` · ${gib(mem.available ?? 0)} available` : ""}{mem.limit ? ` · limited to ${gib(mem.limit)}` : ""}</>, mem.source || "not read"]);
    v.disks.forEach((d, i) =>
      rows.push([i === 0 ? "Disk" : "", <>{gib(d.free)} free of {gib(d.total)}<div className="faint" style={{ fontSize: 12 }}>{d.paths.map((p, j) => <div key={p}><span className="mono">{p}</span> · {d.labels[j]}</div>)}</div></>, d.source]),
    );
    if (v.disks.length === 0) rows.push(["Disk", "unknown", ""]);
    const c = v.containers;
    const rt = [c.docker && "docker", c.podman && "podman"].filter(Boolean).join(", ");
    rows.push(["Containers", rt ? `${rt}${c.gpu ? ` · NVIDIA container support found: ${c.gpu}` : " · no way found to give containers an NVIDIA GPU"}` : "no docker or podman found", ""]);
  }
  return (
    <>
      <Bar right={<span style={{ marginLeft: "auto" }}><button className="btn sm" type="button" disabled={m.loading} onClick={() => m.reload()}>{m.loading ? "Reading…" : "Read again"}</button></span>}>
        <span style={{ fontWeight: 600, fontSize: 15 }}>Setup</span>
        <SetupTabs on="machine" />
      </Bar>
      <main className="main">
        <div>
          <h1 style={{ margin: 0, fontSize: 22, fontWeight: 600, letterSpacing: "-.015em" }}>
            {v ? (counted.length ? `${counted.length} GPU${counted.length === 1 ? "" : "s"} for local models.` : "No GPU for local models.") : "This machine"}
          </h1>
          <p className="muted" style={{ margin: "6px 0 0", maxWidth: 760 }}>
            The hardware AFK runs on, read from the machine just now. Each figure names where it came from; one nothing could read says unknown. Nothing here is estimated.
          </p>
        </div>
        {m.error && <div className="err">{m.error}</div>}
        {!v && m.loading && <div className="faint">Reading this machine…</div>}
        {v && (
          <section className="box" style={{ overflow: "hidden" }}>
            <div style={{ overflowX: "auto" }}>
              <table className="tbl">
                <thead>
                  <tr><th>GPU</th><th>Memory</th><th>Busy</th><th>For models</th><th>Details</th><th>Read from</th></tr>
                </thead>
                <tbody>
                  {v.gpus.length === 0 && <tr><td colSpan={6} className="faint">None found.</td></tr>}
                  {v.gpus.map((g, i) => (
                    <tr key={g.pci || g.name + i}>
                      <td><b style={{ fontWeight: 600 }}>{g.name}</b></td>
                      <td className="mono wrap" style={{ minWidth: 220 }}>{gpuMemory(g)}</td>
                      <td className="mono">{g.util_known ? `${g.util ?? 0}%` : <span className="faint">unknown</span>}</td>
                      <td className="wrap">{g.counts ? <span className="good">counts</span> : <span className="faint">not counted: {g.why}</span>}</td>
                      <td className="muted wrap" style={{ fontSize: 12.5 }}>{[g.driver && `driver ${g.driver}`, g.cuda && `CUDA ${g.cuda}`, g.compute && `compute ${g.compute}`].filter(Boolean).join(" · ") || "—"}</td>
                      <td className="faint mono" style={{ fontSize: 12 }}>{g.source}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        )}
        {v && v.gpus.length > 0 && <GPUUsers />}
        {v && (
          <section className="box" style={{ padding: "6px 16px" }}>
            <dl className="kv">
              {rows.map(([k, val, src], i) => (
                <div key={k + i} style={{ display: "contents" }}>
                  <dt>{k}</dt>
                  <dd>{val}{src ? <span className="faint mono" style={{ fontSize: 12 }}> ({src})</span> : null}</dd>
                </div>
              ))}
            </dl>
          </section>
        )}
        {v?.notes?.map((n) => <div key={n} className="faint" style={{ fontSize: 12.5 }}>Note: {n}</div>)}
      </main>
    </>
  );
}

// ---- Local models: the Local AI registry's recipes checked against this machine (afk local models).

const statusLabel: Record<ModelFit["status"], string> = { fits: "fits", busy: "GPU busy", setup: "needs setup", no: "doesn't fit" };
const statusClass: Record<ModelFit["status"], string> = { fits: "good", busy: "warn", setup: "warn", no: "bad" };
const checkClass: Record<string, string> = { ok: "good", warn: "faint", busy: "warn", setup: "warn", fail: "bad", unknown: "faint" };

function ctxLabel(n: number): string {
  if (n >= 1024 && n % 1024 === 0) return `${n / 1024}K`;
  return n >= 1024 ? `~${Math.round(n / 1024)}K` : String(n);
}

function whenText(t?: string): string {
  if (!t || t.startsWith("0001")) return "";
  return new Date(t).toLocaleString([], { dateStyle: "medium", timeStyle: "short" });
}

// SourcesCard lists where the model lists come from; each is switched on
// or off here (a setting under [local.sources]).
function SourcesCard({ sources, token, onChanged }: { sources: ModelSource[]; token?: string; onChanged: () => void }) {
  const { canManage, say } = useShared();
  const [busy, setBusy] = useState("");
  const set = async (s: ModelSource, on: boolean) => {
    setBusy(s.id);
    try {
      const res = await post<{ said: string }>(`/v1/afk/local/sources/${encodeURIComponent(s.id)}/${on ? "on" : "off"}`);
      say(res.said);
      onChanged();
    } catch (e) {
      say(String((e as Error).message ?? e), true);
    } finally {
      setBusy("");
    }
  };
  return (
    <section className="box" style={{ padding: "12px 16px" }}>
      <b style={{ fontWeight: 600 }}>Sources</b>
      <span className="faint" style={{ fontSize: 12.5 }}> · where these lists come from. AFK downloads nothing from one that is off.</span>
      <div style={{ display: "grid", gap: 10, marginTop: 10 }}>
        {sources.map((s) => (
          <div key={s.id} style={{ display: "flex", gap: 12, alignItems: "flex-start" }}>
            <span style={{ marginTop: 2 }}>
              <Toggle on={s.on} locked={!canManage || busy === s.id} onChange={(v) => set(s, v)} label={`${s.name} source`} />
            </span>
            <div style={{ minWidth: 0 }}>
              <b style={{ fontWeight: 600 }}>{s.name}</b>
              <span className="faint" style={{ fontSize: 12.5 }}>
                {s.builtin ? "" : " · your catalog"}
                {s.why ? ` · ${s.why}` : ""}
                {s.on && s.kind !== "installed" ? (whenText(s.fetched_at) ? ` · read ${whenText(s.fetched_at)}` : " · not read yet") : ""}
              </span>
              <div className="muted wrap" style={{ fontSize: 12.5 }}>{s.about || s.file || (s.urls ?? []).join(", ")}</div>
              {s.id === "huggingface" && s.on && token && <div className="faint wrap" style={{ fontSize: 12.5 }}>Token: {token}</div>}
            </div>
          </div>
        ))}
      </div>
      <div className="faint" style={{ fontSize: 12.5, marginTop: 10 }}>
        A catalog of your own in the registry's format: afk local sources add &lt;id&gt; &lt;https address or file&gt;. A Hugging Face token for gated repos: afk local sources token (kept in AFK's secret store).
      </div>
    </section>
  );
}

function CatalogSection({ c, open, setOpen }: { c: CatalogView; open: string; setOpen: (k: string) => void }) {
  const r = c.report;
  // A machine with no GPU that counts has no groups.
  const groups = r?.groups ?? [];
  return (
    <>
      <div style={{ marginTop: 6 }}>
        <b style={{ fontWeight: 600, fontSize: 15 }}>{c.name}</b>
        <span className="faint" style={{ fontSize: 12.5 }}>
          {" · recipes: a model, engine and settings run on one GPU card"}
          {r ? ` · downloaded ${whenText(r.catalog.fetched_at) || "at an unknown time"}${r.catalog.sha256 ? ` · sha256 ${r.catalog.sha256.slice(0, 12)}` : ""}` : ""}
        </span>
      </div>
      {c.error && <div className="err">{c.error}</div>}
      {c.not_downloaded && (
        <section className="box" style={{ padding: "12px 16px" }}>
          <span className="muted">Not downloaded yet. Read sources again fetches it, or in a terminal: afk local catalog update {c.source}.</span>
        </section>
      )}
      {groups.map((g, gi) => (
        <section key={c.source + g.gpu + (g.card ?? "") + gi} className="box" style={{ overflow: "hidden" }}>
          <div style={{ padding: "12px 16px 4px" }}>
            <b style={{ fontWeight: 600 }}>{g.count > 1 ? `${g.count} × ${g.gpu}` : g.gpu}</b>
            <span className="faint" style={{ fontSize: 12.5 }}>
              {g.card
                ? g.by_memory
                  ? ` · taken for the catalog's ${g.card_name} by its memory (the driver's name lists several cards)`
                  : ` · the catalog's ${g.card_name}`
                : g.near?.length
                  ? ` · not in the catalog: AFK's estimate from ${g.near.join(", ")}`
                  : g.ambiguous?.length
                    ? ` · could be any of ${g.ambiguous.join(", ")}`
                    : " · not in the catalog"}
            </span>
            {g.why && <div className="faint" style={{ fontSize: 12.5, marginTop: 4 }}>{g.why}</div>}
          </div>
          <div style={{ overflowX: "auto" }}>
            <table className="tbl">
              <thead>
                <tr><th>Model</th><th>Status</th><th>Engine</th><th>Context</th><th>Speed</th><th>Agents</th><th>Basis</th></tr>
              </thead>
              <tbody>
                {(g.fits ?? []).length === 0 && <tr><td colSpan={7} className="faint">No recipes.</td></tr>}
                {(g.fits ?? []).map((f) => {
                  const k = c.source + "|" + gi + "|" + f.key;
                  return <FitRow key={f.key} f={f} open={open === k} onToggle={() => setOpen(open === k ? "" : k)} />;
                })}
              </tbody>
            </table>
          </div>
        </section>
      ))}
      {r?.notes?.map((n) => <div key={n} className="faint" style={{ fontSize: 12.5 }}>Note: {n}</div>)}
      {r && groups.some((g) => (g.fits ?? []).length > 0) && (
        <div className="faint" style={{ fontSize: 12.5 }}>
          {groups.some((g) => (g.fits ?? []).some((f) => f.pick)) ? "★ the catalog's pick for the card · " : ""}"fits?" fits, with a check AFK couldn't make here · speed is from the run its basis names, or "(here)" when AFK measured it on this PC · agents: tool calls checked and {ctxLabel(r.target_ctx)} or more of context. Select a model to see every check.
        </div>
      )}
    </>
  );
}

function LocalModels() {
  const { theme, canManage, say } = useShared();
  const m = useLoad<{ view: LocalModelsView }>("/v1/afk/local/models");
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState<string>("");
  const [ask, setAsk] = useState({ q: "", n: 0 });
  const v = m.data?.view;
  const sv = v?.sources;
  const update = async () => {
    setBusy(true);
    try {
      const res = await post<{ said: string }>("/v1/afk/local/catalog/update");
      say(res.said);
      m.reload();
    } catch (e) {
      say(String((e as Error).message ?? e), true);
    } finally {
      setBusy(false);
    }
  };
  const on = (id: string) => !!sv?.sources.find((s) => s.id === id)?.on;
  const held = (sv?.installed?.engines ?? []).reduce((n, e) => n + (e.models ?? []).length, 0);
  const hf = sv?.huggingface;
  const lms = sv?.lmstudio;
  const cats = sv?.catalogs ?? [];
  const anyOn = !!sv?.sources.some((s) => s.on);
  const updateBtn = canManage && sv?.sources.some((s) => s.on && s.kind !== "installed") ? (
    <button className="btn sm" type="button" disabled={busy} onClick={update}>
      {busy ? "Reading…" : "Read sources again"}
    </button>
  ) : null;
  return (
    <>
      <Bar right={<span style={{ marginLeft: "auto", display: "flex", gap: 8 }}>{updateBtn}<button className="btn sm" type="button" disabled={m.loading} onClick={() => m.reload()}>{m.loading ? "Checking…" : "Check again"}</button></span>}>
        <span style={{ fontWeight: 600, fontSize: 15 }}>Setup</span>
        <SetupTabs on="models" />
      </Bar>
      <main className="main">
        <div>
          <h1 style={{ margin: 0, fontSize: 22, fontWeight: 600, letterSpacing: "-.015em" }}>
            {sv?.installed && held > 0 ? `${held} model${held === 1 ? "" : "s"} on this machine.` : "Local models"}
          </h1>
          <p className="muted" style={{ margin: "6px 0 0", maxWidth: 760 }}>
            Models you already have, models to get from Hugging Face or LM Studio's list, and recipes from any catalog you turn on. AFK checks each against this machine itself, from what it read here; nothing about the machine is sent anywhere.
          </p>
        </div>
        {m.error && <div className="err">{m.error}</div>}
        {!v && m.loading && <div className="faint">Checking…</div>}
        {v?.error && <div className="err">{v.error}</div>}
        {sv && <SourcesCard sources={sv.sources} token={v?.huggingface_token} onChanged={() => m.reload()} />}
        {sv && !anyOn && (
          <section className="box" style={{ padding: "14px 16px" }}>
            <b style={{ fontWeight: 600 }}>Every source is off.</b>
            <div className="muted" style={{ marginTop: 6 }}>Turn one on above to list models here.</div>
          </section>
        )}
        {sv?.installed && (
          <section className="box" style={{ overflow: "hidden" }}>
            <div style={{ padding: "12px 16px 4px" }}><b style={{ fontWeight: 600 }}>On this machine</b></div>
            {(sv.installed.engines ?? []).length === 0 && <div className="muted" style={{ padding: "4px 16px 12px" }}>No engine is installed. Setup › Engines lists the ones AFK can install.</div>}
            {(sv.installed.engines ?? []).length > 0 && (
              <div style={{ overflowX: "auto" }}>
                <table className="tbl">
                  <thead><tr><th>Model</th><th>Engine</th><th>Status</th><th>AFK's check</th><th>Speed (here)</th></tr></thead>
                  <tbody>
                    {(sv.installed.engines ?? []).map((e) =>
                      (e.models ?? []).length === 0 ? (
                        <tr key={e.name}>
                          <td className="faint">{e.note || "no models"}</td>
                          <td><span className="clin"><Logo h={e.name.replace(/\./g, "")} theme={theme} size="sm" />{e.display}</span></td>
                          <td className="faint">{e.running ? "running" : "not running"}</td><td /><td />
                        </tr>
                      ) : (
                        e.models.map((x) => (
                          <tr key={e.name + "|" + x.name}>
                            <td className="mono wrap">{x.name}</td>
                            <td><span className="clin"><Logo h={e.name.replace(/\./g, "")} theme={theme} size="sm" />{e.display}</span></td>
                            <td>{x.status || <span className="faint">—</span>}</td>
                            <td className="wrap" style={{ fontSize: 12.5 }}>{x.check || <span className="faint">not checked</span>}{x.check && whenText(x.checked_at) ? <span className="faint"> · {whenText(x.checked_at)}</span> : null}{x.load_time ? <div className="faint">loads in {x.load_time}</div> : null}</td>
                            <td className="mono wrap" style={{ fontSize: 12.5 }}>{x.speed || <span className="faint">not measured</span>}</td>
                          </tr>
                        ))
                      ),
                    )}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        )}
        {on("huggingface") && <ModelSearch ask={ask} />}
        {hf && (
          <section className="box" style={{ overflow: "hidden" }}>
            <div style={{ padding: "12px 16px 4px" }}>
              <b style={{ fontWeight: 600 }}>Hugging Face</b>
              <span className="faint" style={{ fontSize: 12.5 }}>
                {hf.sort === "trending" ? " · GGUF repos trending now" : hf.sort ? " · most downloaded GGUF repos" : ""}
                {whenText(hf.fetched_at) ? ` · read ${whenText(hf.fetched_at)}${hf.stale ? " (over a day old)" : ""}` : ""}
              </span>
            </div>
            {hf.error && <div className="err" style={{ margin: "4px 16px 10px" }}>{hf.error}</div>}
            {hf.not_read && !hf.error && <div className="muted" style={{ padding: "4px 16px 12px" }}>Not read yet. {canManage ? "Read sources again fetches the list." : "Run afk local models on this machine to read it."}</div>}
            {(hf.repos ?? []).length > 0 && (
              <div style={{ overflowX: "auto" }}>
                <table className="tbl">
                  <thead><tr><th>Repo</th><th>Downloads</th><th>Likes</th><th>Updated</th><th></th></tr></thead>
                  <tbody>
                    {(hf.repos ?? []).map((x) => (
                      <tr key={x.id}>
                        <td className="mono wrap">{x.id}{x.gated ? <span className="warn"> · gated</span> : null}</td>
                        <td className="mono">{countText(x.downloads)}</td>
                        <td className="mono">{x.likes}</td>
                        <td className="mono">{x.updated ? x.updated.slice(0, 10) : "—"}</td>
                        <td>{canManage ? <button className="btn sm" type="button" onClick={() => { setAsk({ q: x.id, n: ask.n + 1 }); window.scrollTo({ top: 0, behavior: "smooth" }); }}>Check fit</button> : null}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        )}
        {lms && (
          <section className="box" style={{ overflow: "hidden" }}>
            <div style={{ padding: "12px 16px 4px" }}>
              <b style={{ fontWeight: 600 }}>LM Studio's picks</b>
              <span className="faint" style={{ fontSize: 12.5 }}>
                {" · its own figures"}
                {whenText(lms.fetched_at) ? ` · read ${whenText(lms.fetched_at)}${lms.stale ? " (over a day old)" : ""}` : ""}
              </span>
            </div>
            {lms.error && <div className="err" style={{ margin: "4px 16px 10px" }}>{lms.error}</div>}
            {lms.not_read && !lms.error && <div className="muted" style={{ padding: "4px 16px 12px" }}>Not read yet. {canManage ? "Read sources again fetches the list." : "Run afk local models on this machine to read it."}</div>}
            {(lms.models ?? []).length > 0 && (
              <>
                <div style={{ overflowX: "auto" }}>
                  <table className="tbl">
                    <thead><tr><th>Model</th><th>Sizes</th><th>Needs at least</th><th>LM Studio says</th><th>Downloads</th></tr></thead>
                    <tbody>
                      {(lms.models ?? []).map((x) => {
                        const big = !!lms.memory_bytes && !!x.min_memory_bytes && x.min_memory_bytes > lms.memory_bytes;
                        const says = [x.tool_use ? "tools" : "", x.vision === "yes" ? "vision" : x.vision === "some" ? "vision in some sizes" : "", x.reasoning ? "reasoning" : "", (x.formats ?? []).join(" and ")].filter(Boolean).join(" · ");
                        return (
                          <tr key={x.key}>
                            <td className="wrap" style={{ minWidth: 220 }}>
                              <span className="mono">{x.key}</span>
                              {x.description ? <div className="faint" style={{ fontSize: 12.5, maxWidth: 520 }}>{x.description}</div> : null}
                            </td>
                            <td className="mono">{(x.params ?? []).join(" ") || "—"}</td>
                            <td className="mono" style={{ whiteSpace: "nowrap" }}>
                              {x.min_memory_bytes ? bytesText(x.min_memory_bytes) : "—"}
                              {big ? <div className="warn" style={{ fontSize: 12.5, whiteSpace: "normal" }}>more than this machine has</div> : null}
                            </td>
                            <td className="wrap" style={{ fontSize: 12.5 }}>{says || <span className="faint">—</span>}</td>
                            <td className="mono">{x.downloads ? countText(x.downloads) : "—"}</td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
                <div className="faint" style={{ padding: "8px 16px 12px", fontSize: 12.5 }}>
                  "Needs at least" is what LM Studio says a model's smallest download takes; AFK measured none of it.{" "}
                  {lms.installed
                    ? <>Download one with <span className="mono">afk local pull lmstudio:MODEL</span>; LM Studio picks the size for this machine.</>
                    : <>LM Studio isn't installed here. Setup › Engines installs it, and <span className="mono">afk local pull lmstudio:MODEL</span> then downloads one.</>}
                </div>
              </>
            )}
          </section>
        )}
        {cats.map((c) => <CatalogSection key={c.source} c={c} open={open} setOpen={setOpen} />)}
      </main>
    </>
  );
}

const levelLabel: Record<GGUFFit["level"], string> = { gpu: "fits on GPU", experts: "experts on CPU", cpu: "CPU offload", busy: "memory in use", "too-big": "too big", unknown: "unknown" };
const levelClass: Record<GGUFFit["level"], string> = { gpu: "good", experts: "warn", cpu: "warn", busy: "warn", "too-big": "bad", unknown: "faint" };

function bytesText(n: number): string {
  const gib = n / 2 ** 30;
  if (gib >= 1) return `${gib.toFixed(1)} GiB`;
  return `${Math.round(n / 2 ** 20)} MiB`;
}

function countText(n: number): string {
  if (n >= 1e6) return `${(n / 1e6).toFixed(1)}M`;
  if (n >= 1e4) return `${Math.floor(n / 1e3)}K`;
  return String(n);
}

// ModelSearch searches Hugging Face for GGUF models, and shows how each
// quantization of a repo fits here (afk local search).
function ModelSearch({ ask }: { ask: { q: string; n: number } }) {
  const { canManage } = useShared();
  const [text, setText] = useState("");
  const [q, setQ] = useState("");
  const [from, setFrom] = useState("");
  const s = useLoad<{ view: SearchReport }>(q ? `/v1/afk/local/search?q=${encodeURIComponent(q)}` : null);
  // A repo picked from the Hugging Face list below is asked about here.
  useEffect(() => {
    if (!ask.q) return;
    setText(ask.q);
    setFrom("");
    // The same repo again (after an error, say) asks again.
    if (ask.q === q) s.reload();
    else setQ(ask.q);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ask]);
  const r = q ? s.data?.view : undefined;
  const run = (x: string, back = "") => {
    setFrom(back);
    // The same words again (after an error, say) ask again.
    if (x.trim() === q) s.reload();
    else setQ(x.trim());
  };
  if (!canManage) {
    return (
      <section className="box" style={{ padding: "12px 16px" }}>
        <b style={{ fontWeight: 600 }}>Search Hugging Face</b>
        <div className="faint" style={{ fontSize: 12.5, marginTop: 6 }}>Searching downloads from Hugging Face with this machine's token, so it needs web.control set to manage. In a terminal: afk local search &lt;words or owner/repo&gt;.</div>
      </section>
    );
  }
  return (
    <section className="box" style={{ padding: "12px 16px" }}>
      <form
        style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center" }}
        onSubmit={(e) => {
          e.preventDefault();
          if (text.trim()) run(text);
        }}
      >
        <b style={{ fontWeight: 600 }}>Search Hugging Face</b>
        <input className="input" style={{ flex: "1 1 260px" }} value={text} onChange={(e) => setText(e.target.value)} placeholder="words, or a repo like Qwen/Qwen3-8B-GGUF" aria-label="Search Hugging Face for GGUF models" />
        <button className="btn sm" type="submit" disabled={s.loading || !text.trim()}>{s.loading ? "Searching…" : "Search"}</button>
        {q && <button className="btn sm" type="button" onClick={() => (from ? run(from) : setQ(""))}>{from ? "Back" : "Clear"}</button>}
      </form>
      {!q && <div className="faint" style={{ fontSize: 12.5, marginTop: 6 }}>GGUF models for llama.cpp. For a repo, AFK reads its file list and one model's header (never the weights) and estimates how each quantization fits this machine.</div>}
      {q && s.error && <div className="err" style={{ marginTop: 8 }}>{s.error}</div>}
      {r && !r.repo && (
        <div style={{ overflowX: "auto", marginTop: 8 }}>
          <table className="tbl">
            <thead><tr><th>Repo</th><th>Downloads</th><th>Likes</th><th>Updated</th><th></th></tr></thead>
            <tbody>
              {(r.repos ?? []).length === 0 && <tr><td colSpan={5} className="faint">Nothing found.</td></tr>}
              {(r.repos ?? []).map((x) => (
                <tr key={x.id}>
                  <td className="mono wrap">{x.id}{x.gated ? <span className="warn"> · gated</span> : null}</td>
                  <td className="mono">{countText(x.downloads)}</td>
                  <td className="mono">{x.likes}</td>
                  <td className="mono">{x.updated ? x.updated.slice(0, 10) : "—"}</td>
                  <td><button className="btn sm" type="button" onClick={() => run(x.id, q)}>Check fit</button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {r?.repo && (
        <div style={{ marginTop: 10 }}>
          <b style={{ fontWeight: 600 }}>{r.repo.shape.name ? `${r.repo.shape.name} · ` : ""}{r.repo.id}</b>
          <div className="faint" style={{ fontSize: 12.5, marginTop: 2 }}>
            {[r.repo.shape.arch,
              r.repo.shape.experts ? `${r.repo.shape.experts} experts${r.repo.shape.experts_used ? `, ${r.repo.shape.experts_used} per token` : ""}` : "",
              r.repo.shape.layers ? `${r.repo.shape.layers} layers` : "",
              r.repo.shape.train_ctx ? `trained for ${ctxLabel(r.repo.shape.train_ctx)}` : "",
              r.repo.shape.kv_known ? `${bytesText(r.repo.shape.kv_per_token * 1024)} KV per 1K tokens` : "",
              r.repo.shape.tools ? "chat template handles tools" : r.repo.shape.has_template ? "chat template doesn't handle tools" : "no chat template"]
              .filter(Boolean).join(" · ")}
          </div>
          <div style={{ overflowX: "auto", marginTop: 8 }}>
            <table className="tbl">
              <thead><tr><th>Quant</th><th>Size</th><th>Needs</th><th>Fit at {ctxLabel(r.repo.check_ctx || r.repo.target_ctx)}</th><th>Agents</th><th>Pull</th></tr></thead>
              <tbody>
                {r.repo.quants.map((x) => (
                  <tr key={x.files[0]}>
                    <td className="mono">{x.quant}</td>
                    <td className="mono">{bytesText(x.bytes)}</td>
                    <td className="mono">{x.fit.need ? bytesText(x.fit.need) : "—"}</td>
                    <td className="wrap" style={{ fontSize: 12.5 }}><span className={levelClass[x.fit.level]}>{levelLabel[x.fit.level]}</span> · {x.fit.text}</td>
                    <td>{x.fit.agent ? "yes" : <span className="faint">no</span>}</td>
                    <td className="mono wrap" style={{ fontSize: 12.5 }}>{x.pull ? `afk local pull ${x.pull}` : "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="faint" style={{ fontSize: 12.5, marginTop: 6 }}>
            AFK's estimate from {r.repo.header_from}'s header: weights, KV cache at the context and about 600 MB for llama.cpp, against {r.repo.quants[0]?.fit.unified ? `the memory the GPU shares with the machine: ${r.repo.quants[0].fit.free_unread ? "an unread amount" : bytesText(r.repo.quants[0].fit.gpu_free)} free now after a ${bytesText(r.repo.quants[0].fit.reserve ?? 0)} reserve${r.repo.quants[0].fit.ram_free > 0 ? `, and ${bytesText(r.repo.quants[0].fit.ram_free)} past the GPU's limit for the CPU` : ""}` : "the GPUs' free memory less 512 MiB each"}. Pulling one in a terminal loads it once and measures the real figure.
          </div>
          {[...(r.repo.quants[0]?.fit.notes ?? []), ...(r.repo.notes ?? [])].map((n) => <div key={n} className="faint" style={{ fontSize: 12.5 }}>Note: {n}</div>)}
        </div>
      )}
    </section>
  );
}

function FitRow({ f, open, onToggle }: { f: ModelFit; open: boolean; onToggle: () => void }) {
  const fam = familyLogo(f.model_name);
  return (
    <>
      <tr className="click" onClick={onToggle} aria-expanded={open}>
        <td>
          {fam
            ? <span className="lg sm" title={fam.name} style={{ marginRight: 8, verticalAlign: "middle" }}><img src={fam.file} alt={fam.name} /></span>
            : <span aria-hidden="true" style={{ display: "inline-block", width: 28 }} />}
          <button type="button" className="linkish" onClick={(e) => { e.stopPropagation(); onToggle(); }} aria-expanded={open}>
            <b style={{ fontWeight: 600 }}>{f.model_name}</b>
          </button>
          {f.pick ? " ★" : ""}
          {f.cards > 1 ? <span className="faint"> ×{f.cards}</span> : null}
        </td>
        <td><span className={statusClass[f.status]}>{statusLabel[f.status]}{f.status === "fits" && f.unchecked?.length ? "?" : ""}</span></td>
        <td className="mono">{f.engine}</td>
        <td className="mono">{ctxLabel(f.ctx)}</td>
        <td className="mono">{f.tps ? `${Math.round(f.tps)} tok/s${f.measured ? " (here)" : ""}` : "—"}</td>
        <td>{f.agent ? "yes" : <span className="faint">no</span>}</td>
        <td className="muted wrap" style={{ fontSize: 12.5 }}>{f.basis_text}</td>
      </tr>
      {open && (
        <tr>
          <td colSpan={7} style={{ background: "var(--bg2)" }}>
            <dl className="kv" style={{ margin: "4px 0" }}>
              {f.good_for && (<><dt>Good for</dt><dd>{f.good_for}</dd></>)}
              <dt>Runs</dt>
              <dd>{f.engine}, {f.runs === "host" ? "as a program on this machine" : "in a container"} · {ctxLabel(f.ctx)} context, {Math.max(f.seqs, 1)} at once</dd>
              {f.tps ? (<><dt>Speed</dt><dd>{Math.round(f.tps)} tok/s decode{f.prompt_tps ? `, ${Math.round(f.prompt_tps)} tok/s prompt` : ""}{f.speed_from ? `, ${f.speed_from}` : ""}</dd></>) : null}
              <dt>Weights</dt>
              <dd className="wrap"><span className="mono">{f.weights}</span>{f.format ? ` · ${f.format}` : ""}{f.size_gb ? ` · ${f.size_gb.toFixed(1)} GB` : ""}</dd>
              <dt>Recipe</dt>
              <dd className="mono faint">{f.key}</dd>
              <dt>Checks</dt>
              <dd>
                {f.checks.map((c) => (
                  <div key={c.name + c.text}>
                    <span className={checkClass[c.state] ?? "faint"}>{c.state === "warn" ? "note" : c.state === "unknown" ? "not checked" : c.state}</span> · <b style={{ fontWeight: 600 }}>{c.name}</b>: {c.text}
                  </div>
                ))}
              </dd>
            </dl>
          </td>
        </tr>
      )}
    </>
  );
}

// ---- Engines: Ollama, llama.cpp and LM Studio on this machine (afk local engines).

function LocalEngines() {
  const { canManage, canStart: canRun, say } = useShared();
  const m = useLoad<{ view: { engines: LocalEngine[]; runs?: LocalRun[]; run_speeds?: Record<string, string>; urls?: string[] } }>("/v1/afk/local/engines");
  const [busy, setBusy] = useState("");
  const engines = m.data?.view.engines ?? [];
  const runs = m.data?.view.runs ?? [];
  const speeds = m.data?.view.run_speeds ?? {};
  const stopRun = async (r: LocalRun) => {
    setBusy(r.name);
    try {
      const res = await post<{ said: string }>(`/v1/afk/local/runs/${encodeURIComponent(r.name)}/stop`);
      say(res.said);
    } catch (err) {
      say(String((err as Error).message ?? err), true);
    } finally {
      setBusy("");
      m.reload();
    }
  };
  const running = engines.filter((e) => e.running).length;
  const act = async (e: LocalEngine, verb: "start" | "stop") => {
    setBusy(e.name);
    try {
      const res = await post<{ said: string }>(`/v1/afk/local/engines/${encodeURIComponent(e.name)}/${verb}`);
      say(res.said);
    } catch (err) {
      say(String((err as Error).message ?? err), true);
    } finally {
      setBusy("");
      m.reload();
    }
  };
  return (
    <>
      <Bar right={<button className="btn sm" type="button" style={{ marginLeft: "auto" }} disabled={m.loading} onClick={() => m.reload()}>{m.loading ? "Checking…" : "Check again"}</button>}>
        <span style={{ fontWeight: 600, fontSize: 15 }}>Setup</span>
        <SetupTabs on="engines" />
      </Bar>
      <main className="main">
        <div>
          <h1 style={{ margin: 0, fontSize: 22, fontWeight: 600, letterSpacing: "-.015em" }}>
            {m.data ? `${running} of ${engines.length} engines running.` : "Engines"}
          </h1>
          <p className="muted" style={{ margin: "6px 0 0", maxWidth: 760 }}>
            The inference engines local models run on. Installing, updating or removing one can need root or a vendor's script read first, so it runs in a terminal: the command for each is below. Starting a server AFK runs on 127.0.0.1 can be done here when web.control lets the web UI start runs, and stopping one at the manage level; a system service stays the system's.
          </p>
        </div>
        {m.error && <div className="err">{m.error}</div>}
        {!m.data && m.loading && <div className="faint">Checking…</div>}
        {engines.map((e) => {
          const cmds: [string, string][] = [];
          if (!e.installed) {
            if (e.add === "installs") cmds.push(["Install", `afk local engine add ${e.name}`]);
            if (e.add === "shows") cmds.push(["Install steps", `afk local engine add ${e.name}`]);
          } else {
            if (!e.update_hint) cmds.push(["Update", `afk local engine update ${e.name}`]);
            if (!e.remove_hint) cmds.push(["Remove", `afk local engine remove ${e.name}`]);
          }
          if (e.running && ["ollama", "llama.cpp", "lmstudio"].includes(e.name)) {
            cmds.push(["Pull a model", `afk local pull <model> --engine ${e.name}`]);
            if (e.name !== "lmstudio") cmds.push(["Check one fits", `afk local load <model> --engine ${e.name}`]);
            cmds.push(["Time one", `afk local bench <model> --engine ${e.name}`]);
          }
          if (e.user_service && (e.installed || e.user_service_on)) cmds.push(["User service", `afk local engine service ${e.name} ${e.user_service_on ? "off" : "on"}`]);
          const canStart = canRun && e.installed && !e.running && !e.system_service && !e.start_hint;
          const canStop = canManage && e.running && e.can_stop;
          return (
            <section key={e.name} className="box" style={{ padding: "12px 16px" }}>
              <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
                <Logo h={e.name.replace(/\./g, "")} size="sm" />
                <b style={{ fontWeight: 600 }}>{e.display}</b>
                <span className={e.running ? "good" : e.installed ? "warn" : "faint"}>{e.running ? "running" : e.installed ? "stopped" : "not installed"}</span>
                <span style={{ marginLeft: "auto", display: "flex", gap: 8 }}>
                  {canStart && <button className="btn sm" type="button" disabled={busy !== ""} onClick={() => act(e, "start")}>{busy === e.name ? "Starting…" : "Start"}</button>}
                  {canStop && <button className="btn sm" type="button" disabled={busy !== ""} onClick={() => act(e, "stop")}>{busy === e.name ? "Stopping…" : "Stop"}</button>}
                </span>
              </div>
              <dl className="kv" style={{ margin: "8px 0 0" }}>
                <dt>Installed</dt><dd className="wrap">{e.installed_text}</dd>
                {e.program && (<><dt>Program</dt><dd className="mono wrap">{e.program}</dd></>)}
                {e.build && (<><dt>Build</dt><dd className="wrap">{e.build}</dd></>)}
                {e.service && (<><dt>Service</dt><dd className="wrap">{e.service}</dd></>)}
                <dt>Server</dt><dd className="wrap">{e.server}</dd>
                {e.api && (<><dt>API</dt><dd>{e.api}</dd></>)}
                {e.models && (<><dt>Models</dt><dd className="wrap">{e.models}</dd></>)}
                {e.embedding && (<><dt>Embedding</dt><dd className="wrap">{e.embedding}</dd></>)}
                {e.store && (<><dt>Models in</dt><dd className="mono wrap">{e.store}</dd></>)}
                {(e.checks ?? []).map((c) => (<Fragment key={"k" + c}><dt>Checked</dt><dd className="wrap">{c}</dd></Fragment>))}
                {(e.speeds ?? []).map((c) => (<Fragment key={"s" + c}><dt>Speed</dt><dd className="wrap">{c}</dd></Fragment>))}
                {(e.notes ?? []).map((n) => (<Fragment key={"n" + n}><dt>Note</dt><dd className="wrap">{n}</dd></Fragment>))}
                {e.next && e.system_service && !e.running && (<><dt>Start</dt><dd className="mono wrap">{e.next.replace(/^start it with: /, "")}</dd></>)}
                {e.start_hint && (<><dt>Start</dt><dd className="wrap"><span className="mono">{e.start_hint}</span><div className="faint" style={{ fontSize: 12.5 }}>Its start asks which model to run, so AFK leaves it to you and finds the server once it is up.</div></dd></>)}
                {!e.installed && !e.add && e.next && (<><dt>Install</dt><dd className="wrap">{e.next}</dd></>)}
                {e.update_hint && (<><dt>Update</dt><dd className="wrap">{e.update_hint}</dd></>)}
                {e.remove_hint && (<><dt>Remove</dt><dd className="wrap">{e.remove_hint}</dd></>)}
                {cmds.map(([label, c]) => (<Fragment key={"c" + label}><dt>{label}</dt><dd className="mono wrap">{c}</dd></Fragment>))}
              </dl>
            </section>
          );
        })}
        {m.data && (
          <section className="box" style={{ padding: "12px 16px" }}>
            <b style={{ fontWeight: 600 }}>Engines of your own</b>
            <p className="muted" style={{ margin: "6px 0 0" }}>
              A server on this machine that AFK doesn't know by name. AFK looks at these addresses beside the usual ports, and Usage › Gateways & local models shows what answers. Add one with <span className="mono">afk local engine url add http://127.0.0.1:PORT</span>, or <span className="mono">a</span> in the Local tab's Engines view.
            </p>
            {(m.data.view.urls ?? []).length === 0 && <div className="faint" style={{ marginTop: 8 }}>None.</div>}
            {(m.data.view.urls ?? []).map((u) => (<div key={u} className="mono wrap" style={{ marginTop: 6 }}>{u}</div>))}
          </section>
        )}
        {m.data && (
          <section className="box" style={{ padding: "12px 16px" }}>
            <b style={{ fontWeight: 600 }}>Recipes AFK started</b>
            <p className="muted" style={{ margin: "6px 0 0" }}>
              A catalog recipe run in docker or podman (its image pinned by digest, the weights AFK pulled mounted read-only) or natively with the vLLM release its image carries, its server on 127.0.0.1 only either way. Starting one pulls an image or installs vLLM, so it runs in a terminal: <span className="mono">afk local run &lt;recipe&gt; [--native]</span>.
            </p>
            {runs.length === 0 && <div className="faint" style={{ marginTop: 8 }}>None.</div>}
            {runs.map((r) => (
              <div key={r.name} style={{ marginTop: 10 }}>
                <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
                  <span className="mono wrap">{r.recipe}</span>
                  <span className={r.status === "running" ? "good" : "warn"}>{r.status ?? "unknown"}</span>
                  {canManage && (
                    <button className="btn sm" type="button" style={{ marginLeft: "auto" }} disabled={busy !== ""} onClick={() => stopRun(r)}>
                      {busy === r.name ? "Stopping…" : "Stop"}
                    </button>
                  )}
                </div>
                <dl className="kv" style={{ margin: "6px 0 0" }}>
                  <dt>Server</dt><dd className="mono wrap">http://127.0.0.1:{r.port}</dd>
                  {r.served && (<><dt>Model</dt><dd className="mono wrap">{r.served}</dd></>)}
                  <dt>{r.runtime.name === "native" ? "vLLM of" : "Image"}</dt><dd className="mono wrap">{r.image}</dd>
                  {r.runtime.name === "native" ? (
                    <><dt>Runs</dt><dd className="mono wrap">natively, {r.runtime.path}</dd></>
                  ) : (
                    <><dt>Container</dt><dd className="mono wrap">{r.name} ({r.runtime.name})</dd></>
                  )}
                  <dt>Stop</dt><dd className="mono wrap">afk local stop {r.recipe}</dd>
                  {speeds[r.recipe] && (<><dt>Speed</dt><dd className="wrap">{speeds[r.recipe]}</dd></>)}
                  <dt>Bench</dt><dd className="mono wrap">afk local bench {r.recipe}</dd>
                </dl>
              </div>
            ))}
          </section>
        )}
      </main>
    </>
  );
}
