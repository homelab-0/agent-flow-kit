// The web UI's way to afk host: the session, the API (every change with
// its CSRF token) and the live stream of events.

export type Control = "look" | "manage" | "manage+start-runs";

export interface SessionInfo {
  signed_in: boolean;
  csrf?: string;
  expires?: string;
  control?: Control;
  listen: string;
  machine: string;
}

let csrf = "";

export class APIError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

export async function session(): Promise<SessionInfo> {
  const r = await fetch("/v1/afk/web/session", { credentials: "same-origin", cache: "no-store" });
  const s = (await r.json()) as SessionInfo;
  csrf = s.csrf ?? "";
  return s;
}

let onSignedOut: () => void = () => {};
export function whenSignedOut(f: () => void) {
  onSignedOut = f;
}

export async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (method !== "GET") headers["X-AFK-CSRF"] = csrf;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const r = await fetch(path, {
    method,
    headers,
    credentials: "same-origin",
    cache: "no-store",
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let data: any = null;
  try {
    data = await r.json();
  } catch {
    data = null;
  }
  if (r.status === 401) onSignedOut();
  if (!r.ok) throw new APIError(r.status, (data && (data.error || data.message)) || r.statusText);
  return data as T;
}

export const get = <T,>(path: string) => call<T>("GET", path);
export const post = <T,>(path: string, body?: unknown) => call<T>("POST", path, body ?? {});

// ---- The resources' shapes, as the host writes them.

export interface Route {
  harness: string;
  model: string;
  effort?: string;
  entitlement_pool?: string;
  pool_headroom_pct?: number | null;
  cost_class?: string;
  effective_score?: number | null;
  benchmark_name?: string;
  benchmark_basis?: string;
  is_local?: boolean;
  engine?: string;
  gateway_kind?: string;
}

export interface RunRecord {
  id: string;
  started_at: string;
  ended_at: string;
  where: string;
  route: Route;
  exit: number;
  duration_s: number;
  pool_before: number | null;
  pool_after: number | null;
  files_changed: number | null;
  commits: number | null;
  outcome: string | null;
  worktree?: string;
  key?: string;
  race?: { id: string; side: string; other?: string; check?: number | null; kept?: boolean | null; blind?: boolean; verdict?: string };
  adaptive?: { verdict: string; reason: string };
  reviews?: string;
  title?: string;
  pick?: string;
  passed_over?: { harness: string; model: string };
  headless?: boolean;
  tokens?: { input: number; output: number; context?: number; window?: number };
  dir?: string;
  conversation?: string;
  turn?: number;
}

export interface RunItem {
  id: string;
  status: string;
  where?: string;
  title?: string;
  harness?: string;
  model?: string;
  pool?: string;
  started?: string;
  ended?: string;
  waiting?: string;
  events: boolean;
  changes: boolean;
  record?: RunRecord;
}

export interface Job {
  id: string;
  prompt: string;
  status: string;
  error?: string;
  answer?: string;
  mode?: string;
  repo?: string;
}

export interface RunView {
  machine: string;
  run: RunItem;
  record?: RunRecord;
  job?: Job;
}

export interface StepInfo {
  id?: string;
  name: string;
  detail?: string;
  op?: string;
  status: string;
}

export interface RunEvent {
  seq: number;
  at: string;
  run: string;
  kind: string;
  where?: string;
  harness?: string;
  model?: string;
  step?: StepInfo;
  input?: number;
  output?: number;
  used?: number;
  window?: number;
  status?: string;
  exit?: number;
  error?: string;
}

export interface LimitRow {
  Label: string;
  Window: string;
  Left: number | null;
  Resets: string;
  Avoided: boolean;
  // Plan marks a limit over the whole plan the vendor names itself
  // ("Monthly credit limit"); Detail is what was used of it.
  Plan?: boolean;
  Detail?: string;
}

export interface PlanRow {
  Harness: string;
  Plan: string;
  FiveHour: number | null;
  Week: number | null;
  NoFiveHour: boolean;
  NoWeek: boolean;
  SignIn: string;
  Note: string;
  SetAside: boolean;
  Resets: string;
  ResetsWindow: string;
  Pace: string;
  Leans: boolean;
  RunsToday: number;
  Limits: LimitRow[] | null;
}

export interface StatusView {
  Updated: string;
  Plans: PlanRow[] | null;
  SignedOut: string[] | null;
}

export interface Reading {
  pool: string;
  plan?: string;
  window: string;
  limit?: string;
  whole_plan?: boolean;
  used_pct: number;
  resets_at: string;
  observed_at: string;
}

export interface HarnessRow {
  Name: string;
  Display: string;
  Version: string;
  Installed: boolean;
  SignIn: string;
  Routes: string;
  Update: string;
  Install: string;
  Path: string;
  Method: string;
  Models: string[] | null;
  Usage: string;
  Note: string;
  Login: string;
  LoginNote: string;
  Remote?: boolean;
}

// A sign-in afk host runs for someone on another computer.
export interface SigninFlow {
  id: string;
  cli: string;
  state: "starting" | "waiting" | "checking" | "signed_in" | "failed" | "cancelled";
  kind: "device" | "paste";
  link?: string;
  code?: string;
  needs_code?: boolean;
  started: string;
  deadline: string;
  ended?: string;
  unconfirmed?: boolean;
  error?: string;
}

export interface SigninList {
  clis: { cli: string; kind: string; installed: boolean }[];
  current?: SigninFlow;
}

export interface KeyRow {
  Name: string;
  Hint: string;
  Kind: string;
  Harness: string;
  Display: string;
  Models: string[] | null;
  PerMinute: number;
  PerDay: number;
  Concurrent: number;
  Dir: string;
  Mode: string;
  Revoked: boolean;
  Kept: boolean;
  Created: string;
  Runs: number;
  LastRun: string;
  Asks: string;
}

export interface APIView {
  KeysPath: string;
  Server: { Running: boolean; Addr: string; PID: number; Since: string; Listen: string; Open: boolean };
  PlanRuns: boolean;
  Keys: KeyRow[] | null;
}

export interface ConfigRow {
  key: string;
  value: string;
  group: string;
  label: string;
  desc?: string;
  choices?: string[];
  input?: string;
  hint?: string;
  editable: boolean;
  locked?: string;
  removable?: string;
}

export interface ConfigData {
  path: string;
  groups: string[];
  rows: ConfigRow[];
  warnings: string[];
}

export interface Rule {
  name: string;
  task?: string[];
  repo?: string;
  use?: string[];
  never?: string[];
  project?: boolean;
  pack?: string;
}

export interface RuleInfo {
  name: string;
  source: string;
  pack?: string;
  applies: boolean;
  task?: string[];
  repo?: string;
  use?: string[];
  never?: string[];
  removed: number;
  unsure?: number;
  note?: string;
}

export interface HostEvent {
  id: number;
  kind: string;
  at: string;
  run?: string;
  data?: any;
}

// follow streams the host's events; it reconnects by itself (the
// browser's EventSource does), carrying on from the last event seen.
// When the browser gives up (the host said 503, web.enabled was off),
// follow opens a new stream with a backoff and tells its caller "gap",
// so the page reads what it missed. A stream that drops asks whether
// the session still holds, so a sign-out elsewhere shows the sign-in
// page at once.
export function follow(params: { kinds?: string[]; run?: string }, on: (e: HostEvent) => void): () => void {
  const q = new URLSearchParams();
  if (params.kinds?.length) q.set("kinds", params.kinds.join(","));
  if (params.run) q.set("run", params.run);
  const handler = (m: MessageEvent) => {
    try {
      const e = JSON.parse(m.data) as HostEvent;
      if (!e.kind) e.kind = m.type;
      on(e);
    } catch {
      /* a line that isn't an event */
    }
  };
  let es: EventSource | null = null;
  let stopped = false;
  let asking = false;
  let retry = 0;
  let wait = 5000;
  const open = (reopened: boolean) => {
    if (stopped) return;
    const cur = new EventSource("/v1/afk/events?" + q.toString(), { withCredentials: true });
    es = cur;
    cur.onmessage = handler;
    for (const k of ["run.event", "runs.changed", "plans.changed", "config.changed", "audit", "gap"]) cur.addEventListener(k, handler as EventListener);
    cur.onopen = () => {
      wait = 5000;
      if (reopened) {
        reopened = false;
        on({ id: 0, kind: "gap", at: new Date().toISOString() });
      }
    };
    cur.onerror = () => {
      if (asking || stopped) return;
      asking = true;
      fetch("/v1/afk/web/session", { credentials: "same-origin", cache: "no-store" })
        .then((r) => {
          if (stopped) return;
          if (r.status === 401) {
            stopped = true;
            cur.close();
            onSignedOut();
            return;
          }
          // The browser gave up on this stream: open another later.
          if (cur.readyState === EventSource.CLOSED && !retry) {
            retry = window.setTimeout(() => {
              retry = 0;
              open(true);
            }, wait);
            wait = Math.min(wait * 2, 60000);
          }
        })
        .catch(() => {
          if (!stopped && cur.readyState === EventSource.CLOSED && !retry) {
            retry = window.setTimeout(() => {
              retry = 0;
              open(true);
            }, wait);
            wait = Math.min(wait * 2, 60000);
          }
        })
        .finally(() => {
          asking = false;
        });
    };
  };
  open(false);
  return () => {
    stopped = true;
    if (retry) window.clearTimeout(retry);
    es?.close();
  };
}

// This machine, as GET /v1/afk/machine reads it (afk local hw --json).
export interface MachineGPU {
  vendor: string;
  name: string;
  pci?: string;
  vram_total?: number;
  vram_used?: number;
  vram_known: boolean;
  used_known: boolean;
  unified?: boolean;
  shared_limit?: number;
  shared_used?: number;
  shared_used_known?: boolean;
  integrated?: boolean;
  driver?: string;
  cuda?: string;
  compute?: string;
  counts: boolean;
  why?: string;
  source: string;
  util?: number;
  util_known?: boolean;
}

// What each GPU is doing now, as GET /v1/afk/local/gpu reads it (afk
// local gpu --json).
export interface GPUProc {
  pid: number;
  name: string;
  kind?: string;
  mem?: number;
  mem_known: boolean;
  util?: number;
  util_known?: boolean;
}

export interface GPUNow extends MachineGPU {
  util_avg: number;
  util_max: number;
  util_reads: number;
  procs: GPUProc[];
  procs_known: boolean;
  procs_source?: string;
  procs_partial?: boolean;
  unlisted?: number;
  unlisted_known?: boolean;
  owners: { kind: "afk" | "engine" | "other"; label: string }[];
  others: { programs: number; util?: number; util_known: boolean; mem?: number; mem_known: boolean; compute_only?: boolean; partial?: boolean };
}

export interface GPUNowView {
  schema: string;
  read_at: string;
  samples: number;
  span_ms: number;
  gpus: GPUNow[];
  notes?: string[];
}

export interface Machine {
  os: string;
  arch: string;
  read_at: string;
  gpus: MachineGPU[];
  cpu: { model?: string; threads: number; cores?: number; online?: number; present?: number; limit?: number; features?: string[]; source: string };
  memory: { total?: number; available?: number; available_known: boolean; limit?: number; source: string };
  disks: { paths: string[]; labels: string[]; free: number; total: number; source: string }[];
  containers: { docker?: string; podman?: string; gpu?: string };
  notes?: string[];
}

// Which models can run here, as GET /v1/afk/local/models checks them
// (afk local models --json).
export interface ModelCheck {
  name: string;
  state: "ok" | "warn" | "busy" | "setup" | "fail" | "unknown";
  text: string;
}

export interface ModelFit {
  key: string;
  model: string;
  model_name: string;
  good_for?: string;
  engine: string;
  card: string;
  setup: string;
  cards: number;
  weights: string;
  format?: string;
  size_gb?: number;
  ctx: number;
  seqs: number;
  tps?: number;
  speed_from?: string;
  // AFK's own bench on this machine (afk local bench).
  prompt_tps?: number;
  measured?: boolean;
  shadowed_by?: string;
  tools: boolean;
  reasoning: boolean;
  vision: boolean;
  runs: "container" | "host";
  basis: "tested" | "sibling" | "reported" | "loadchat" | "estimate";
  basis_text: string;
  pick: boolean;
  status: "fits" | "busy" | "setup" | "no";
  checks: ModelCheck[];
  agent: boolean;
  unchecked?: string[];
}

export interface ModelGroup {
  gpu: string;
  count: number;
  card?: string;
  card_name?: string;
  near?: string[];
  ambiguous?: string[];
  by_memory?: boolean;
  why?: string;
  fits: ModelFit[];
}

export interface ModelsReport {
  schema: string;
  catalog: { url: string; fetched_at: string; sha256: string; bytes: number };
  target_ctx: number;
  read_at: string;
  groups: ModelGroup[];
  notes?: string[];
}

// One place a list of local models comes from (afk local sources).
export interface ModelSource {
  id: string;
  name: string;
  kind: "repos" | "installed" | "catalog";
  on: boolean;
  why?: string;
  about: string;
  builtin: boolean;
  setting: string;
  urls?: string[];
  file?: string;
  fetched_at?: string;
}

export interface InstalledModel {
  name: string;
  status?: string;
  check?: string;
  checked_at?: string;
  speed?: string;
  load_time?: string;
}

export interface InstalledEngine {
  name: string;
  display: string;
  running: boolean;
  note?: string;
  models: InstalledModel[];
}

export interface CatalogView {
  source: string;
  name: string;
  report?: ModelsReport;
  not_downloaded?: boolean;
  error?: string;
}

// What the sources that are on list (afk local models --json).
export interface SourcesView {
  schema: string;
  read_at: string;
  sources: ModelSource[];
  installed?: { engines: InstalledEngine[] };
  huggingface?: { sort?: string; fetched_at?: string; repos: HFRepo[] | null; not_read?: boolean; stale?: boolean; error?: string };
  lmstudio?: LMSView;
  catalogs: CatalogView[] | null;
}

// One model on LM Studio's list of staff picks. Every figure is LM
// Studio's own.
export interface LMSModel {
  key: string;
  description?: string;
  downloads?: number;
  likes?: number;
  formats?: string[];
  architectures?: string[];
  params?: string[];
  min_memory_bytes?: number;
  tool_use?: boolean;
  vision?: "yes" | "some";
  reasoning?: boolean;
  max_context?: number;
  updated?: string;
}

export interface LMSView {
  fetched_at?: string;
  models: LMSModel[] | null;
  installed: boolean;
  memory_bytes?: number;
  not_read?: boolean;
  stale?: boolean;
  error?: string;
}

export interface LocalModelsView {
  sources?: SourcesView;
  huggingface_token?: string;
  error?: string;
}

// GET /v1/afk/local/search?q= (afk local search --json): GGUF repos on
// Hugging Face for words, or one repo's quantizations and their fit.
export interface HFRepo {
  id: string;
  downloads: number;
  likes: number;
  updated?: string;
  gated?: boolean;
  pipeline?: string;
}

export interface GGUFShape {
  arch: string;
  name?: string;
  layers: number;
  train_ctx?: number;
  kv_per_token: number;
  kv_known: boolean;
  kv_layers: number;
  sliding_window?: number;
  recurrent?: boolean;
  mla?: boolean;
  experts?: number;
  experts_used?: number;
  params?: number;
  tools: boolean;
  has_template: boolean;
}

export interface GGUFFit {
  level: "gpu" | "experts" | "cpu" | "busy" | "too-big" | "unknown";
  ctx: number;
  weights: number;
  kv: number;
  need: number;
  gpu_free: number;
  ram_free: number;
  gpu_unread?: boolean;
  unified?: boolean;
  reserve?: number;
  capacity?: number;
  free_unread?: boolean;
  now_ctx?: number;
  max_ctx?: number;
  agent: boolean;
  text: string;
  notes?: string[];
}

export interface SearchQuant {
  quant: string;
  files: string[];
  bytes: number;
  fit: GGUFFit;
  pull?: string;
}

export interface SearchReport {
  schema: string;
  query: string;
  repos?: HFRepo[];
  repo?: {
    id: string;
    revision: string;
    commit: string;
    header_from?: string;
    shape: GGUFShape;
    target_ctx: number;
    check_ctx?: number;
    quants: SearchQuant[];
    read_at: string;
    notes?: string[];
  };
}

// GET /v1/afk/local/engines (afk-local-engines-view/1): each engine in words.
export interface LocalEngine {
  name: string;
  display: string;
  installed: boolean;
  running: boolean;
  installed_text: string;
  program?: string;
  build?: string;
  service?: string;
  server: string;
  api?: string;
  models?: string;
  embedding?: string;
  store?: string;
  next?: string;
  add?: "installs" | "shows";
  start_hint?: string;
  update_hint?: string;
  remove_hint?: string;
  notes?: string[];
  checks?: string[];
  speeds?: string[];
  can_stop: boolean;
  system_service: boolean;
  user_service: boolean;
  user_service_on: boolean;
}

// A container AFK started (afk local run), in the same view.
export interface LocalRun {
  recipe: string;
  name: string;
  runtime: { name: string; path: string };
  image: string;
  port: number;
  served?: string;
  ctx?: number;
  started_at: string;
  status?: string;
}
