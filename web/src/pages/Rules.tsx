import { useEffect, useRef, useState } from "react";
import { call, post } from "../api";
import type { Route, Rule, RuleInfo } from "../api";
import { Bar, useLoad, useShared } from "../App";
import { Logo, routeText } from "../ui";
import { PlansTabs } from "./Plans";

interface RulesResp {
  rules: Rule[];
  tasks: string[];
  classes: string[];
}

interface TestResp {
  task: string;
  task_guessed: boolean;
  rules: RuleInfo[] | null;
  choice: Route;
  by_harness: (Route & { reason?: string })[] | null;
  mcp_note?: string;
}

const list = (s: string) =>
  s
    .split(",")
    .map((x) => x.trim())
    .filter(Boolean);

const cfgPath = (name: string, field: string) => `/v1/afk/config/${["route", "rule", name, field].map(encodeURIComponent).join(".")}`;

// RouteRules lists your rules (editable), the project's and the packs'
// (read only), and tests a task against them without running it.
export function RouteRules() {
  const { theme, tick, canManage, say } = useShared();
  const r = useLoad<RulesResp>("/v1/afk/rules", [tick.config]);
  const [open, setOpen] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const rules = r.data?.rules ?? [];
  const mine = rules.filter((x) => !x.project && !x.pack);
  const others = rules.filter((x) => x.project || x.pack);

  const remove = async (name: string) => {
    try {
      await call("DELETE", `/v1/afk/rules/${encodeURIComponent(name)}`);
      say(`Removed the rule "${name}".`);
      r.reload();
    } catch (e) {
      say(String((e as Error).message ?? e), true);
    }
  };

  return (
    <>
      <Bar
        right={
          <span style={{ marginLeft: "auto", display: "flex", alignItems: "center", gap: 12 }}>
            <span className="faint hide-phone" style={{ fontSize: 12.5 }}>Rules only narrow where work may go.</span>
            {canManage && (
              <button className="btn sm" type="button" onClick={() => { setAdding(true); setOpen(null); }}>
                + Add a rule
              </button>
            )}
          </span>
        }
      >
        <span style={{ fontWeight: 600, fontSize: 15 }}>Plans</span>
        <PlansTabs on="rules" />
      </Bar>
      <div className="rbody main" style={{ flexDirection: "row" }}>
        <section className="rlist">
          {r.error && <div className="err">{r.error}</div>}
          <div className="sec" style={{ padding: "0 2px" }}>Your rules · {mine.length}</div>
          {adding && r.data && <RuleCard rule={{ name: "" }} tasks={r.data.tasks} classes={r.data.classes} theme={theme} editing onDone={() => { setAdding(false); r.reload(); }} />}
          {mine.length === 0 && !adding && (
            <div className="empty" style={{ textAlign: "left", padding: "4px 2px" }}>
              No rules yet. A rule keeps a kind of task, or the work in some repos, on the routes you name. {canManage ? "Add a rule, at the top right, starts one." : ""}
            </div>
          )}
          {r.data &&
            mine.map((x) => (
              <RuleCard
                key={x.name}
                rule={x}
                tasks={r.data!.tasks}
                classes={r.data!.classes}
                theme={theme}
                editing={open === x.name}
                onEdit={canManage ? () => { setOpen(x.name); setAdding(false); } : undefined}
                onRemove={canManage ? () => remove(x.name) : undefined}
                onDone={() => { setOpen((o) => (o === x.name ? null : o)); r.reload(); }}
              />
            ))}
          {others.length > 0 && <div className="sec" style={{ padding: "10px 2px 0" }}>From the project and packs · {others.length}</div>}
          {r.data && others.map((x) => <RuleCard key={(x.pack ?? "project") + x.name} rule={x} tasks={r.data!.tasks} classes={r.data!.classes} theme={theme} />)}
        </section>
        <aside className="rtest">
          <TestTask tasks={r.data?.tasks ?? []} theme={theme} />
        </aside>
      </div>
    </>
  );
}

function Pill({ children }: { children: React.ReactNode }) {
  return <span className="pill">{children}</span>;
}

function RuleCard({
  rule,
  tasks,
  classes,
  theme,
  editing,
  onEdit,
  onRemove,
  onDone,
}: {
  rule: Rule;
  tasks: string[];
  classes: string[];
  theme: "dark" | "light";
  editing?: boolean;
  onEdit?: () => void;
  onRemove?: () => void;
  onDone?: () => void;
}) {
  const { say } = useShared();
  const fresh = rule.name === "";
  const [name, setName] = useState(rule.name);
  const [task, setTask] = useState<string[]>(rule.task ?? []);
  const [repo, setRepo] = useState(rule.repo ?? "");
  const [use, setUse] = useState((rule.use ?? []).join(", "));
  const [never, setNever] = useState((rule.never ?? []).join(", "));
  const [busy, setBusy] = useState(false);
  // created is the new rule's name once it exists: a retry after a
  // field failed to save goes on from there instead of adding it again.
  const created = useRef("");
  const readOnly = rule.project || rule.pack;
  // The form starts from the rule as it is when editing starts: the list
  // may have reloaded since this card first drew it.
  useEffect(() => {
    if (!editing || fresh) return;
    setName(rule.name);
    setTask(rule.task ?? []);
    setRepo(rule.repo ?? "");
    setUse((rule.use ?? []).join(", "));
    setNever((rule.never ?? []).join(", "));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editing]);

  const save = async () => {
    const n = name.trim();
    if (!n) {
      say("The rule needs a name.", true);
      return;
    }
    setBusy(true);
    try {
      let at = rule.name;
      if (fresh) {
        if (!created.current) {
          await post("/v1/afk/rules", { name: n });
          created.current = n;
        }
        at = created.current;
      }
      const set = (field: string, value: string, was: string) => (fresh || value !== was ? post(cfgPath(at, field), { value }) : Promise.resolve());
      await set("task", task.join(", "), (rule.task ?? []).join(", "));
      await set("repo", repo.trim(), rule.repo ?? "");
      await set("use", list(use).join(", "), (rule.use ?? []).join(", "));
      await set("never", list(never).join(", "), (rule.never ?? []).join(", "));
      if (n !== at) await post(cfgPath(at, "name"), { value: n });
      created.current = "";
      say(fresh ? `Added the rule "${n}".` : `Saved the rule "${n}".`);
      onDone?.();
    } catch (e) {
      say(String((e as Error).message ?? e), true);
    } finally {
      setBusy(false);
    }
  };

  const who = (xs: string[] | undefined) =>
    (xs ?? []).map((x) => (
      <Pill key={x}>
        {!classes.includes(x) && <Logo h={x.split("-")[0]} theme={theme} size="sm" />}
        {x}
      </Pill>
    ));

  return (
    <article className={"rule" + (editing ? " open" : "") + (readOnly ? " pack" : "")}>
      {!fresh && (
        <>
          <div className="rh">
            <b>{rule.name}</b>
            {rule.pack && <span className="chip plain" style={{ height: 22 }}>from pack <span className="mono">{rule.pack}</span></span>}
            {rule.project && <span className="chip plain" style={{ height: 22 }}>this project's</span>}
            {readOnly ? (
              <span className="faint" style={{ fontSize: 12, marginLeft: "auto" }}>read only · a rule of yours with this name would win</span>
            ) : (
              <span style={{ marginLeft: "auto", display: "flex", gap: 6 }}>
                {onEdit && !editing && <button className="btn sm ghost" type="button" onClick={onEdit}>Edit</button>}
                {onRemove && <button className="btn sm ghost danger" type="button" onClick={onRemove}>Remove</button>}
              </span>
            )}
          </div>
          <div className="rsx">
            <span className="kwd">when</span>
            {rule.task?.length ? <Pill>task is {rule.task.join(" or ")}</Pill> : null}
            {rule.repo ? <Pill>repo in <span className="mono">{rule.repo}</span></Pill> : null}
            {!rule.task?.length && !rule.repo && <span className="faint">always</span>}
            <span className="kwd">then</span>
            {rule.use?.length ? <><span className="faint">use only</span>{who(rule.use)}</> : null}
            {rule.never?.length ? <><span className="faint">never</span>{who(rule.never)}</> : null}
            {!rule.use?.length && !rule.never?.length && <span className="faint">nothing yet</span>}
          </div>
        </>
      )}
      {(editing || fresh) && (
        <div className="redit" style={fresh ? { borderTop: 0, paddingTop: 0, marginTop: 0 } : undefined}>
          <label>
            <span className="faint">Name</span>
            <input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder="client code stays on paid plans" autoFocus={fresh} />
          </label>
          <div className="rg">
            <label>
              <span className="faint">Kind of task (none picked: every kind)</span>
              <span style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
                {tasks.map((t) => (
                  <button key={t} type="button" className={"f" + (task.includes(t) ? " on" : "")} aria-pressed={task.includes(t)} onClick={() => setTask(task.includes(t) ? task.filter((x) => x !== t) : [...task, t])}>
                    {t}
                  </button>
                ))}
              </span>
            </label>
          </div>
          <div className="rg">
            <label>
              <span className="faint">Repo pattern</span>
              <input className="input mono" style={{ fontSize: 12.5 }} value={repo} onChange={(e) => setRepo(e.target.value)} placeholder="anywhere, or ~/work/acme/**" />
            </label>
          </div>
          <div className="rg">
            <label>
              <span className="faint">Use only</span>
              <input className="input" value={use} onChange={(e) => setUse(e.target.value)} placeholder="claude, codex" />
            </label>
            <label>
              <span className="faint">Never</span>
              <input className="input" value={never} onChange={(e) => setNever(e.target.value)} placeholder={classes.join(", ")} />
            </label>
          </div>
          <div className="faint" style={{ fontSize: 12 }}>
            Name CLIs (claude, codex…), plan pools (anthropic-max…), or {classes.join(", ")}, separated by commas.
          </div>
          <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
            <button className="btn sm pri" type="button" disabled={busy} onClick={save}>{fresh ? "Add rule" : "Save rule"}</button>
            <button className="btn sm" type="button" disabled={busy} onClick={onDone}>Cancel</button>
          </div>
        </div>
      )}
    </article>
  );
}

function TestTask({ tasks, theme }: { tasks: string[]; theme: "dark" | "light" }) {
  const { say } = useShared();
  const [prompt, setPrompt] = useState("");
  const [task, setTask] = useState("");
  const [res, setRes] = useState<TestResp | null>(null);
  const [busy, setBusy] = useState(false);
  const busyRef = useRef(false);
  const run = async () => {
    // One test at a time, from the button or Ctrl+Enter alike.
    if ((!prompt.trim() && !task) || busyRef.current) return;
    busyRef.current = true;
    setBusy(true);
    try {
      setRes(await post<TestResp>("/v1/afk/rules/test", { prompt, task }));
    } catch (e) {
      say(String((e as Error).message ?? e), true);
    } finally {
      busyRef.current = false;
      setBusy(false);
    }
  };
  const routes = res ? [res.choice, ...(res.by_harness ?? []).filter((x) => !(x.harness === res.choice.harness && x.model === res.choice.model))] : [];
  return (
    <div className="box" style={{ padding: 18, display: "flex", flexDirection: "column", gap: 14 }}>
      <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
        <b style={{ fontSize: 15 }}>Test a task</b>
        <span className="faint" style={{ fontSize: 12 }}>starts nothing</span>
      </div>
      <textarea
        className="input"
        rows={3}
        value={prompt}
        onChange={(e) => setPrompt(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) run();
        }}
        placeholder="audit the login flow for session fixation"
      />
      <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center" }}>
        <select className="input" value={task} onChange={(e) => setTask(e.target.value)} aria-label="Kind of task">
          <option value="">kind of task: let AFK guess</option>
          {tasks.map((t) => (
            <option key={t} value={t}>{t}</option>
          ))}
        </select>
        <button className="btn sm pri" type="button" disabled={busy || (!prompt.trim() && !task)} onClick={run}>{busy ? "Testing…" : "Test"}</button>
      </div>
      {res && (
        <>
          <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
            <span className="chip plain">task: <b style={{ color: "var(--fg)", fontWeight: 500 }}>{res.task}</b> {res.task_guessed && <span className="faint">guessed</span>}</span>
          </div>
          {res.mcp_note && <div className="faint" style={{ fontSize: 12.5 }}>{res.mcp_note}</div>}
          {(res.rules ?? []).length > 0 ? (
            <div className="res">
              {(res.rules ?? []).map((x) => (
                <div key={x.source + (x.pack ?? "") + x.name} className={x.applies ? "ok" : "no"}>
                  <span className={"mk" + (x.applies ? " good" : "")}>{x.applies ? "applies" : "skips"}</span>
                  <div>
                    <b>{x.name}</b> {x.pack && <span className="faint">(pack {x.pack})</span>}
                    {x.source === "project" && <span className="faint">(this project)</span>}
                    {x.applies && <div className="faint" style={{ fontSize: 12 }}>removed {x.removed} route{x.removed === 1 ? "" : "s"}{x.unsure ? `, ${x.unsure} of them because AFK couldn't tell their sign-in` : ""}</div>}
                    {!x.applies && x.task?.length && !x.task.includes(res.task) ? (
                      <div className="faint" style={{ fontSize: 12 }}>the task is {res.task}, not {x.task.join(" or ")}</div>
                    ) : !x.applies && x.repo ? (
                      <div className="faint" style={{ fontSize: 12 }}>not in <span className="mono">{x.repo}</span></div>
                    ) : null}
                    {x.note && <div className="faint" style={{ fontSize: 12 }}>{x.note}</div>}
                  </div>
                </div>
              ))}
            </div>
          ) : (
            <div className="faint" style={{ fontSize: 12.5 }}>No rules to apply.</div>
          )}
          <div>
            <div className="sec" style={{ marginBottom: 6 }}>Routes after the rules</div>
            {routes.map((x, i) => (
              <div className="rr" key={x.harness + x.model + i}>
                <Logo h={x.harness} model={x.model} theme={theme} size="sm" />
                <span className="mono" style={{ fontSize: 12.5 }}>{routeText(x.harness, x.model, x.effort)}</span>
                <span style={{ marginLeft: "auto", fontSize: 12 }} className={i === 0 ? "good" : "faint"}>{i === 0 ? "AFK would pick this" : "kept"}</span>
              </div>
            ))}
          </div>
          <div className="faint" style={{ fontSize: 12 }}>
            The same answer as <span className="mono">afk rules test "…"</span> in a terminal, for the folder afk host runs in.
          </div>
        </>
      )}
    </div>
  );
}
