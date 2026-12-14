// Parts more than one page draws: a run's changes, its steps, its rating
// and the actions on its changes.
import { useEffect, useMemo, useRef, useState, type JSX } from "react";
import { follow, get, post, type RunEvent, type RunItem } from "./api";
import { Link, useLoad, useShared } from "./App";
import { clock, Icon, Kbd, parsePatch, span, type DiffFile } from "./ui";

interface DiffData {
  run: string;
  waiting: boolean;
  repo?: string;
  branch?: string;
  patch: string;
  cut?: boolean;
}

export function useDiff(id: string | null, deps: unknown[] = []) {
  const d = useLoad<DiffData>(id ? `/v1/afk/runs/${encodeURIComponent(id)}/diff` : null, deps);
  const files = useMemo(() => (d.data ? parsePatch(d.data.patch) : []), [d.data]);
  return { ...d, files };
}

export function diffTotals(files: DiffFile[]) {
  return files.reduce((a, f) => ({ add: a.add + f.add, del: a.del + f.del }), { add: 0, del: 0 });
}

const kw = /\b(func|return|if|else|for|range|var|const|type|struct|interface|package|import|go|defer|switch|case|default|break|continue|nil|true|false|let|function|export|class|new|def|async|await)\b/g;

function Code({ text }: { text: string }) {
  // Keywords and strings, lightly: enough to read, never wrong.
  const parts: (string | { k: "k" | "s"; t: string })[] = [];
  let rest = text;
  const re = /("(?:[^"\\]|\\.)*"|`[^`]*`)/g;
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(text))) {
    if (m.index > last) parts.push(text.slice(last, m.index));
    parts.push({ k: "s", t: m[0] });
    last = m.index + m[0].length;
  }
  if (last < text.length) parts.push(text.slice(last));
  rest = "";
  void rest;
  return (
    <>
      {parts.map((p, i) => {
        if (typeof p !== "string") return <span key={i} style={{ color: "var(--str)" }}>{p.t}</span>;
        const out: (string | JSX.Element)[] = [];
        let l = 0;
        let km: RegExpExecArray | null;
        kw.lastIndex = 0;
        while ((km = kw.exec(p))) {
          if (km.index > l) out.push(p.slice(l, km.index));
          out.push(<span key={km.index} style={{ color: "var(--kw)" }}>{km[0]}</span>);
          l = km.index + km[0].length;
        }
        if (l < p.length) out.push(p.slice(l));
        return <span key={i}>{out}</span>;
      })}
    </>
  );
}

// Changes: the files a run changed and the selected file's diff.
export function Changes({ files, cut, loading, error }: { files: DiffFile[]; cut?: boolean; loading?: boolean; error?: string }) {
  const [sel, setSel] = useState(0);
  useEffect(() => setSel(0), [files]);
  if (error) return <div className="err">{error}</div>;
  if (loading && !files.length) return <div className="empty">Reading the changes…</div>;
  if (!files.length) return <div className="empty">No changes are waiting for this run.</div>;
  const f = files[Math.min(sel, files.length - 1)];
  const max = 4000;
  const lines = f.lines.slice(0, max);
  return (
    <div style={{ display: "flex", gap: 16, flexWrap: "wrap", alignItems: "flex-start" }}>
      <div className="files" style={{ flex: "0 1 230px", minWidth: 200 }}>
        {files.map((x, i) => (
          <button key={x.path + i} className={"file" + (i === sel ? " on" : "")} type="button" onClick={() => setSel(i)} title={x.path}>
            <span className="mono" style={{ flex: 1, fontSize: 12, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", direction: "rtl", textAlign: "left" }}>
              {x.path}
            </span>
            {x.add > 0 && <span className="mono good" style={{ fontSize: 11.5 }}>+{x.add}</span>}
            {x.del > 0 && <span className="mono bad" style={{ fontSize: 11.5 }}>−{x.del}</span>}
          </button>
        ))}
        {cut && <div className="faint" style={{ fontSize: 12, padding: "6px 10px" }}>The diff is long; this is its first 2 MB. afk runs diff shows all of it.</div>}
      </div>
      <div className="diff" style={{ flex: "1 1 420px", minWidth: 0 }}>
        <div className="dh">
          <span className="mono" style={{ color: "var(--fg)", overflowWrap: "anywhere" }}>{f.path}</span>
          <span style={{ marginLeft: "auto" }} className="faint">Unified</span>
        </div>
        {f.binary && <div className="empty">A binary file changed.</div>}
        {lines.map((l, i) =>
          l.kind === "h" ? (
            <div key={i} className="dl hk">
              <span className="n" />
              <span className="n" />
              <span className="s" />
              <span>{l.text}</span>
            </div>
          ) : (
            <div key={i} className={"dl" + (l.kind === "a" ? " a" : l.kind === "d" ? " d" : "")}>
              <span className="n">{l.old ?? ""}</span>
              <span className="n">{l.new ?? ""}</span>
              <span className="s">{l.kind === "a" ? "+" : l.kind === "d" ? "−" : ""}</span>
              <span><Code text={l.text} /></span>
            </div>
          ),
        )}
        {f.lines.length > max && <div className="dl hk"><span /><span /><span /><span>{f.lines.length - max} more lines: afk runs diff shows them</span></div>}
      </div>
    </div>
  );
}

// Rating: did it solve the task? It moves future routing.
// keys: 1, 2 and 3 rate the run too (the inbox's review).
export function Rating({ run, onRated, keys }: { run: RunItem; onRated?: () => void; keys?: boolean }) {
  const { canManage, say, reloadRuns } = useShared();
  const [val, setVal] = useState(run.record?.outcome ?? "");
  useEffect(() => setVal(run.record?.outcome ?? ""), [run.record?.outcome]);
  if (!run.record) return null;
  const rate = async (o: string) => {
    const next = val === o ? "" : o;
    try {
      await post(`/v1/afk/runs/${encodeURIComponent(run.id)}/rate`, { outcome: next });
      setVal(next);
      say(next ? `Rated ${next === "wrong-pick" ? "wrong pick" : next}` : "Rating cleared");
      reloadRuns();
      onRated?.();
    } catch (e: any) {
      say(e.message, true);
    }
  };
  const opts: [string, string, string][] = [
    ["solved", "Solved", "1"],
    ["partly", "Partly", "2"],
    ["wrong-pick", "Wrong pick", "3"],
  ];
  const latest = useRef(rate);
  latest.current = rate;
  useEffect(() => {
    if (!keys || !canManage) return;
    const on = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.target instanceof HTMLElement && ["INPUT", "TEXTAREA", "SELECT"].includes(e.target.tagName)) return;
      const o = opts.find(([, , k]) => k === e.key);
      if (o) latest.current(o[0]);
    };
    window.addEventListener("keydown", on);
    return () => window.removeEventListener("keydown", on);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keys, canManage]);
  return (
    <div style={{ display: "flex", alignItems: "center", gap: 14, flexWrap: "wrap", borderTop: "1px solid var(--line)", paddingTop: 16 }}>
      <span className="muted">Did it solve the task?</span>
      <div className="seg" role="group" aria-label="Rating">
        {opts.map(([o, label, k]) => (
          <button key={o} type="button" className={val === o ? "on" : ""} disabled={!canManage} onClick={() => rate(o)} aria-pressed={val === o}>
            {label} <Kbd>{k}</Kbd>
          </button>
        ))}
      </div>
      <span className="faint" style={{ fontSize: 12.5 }}>Ratings move future routing.</span>
    </div>
  );
}

// ChangeActions: apply the run's changes to its checkout, or throw them
// away, as afk runs apply and discard do.
// inFlight are the runs with an apply or discard on its way, whichever
// button or key sent it: a second one waits for it to finish.
const inFlight = new Set<string>();

export function useChangeActions(run: RunItem | null, after?: () => void) {
  const { say, reloadRuns, canManage } = useShared();
  const [busy, setBusy] = useState("");
  const act = async (what: "apply" | "discard") => {
    if (!run || busy || inFlight.has(run.id)) return;
    if (what === "discard" && !window.confirm(`Throw away ${run.id}'s changes? Its worktree and branch are removed.`)) return;
    setBusy(what);
    inFlight.add(run.id);
    try {
      const r = await post<{ applied?: string[]; repo?: string; warning?: string; retained?: boolean }>(`/v1/afk/runs/${encodeURIComponent(run.id)}/${what}`);
      if (what === "apply") {
        const n = r.applied?.length ?? 0;
        say(`Applied ${n} ${n === 1 ? "file" : "files"} to ${r.repo}, uncommitted.` + (r.retained ? " Worktree retained for review." : "") + (r.warning ? " " + r.warning : ""), !!r.warning);
      } else say(`Discarded ${run.id}'s changes.`);
      reloadRuns();
      after?.();
    } catch (e: any) {
      say(e.message, true);
    } finally {
      inFlight.delete(run.id);
      setBusy("");
    }
  };
  return { busy, act, canManage };
}

export function ChangeButtons({ run, after }: { run: RunItem; after?: () => void }) {
  const { busy, act, canManage } = useChangeActions(run, after);
  if (!run.changes) return null;
  // A race side's changes are kept by picking its side, not one by one.
  if (run.where === "race") {
    if (run.record?.race?.blind && run.record.race.kept != null) {
      return <span className="muted">Retained copy · remove with <code>afk runs discard {run.id}</code></span>;
    }
    if (!run.record?.race) return <span className="muted">Race comparison pending</span>;
    return (
      <Link to="/" className="btn">
        Pick a side in the Inbox
      </Link>
    );
  }
  const tip = canManage ? undefined : "web.control is look: changes are made in the TUI";
  return (
    <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
      <button className="btn danger" type="button" disabled={!canManage || !!busy} title={tip} onClick={() => act("discard")}>
        {busy === "discard" ? "Discarding…" : "Discard"}
      </button>
      <button className="btn pri" type="button" disabled={!canManage || !!busy} title={tip} onClick={() => act("apply")}>
        {busy === "apply" ? "Applying…" : "Apply to checkout"} <Kbd>A</Kbd>
      </button>
    </div>
  );
}

// ---- Steps, from the run's events.

export function useEvents(id: string | null, live: boolean) {
  const [events, setEvents] = useState<RunEvent[]>([]);
  const [error, setError] = useState("");
  const shown = useRef<string | null>(null);
  useEffect(() => {
    if (!id) return;
    let on = true;
    if (shown.current !== id) {
      // Another run: start empty. The same run going from live to ended
      // keeps its steps while the last of them load.
      shown.current = id;
      setEvents([]);
    }
    setError("");
    // Every event is merged by its seq, as it comes: a burst loses none,
    // and the snapshot keeps what the stream brought while it loaded.
    const add = (more: RunEvent[]) =>
      setEvents((evs) => {
        const by = new Map(evs.map((e) => [e.seq, e]));
        for (const e of more) by.set(e.seq, e);
        return [...by.values()].sort((a, b) => a.seq - b.seq);
      });
    const load = () =>
      get<{ events: RunEvent[] }>(`/v1/afk/runs/${encodeURIComponent(id)}/events`)
        .then((d) => on && add(d.events ?? []))
        .catch((e) => on && setError(String(e.message ?? e)));
    const stop = live
      ? follow({ kinds: ["run.event"], run: id }, (e) => {
          if (!on) return;
          // The stream missed some: read the file again, merged by seq.
          if (e.kind === "gap") load();
          else if (e.kind === "run.event" && e.run === id && e.data) add([e.data as RunEvent]);
        })
      : () => {};
    load();
    return () => {
      on = false;
      stop();
    };
  }, [id, live]);
  return { events, error };
}

// steps folds a run's events into one line per step: a started step and
// its end are one line.
export interface StepLine {
  at: string;
  icon: string;
  text: string;
  detail?: string;
  right?: string;
  status: string;
  bad?: boolean;
}

export function stepLines(events: RunEvent[]): StepLine[] {
  const out: StepLine[] = [];
  const byID = new Map<string, number>();
  for (const e of events) {
    switch (e.kind) {
      case "started":
        out.push({ at: e.at, icon: "step", text: "Started", detail: e.where ? `(${e.where === "here" ? "in AFK" : e.where})` : "", status: "done" });
        break;
      case "route":
        out.push({ at: e.at, icon: "swap", text: `Routed to ${[e.harness, e.model].filter(Boolean).join(" · ")}`, status: "done" });
        break;
      case "step": {
        const s = e.step;
        if (!s) break;
        const line: StepLine = { at: e.at, icon: stepIcon(s.name, s.op), text: s.name, detail: s.detail, status: s.status, bad: s.status === "failed" };
        if (s.id && byID.has(s.id)) {
          const i = byID.get(s.id)!;
          const first = out[i];
          const took = (new Date(e.at).getTime() - new Date(first.at).getTime()) / 1000;
          out[i] = { ...first, status: s.status, bad: s.status === "failed", right: took >= 1 ? span(took) : first.right, detail: s.detail || first.detail };
        } else {
          if (s.id) byID.set(s.id, out.length);
          out.push(line);
        }
        break;
      }
      case "tokens":
        break;
      case "ended":
        out.push({ at: e.at, icon: e.status === "done" ? "check" : e.status === "stopped" ? "pause" : "x", text: e.status === "done" ? "Done" : e.status === "stopped" ? "Stopped" : "Failed", detail: e.error || (e.exit ? `exit ${e.exit}` : ""), status: "done", bad: e.status === "failed" });
        break;
    }
  }
  return out;
}

function stepIcon(name: string, op?: string): string {
  const n = (op || name).toLowerCase();
  if (/(edit|write|patch|apply)/.test(n)) return "file";
  if (/(bash|shell|exec|run|command)/.test(n)) return "term";
  if (/(read|view|open)/.test(n)) return "file";
  if (/(search|grep|glob|find|web)/.test(n)) return "search";
  return "step";
}

export function Steps({ events, live, max }: { events: RunEvent[]; live?: boolean; max?: number }) {
  const lines = stepLines(events);
  const shown = max ? lines.slice(-max) : lines;
  if (!lines.length) return <div className="empty">No steps yet. Each CLI reports its steps as it takes them.</div>;
  return (
    <div className="steps">
      {max && lines.length > max && <div className="faint" style={{ fontSize: 12, padding: "4px 20px 8px" }}>{lines.length - max} earlier steps</div>}
      {shown.map((l, i) => {
        const cur = live && i === shown.length - 1 && l.status === "started";
        return (
          <div key={i} className={"ev" + (cur ? " cur" : "")}>
            <span className="t">{clockSecs(l.at)}</span>
            <span className="i" style={l.bad ? { color: "var(--bad)" } : undefined}>
              <Icon name={cur ? "dot" : l.icon} size={11} />
            </span>
            <span className="d">
              {l.text}
              {l.detail ? <> <span className="mono" style={{ fontSize: 12.5, color: l.bad ? "var(--bad)" : "var(--fg2)" }}>{l.detail}</span></> : null}
            </span>
            <span className="r">{l.right ?? ""}</span>
          </div>
        );
      })}
    </div>
  );
}

export function clockSecs(s: string): string {
  const d = new Date(s);
  if (isNaN(d.getTime())) return "";
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
}

export { clock };
