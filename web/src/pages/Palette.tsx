import { useEffect, useMemo, useRef, useState } from "react";
import type { ConfigData } from "../api";
import { navigate, useLoad, useShared } from "../App";
import { runTitle, shortID } from "../ui";

interface Item {
  label: string;
  kind: string;
  go: () => void;
  hint?: string;
}

const PAGES: [string, string, string?][] = [
  ["Inbox", "/", "g i"],
  ["Runs", "/runs", "g r"],
  ["Plans · timeline", "/plans", "g p"],
  ["Plans · month report", "/plans/report"],
  ["Plans · route rules", "/plans/rules"],
  ["Setup · CLIs and tools", "/setup", "g s"],
  ["Setup · keys and serve", "/setup/keys"],
  ["Setup · settings", "/setup/settings"],
];

// Palette finds a page, a run or a setting by a few letters of it.
export function Palette({ close }: { close: () => void }) {
  const { runs } = useShared();
  const cfg = useLoad<ConfigData>("/v1/afk/config", []);
  const [q, setQ] = useState("");
  const [on, setOn] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => input.current?.focus(), []);

  const items = useMemo(() => {
    const go = (to: string) => () => {
      navigate(to);
      close();
    };
    const all: Item[] = PAGES.map(([label, to, hint]) => ({ label, kind: "page", go: go(to), hint }));
    for (const r of runs ?? []) all.push({ label: runTitle(r), kind: "run", hint: `${r.harness ?? ""} · ${shortID(r.id)}`, go: go(`/runs/${encodeURIComponent(r.id)}`) });
    for (const row of cfg.data?.rows ?? []) {
      if (!row.label) continue;
      all.push({ label: row.label, kind: "setting", hint: row.key, go: go(`/setup/settings?key=${encodeURIComponent(row.key)}`) });
    }
    const words = q.toLowerCase().split(/\s+/).filter(Boolean);
    const hits = words.length ? all.filter((it) => words.every((w) => (it.label + " " + (it.hint ?? "") + " " + it.kind).toLowerCase().includes(w))) : all.filter((it) => it.kind !== "setting");
    return hits.slice(0, 40);
  }, [q, runs, cfg.data, close]);

  useEffect(() => setOn(0), [q]);
  // Results that arrive later keep a choice on the list.
  useEffect(() => setOn((n) => Math.max(0, Math.min(n, items.length - 1))), [items]);

  return (
    <div className="pal-back" onMouseDown={(e) => e.target === e.currentTarget && close()}>
      <div className="pal" role="dialog" aria-label="Search">
        <input
          ref={input}
          value={q}
          placeholder="Runs, plans, settings…"
          aria-label="Search"
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") close();
            else if (e.key === "ArrowDown") {
              e.preventDefault();
              setOn((n) => Math.max(0, Math.min(items.length - 1, n + 1)));
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              setOn((n) => Math.max(0, n - 1));
            } else if (e.key === "Enter") items[on]?.go();
          }}
        />
        <ul role="listbox">
          {items.map((it, i) => (
            <li key={it.kind + it.label + (it.hint ?? "") + i} role="option" aria-selected={i === on} className={i === on ? "on" : ""} onMouseEnter={() => setOn(i)} onClick={it.go}>
              <span className="faint" style={{ fontSize: 11.5, width: 52 }}>{it.kind}</span>
              <span style={{ minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{it.label}</span>
              {it.hint && <span className="k mono">{it.hint}</span>}
            </li>
          ))}
          {items.length === 0 && <li className="faint">Nothing matches.</li>}
        </ul>
      </div>
    </div>
  );
}
