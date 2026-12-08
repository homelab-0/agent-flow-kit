import { useEffect, useRef, useState, type ReactNode } from "react";
import type { RunItem } from "./api";

// ---- Theme: the system's, unless chosen; remembered per browser.

export type Theme = "dark" | "light";

export function systemTheme(): Theme {
  return window.matchMedia?.("(prefers-color-scheme: light)").matches ? "light" : "dark";
}

export function storedTheme(): Theme | null {
  try {
    const t = localStorage.getItem("afk.theme");
    return t === "dark" || t === "light" ? t : null;
  } catch {
    return null;
  }
}

export function storeTheme(t: Theme | null) {
  try {
    if (t) localStorage.setItem("afk.theme", t);
    else localStorage.removeItem("afk.theme");
  } catch {
    /* private window */
  }
}

// ---- Logos: the TUI's own marks.

const colour = new Set(["claude", "codex", "vllm", "agy", "devin", "kiro", "qwen", "gemini", "strata", "koboldcpp", "lemonade"]);
const mono = new Set(["grok", "ollama", "opencode", "pi", "cursor", "kimi", "copilot", "llamacpp", "lmstudio", "mlx"]);

// Model families with a logo: the TUI's table in logo_family.go, which a
// Go test keeps this one equal to. Each is a name, the pattern the last
// part of a model's lower-cased name must match, the logo, and whether
// it is a single-colour mark.
const families: [string, RegExp, string, boolean][] = [
  ["Nemotron", /^(nemotron|llama-?[0-9.]+-nemotron)/, "nvidia", false],
  ["Qwen", /^(qwen|qwq|qvq)([^a-z]|$)/, "qwen", false],
  ["DeepSeek", /^deepseek([^a-z]|$)/, "deepseek", false],
  ["Llama", /^((meta-)?llama-?v?[0-9]|codellama([^a-z]|$))/, "meta", false],
  ["Gemma", /^(code|med)?gemma([^a-z]|$)/, "gemma", false],
  ["Gemini", /^gemini-?([0-9]|pro|flash)/, "gemini", false],
  ["Mistral", /^(mistral|mixtral|codestral|devstral|magistral|ministral|pixtral)([^a-z]|$)/, "mistral", false],
  ["Phi", /^phi-?[0-9]/, "microsoft", false],
  ["GLM", /^(chat)?glm-?[0-9]/, "zhipu", false],
  ["MiniMax", /^(minimax[-_]|abab[0-9])/, "minimax", false],
  ["Cohere", /^((c4ai-)?command-(r|a|light|nightly)([^a-z]|$)|(c4ai-)?aya-(expanse|vision|23|101))/, "cohere", false],
  ["StepFun", /^step-?[0-9]([^0-9]|$)/, "stepfun", false],
  ["Granite", /^granite(-code|-guardian|-embedding)?[-:]?[0-9]/, "ibm", true],
  ["LFM", /^lfm-?[0-9]/, "liquid", true],
  ["Hermes", /^(nous-)?hermes-?[0-9]/, "nousresearch", true],
  ["Kimi", /^(kimi-|moonshot-v)/, "kimi", true],
  ["GPT", /^(gpt-?[0-9][0-9.]*(o|-|:|$)|gpt-oss|chatgpt-|o[134](-(mini|pro|preview|high|deep-research))*(-[0-9]{4}-[0-9]{2}-[0-9]{2})?$)/, "openai", true],
  ["Claude", /^claude-(opus|sonnet|haiku|fable|mythos|instant|[0-9])/, "claude", false],
  ["Grok", /^grok-?([0-9]|code|beta)/, "grok", true],
];

// familyLogo is the logo file and name of a model's family, or null. It
// sits on the same dark tile as every logo.
export function familyLogo(model: string | undefined): { file: string; name: string } | null {
  // ASCII only, as the TUI reads it.
  let n = (model ?? "").replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, "").replace(/[A-Z]/g, (c) => c.toLowerCase());
  n = n.slice(n.lastIndexOf("/") + 1).replace(/^([a-z]+\.)+/, "").replaceAll(" ", "-");
  for (const [name, re, logo, single] of families) {
    if (re.test(n)) return { file: single ? `/logos/${logo}-light.png` : `/logos/${logo}.png`, name };
  }
  return null;
}

const display: Record<string, string> = {
  claude: "Claude Code",
  codex: "Codex",
  grok: "Grok",
  agy: "Antigravity",
  opencode: "OpenCode",
  pi: "Pi",
  ollama: "Ollama",
  cursor: "Cursor",
  kimi: "Kimi",
  copilot: "Copilot",
  devin: "Devin",
  kiro: "Kiro",
  qwen: "Qwen",
  gemini: "Gemini",
  vllm: "vLLM",
  llamacpp: "llama.cpp",
  lmstudio: "LM Studio",
  strata: "Strata",
  koboldcpp: "KoboldCpp",
  lemonade: "Lemonade",
  mlx: "MLX",
};

export function cliName(h?: string): string {
  if (!h) return "";
  return display[h] ?? h;
}

// The tile behind a logo is dark in both themes, so a single-colour
// mark is always its light copy.
export function logoFile(h: string | undefined): string {
  if (!h) return "";
  if (colour.has(h)) return `/logos/${h}.png`;
  if (mono.has(h)) return `/logos/${h}-light.png`;
  return "";
}

// theme is no longer read (the tile is dark in both themes); callers still pass it.
export function Logo({ h, size }: { h?: string; theme?: Theme; size?: "sm" | "md" }) {
  const f = logoFile(h);
  return (
    <span className={"lg" + (size ? " " + size : "")} title={cliName(h)}>
      {f ? <img src={f} alt={cliName(h)} /> : <span className="mono" style={{ fontSize: 10, color: "var(--fg2)" }}>{(h ?? "?").slice(0, 2).toUpperCase()}</span>}
    </span>
  );
}

// ---- Esc, from the TUI's own pixel grid.

export interface EscPixels {
  rows: string[];
  palette: Record<string, string>;
}

let escCache: Promise<{ sleep: EscPixels[]; awake: EscPixels[] } | null> | null = null;

function escFrames() {
  if (!escCache) {
    escCache = fetch("/v1/afk/web/esc", { credentials: "same-origin" })
      .then((r) => (r.ok ? r.json() : null))
      .catch(() => null);
  }
  return escCache;
}

function EscSVG({ f, scale }: { f: EscPixels; scale: number }) {
  const rects: ReactNode[] = [];
  f.rows.forEach((row, y) => {
    let x = 0;
    while (x < row.length) {
      const c = row[x];
      let w = 1;
      while (x + w < row.length && row[x + w] === c) w++;
      const fill = f.palette[c];
      if (fill) rects.push(<rect key={`${x}.${y}`} x={x} y={y} width={w} height={1} fill={fill} />);
      x += w;
    }
  });
  const width = f.rows[0]?.length ?? 24;
  return (
    <svg className="esc-px" width={width * scale} height={f.rows.length * scale} viewBox={`0 0 ${width} ${f.rows.length}`} shapeRendering="crispEdges" aria-hidden="true">
      {rects}
    </svg>
  );
}

// Esc: asleep in the hammock, swaying (a frame every 900 ms, a z every
// 650 ms), or awake for the sign-in page.
export function Esc({ awake, scale = 3 }: { awake?: boolean; scale?: number }) {
  const [frames, setFrames] = useState<{ sleep: EscPixels[]; awake: EscPixels[] } | null>(null);
  const [n, setN] = useState(0);
  useEffect(() => {
    let live = true;
    escFrames().then((f) => live && setFrames(f));
    return () => {
      live = false;
    };
  }, []);
  useEffect(() => {
    if (window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) return;
    if (awake) return;
    const t = setInterval(() => setN((x) => x + 1), 650);
    return () => clearInterval(t);
  }, [awake]);
  if (!frames) return <span style={{ width: 24 * scale, height: 12 * scale, display: "inline-block" }} />;
  const list = awake ? frames.awake : frames.sleep;
  if (!list?.length) return null;
  const f = awake ? list[0] : pickSleep(list, n);
  return (
    <span role="img" aria-label={awake ? "Esc, awake" : "Esc, asleep in the hammock"} title={awake ? "Esc" : "Esc is chilling"} style={{ display: "flex" }}>
      <EscSVG f={f} scale={scale} />
    </span>
  );
}

// pickSleep combines the sway (every 900 ms) and the z's (every 650 ms):
// the host sends the frames as sway*4 + z.
function pickSleep(list: EscPixels[], n: number): EscPixels {
  const sway = Math.floor((n * 650) / 900) % 2;
  const z = n % 4;
  return list[sway * 4 + z] ?? list[0];
}

// ---- Icons (stroke, 24 grid, as the mockups draw them).

export function Icon({ name, size = 16 }: { name: string; size?: number }) {
  const p = { width: size, height: size, viewBox: "0 0 24 24", fill: "none", stroke: "currentColor", strokeWidth: 1.7, strokeLinecap: "round" as const, strokeLinejoin: "round" as const, "aria-hidden": true };
  switch (name) {
    case "inbox":
      return (<svg {...p}><path d="M3 13h5l1.5 3h5L16 13h5" /><path d="M5.5 5h13L21 13v6H3v-6z" /></svg>);
    case "runs":
      return (<svg {...p}><path d="M3 12h4l3-7 4 14 3-7h4" /></svg>);
    case "plans":
      return (<svg {...p}><path d="M4 7h7M14 7h6M4 12h3M10 12h10M4 17h11M18 17h2" /></svg>);
    case "setup":
      return (<svg {...p}><rect x="3.5" y="3.5" width="7" height="7" rx="1.5" /><rect x="13.5" y="3.5" width="7" height="7" rx="1.5" /><rect x="3.5" y="13.5" width="7" height="7" rx="1.5" /><rect x="13.5" y="13.5" width="7" height="7" rx="1.5" /></svg>);
    case "search":
      return (<svg {...p}><circle cx="11" cy="11" r="6.5" /><path d="m16 16 4.5 4.5" /></svg>);
    case "check":
      return (<svg {...p}><path d="m5 12.5 4.5 4.5L19 7.5" /></svg>);
    case "x":
      return (<svg {...p}><path d="M6 6l12 12M18 6 6 18" /></svg>);
    case "lock":
      return (<svg {...p}><rect x="5" y="10.5" width="14" height="10" rx="2" /><path d="M8.5 10.5V7.5a3.5 3.5 0 0 1 7 0v3" /></svg>);
    case "pause":
      return (<svg {...p}><path d="M9 6v12M15 6v12" /></svg>);
    case "warn":
      return (<svg {...p}><path d="M12 4 2.8 19.5h18.4z" /><path d="M12 10v4M12 17h.01" /></svg>);
    case "swap":
      return (<svg {...p}><path d="M7 7h11l-3-3M17 17H6l3 3" /></svg>);
    case "race":
      return (<svg {...p}><path d="M5 20V5M5 5h11l-2 3.5L16 12H5" /></svg>);
    case "key":
      return (<svg {...p}><circle cx="8" cy="12" r="3.5" /><path d="M11.5 12H21M17 12v3M20 12v2" /></svg>);
    case "sun":
      return (<svg {...p}><circle cx="12" cy="12" r="4" /><path d="M12 2.5v2M12 19.5v2M2.5 12h2M19.5 12h2M5.3 5.3l1.4 1.4M17.3 17.3l1.4 1.4M5.3 18.7l1.4-1.4M17.3 6.7l1.4-1.4" /></svg>);
    case "moon":
      return (<svg {...p}><path d="M19.5 14.5A8 8 0 0 1 9.5 4.5a8 8 0 1 0 10 10z" /></svg>);
    case "dot":
      return (<svg {...p}><circle cx="12" cy="12" r="3" fill="currentColor" /></svg>);
    case "step":
      return (<svg {...p}><path d="M8 12h8" /></svg>);
    case "file":
      return (<svg {...p}><path d="M7 3.5h7l4 4V20.5H7z" /><path d="M14 3.5v4h4" /></svg>);
    case "term":
      return (<svg {...p}><path d="m5 8 4 4-4 4M11 17h8" /></svg>);
    case "out":
      return (<svg {...p}><path d="M14 4h6v6M20 4l-9 9M18 14v6H4V6h6" /></svg>);
    case "back":
      return (<svg {...p}><path d="M15 5l-7 7 7 7" /></svg>);
    case "plus":
      return (<svg {...p}><path d="M12 5v14M5 12h14" /></svg>);
  }
  return null;
}

// ---- Times and sizes.

export function parseTime(s?: string): Date | null {
  if (!s) return null;
  const d = new Date(s);
  return isNaN(d.getTime()) || d.getFullYear() < 2000 ? null : d;
}

export function clock(s?: string | Date | null): string {
  const d = typeof s === "string" || s == null ? parseTime(s ?? undefined) : s;
  if (!d) return "";
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
}

export function dayClock(s?: string | Date | null): string {
  const d = typeof s === "string" || s == null ? parseTime(s ?? undefined) : s;
  if (!d) return "";
  const now = new Date();
  if (d.toDateString() === now.toDateString()) return clock(d);
  const y = new Date(now);
  y.setDate(now.getDate() - 1);
  if (d.toDateString() === y.toDateString()) return "yesterday " + clock(d);
  return d.toLocaleDateString([], { weekday: "short", day: "numeric", month: "short" }) + " " + clock(d);
}

export function span(secs: number): string {
  if (!isFinite(secs) || secs < 0) return "";
  if (secs < 60) return `${Math.round(secs)}s`;
  const m = Math.floor(secs / 60);
  if (m < 60) return `${m}m ${String(Math.round(secs % 60)).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h}h ${String(m % 60).padStart(2, "0")}m`;
  return `${Math.floor(h / 24)}d ${h % 24}h`;
}

export function shortSpan(secs: number): string {
  if (secs < 60) return `${Math.max(0, Math.round(secs))}s`;
  const m = Math.floor(secs / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h}h`;
  return `${Math.floor(h / 24)}d`;
}

export function since(s?: string): number {
  const d = parseTime(s);
  return d ? (Date.now() - d.getTime()) / 1000 : 0;
}

export function until(s?: string): string {
  const d = parseTime(s);
  if (!d) return "";
  const secs = (d.getTime() - Date.now()) / 1000;
  if (secs <= 0) return "now";
  if (secs < 24 * 3600) return "in " + shortSpan(secs) + (secs > 3600 ? " " + Math.floor((secs % 3600) / 60) + "m" : "");
  return d.toLocaleDateString([], { weekday: "short" }) + " " + clock(d);
}

export function pct(n: number | null | undefined): string {
  return n == null ? "unknown" : `${Math.round(n)}%`;
}

export function shortID(id: string): string {
  return id.replace(/^r-/, "");
}

export function runTitle(r: RunItem): string {
  return r.title || r.record?.title || (r.where === "serve" ? "Served call" + (r.record?.key ? " · " + r.record.key : "") : "Untitled run");
}

export function routeText(h?: string, m?: string, effort?: string): string {
  return [h, m, effort].filter(Boolean).join(" · ");
}

// ---- Small parts.

export function Kbd({ children }: { children: ReactNode }) {
  return <span className="kbd">{children}</span>;
}

export function Toggle({ on, locked, onChange, label }: { on: boolean; locked?: boolean; onChange?: (v: boolean) => void; label: string }) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={on}
      aria-label={label}
      className={"tog" + (on ? " on" : "") + (locked ? " locked" : "")}
      disabled={locked}
      onClick={() => !locked && onChange?.(!on)}
    />
  );
}

export function Hatch({ w = 40, h = 10 }: { w?: number; h?: number }) {
  return <span className="hatch" style={{ width: w, height: h }} />;
}

export function useNow(ms = 1000): number {
  const [n, setN] = useState(Date.now());
  useEffect(() => {
    const t = setInterval(() => setN(Date.now()), ms);
    return () => clearInterval(t);
  }, [ms]);
  return n;
}

export function useLatest<T>(v: T) {
  const r = useRef(v);
  r.current = v;
  return r;
}

// ---- Diffs: a unified patch split into files and lines.

export interface DiffLine {
  kind: "a" | "d" | "c" | "h";
  old?: number;
  new?: number;
  text: string;
}

export interface DiffFile {
  path: string;
  add: number;
  del: number;
  lines: DiffLine[];
  binary?: boolean;
}

export function parsePatch(patch: string): DiffFile[] {
  const files: DiffFile[] = [];
  let cur: DiffFile | null = null;
  let o = 0;
  let n = 0;
  // oldLeft and newLeft are the lines the hunk header says are still to
  // come: inside a hunk, a line is the file's own, even one that starts
  // with "--- " or "+++ " (a deleted "-- comment", an added "++ x").
  let oldLeft = 0;
  let newLeft = 0;
  let inHunks = false;
  for (const line of patch.split("\n")) {
    if (cur && (oldLeft > 0 || newLeft > 0)) {
      let body = true;
      if (line.startsWith("+")) {
        cur.add++;
        newLeft--;
        cur.lines.push({ kind: "a", new: n++, text: line.slice(1) });
      } else if (line.startsWith("-")) {
        cur.del++;
        oldLeft--;
        cur.lines.push({ kind: "d", old: o++, text: line.slice(1) });
      } else if (line.startsWith(" ") || line === "") {
        oldLeft--;
        newLeft--;
        cur.lines.push({ kind: "c", old: o++, new: n++, text: line.slice(1) });
      } else if (line.startsWith("\\")) {
        cur.lines.push({ kind: "h", text: line });
      } else {
        // A hunk cut short: stop counting and read this line as a header.
        oldLeft = newLeft = 0;
        body = false;
      }
      if (body) continue;
    }
    if (line.startsWith("diff --git ")) {
      const m = / b\/(.*)$/.exec(line);
      cur = { path: m ? m[1] : line.slice(11), add: 0, del: 0, lines: [] };
      files.push(cur);
      inHunks = false;
      continue;
    }
    if (!cur) continue;
    if (line.startsWith("\\")) {
      cur.lines.push({ kind: "h", text: line });
      continue;
    }
    if (line.startsWith("@@")) {
      const m = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(line);
      if (m) {
        o = +m[1];
        n = +m[3];
        oldLeft = m[2] == null ? 1 : +m[2];
        newLeft = m[4] == null ? 1 : +m[4];
        inHunks = true;
      }
      cur.lines.push({ kind: "h", text: line });
      continue;
    }
    if (inHunks) continue;
    if (line.startsWith("Binary files")) {
      cur.binary = true;
      continue;
    }
    if (line.startsWith("+++ b/")) cur.path = line.slice(6);
  }
  return files;
}
