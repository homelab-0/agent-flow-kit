import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { follow, get, session, whenSignedOut, type HostEvent, type RunItem, type SessionInfo } from "./api";
import { Esc, Icon, Kbd, storeTheme, storedTheme, systemTheme, type Theme } from "./ui";
import { Inbox, inboxCount } from "./pages/Inbox";
import { Runs } from "./pages/Runs";
import { RunDetail } from "./pages/RunDetail";
import { Plans } from "./pages/Plans";
import { Setup } from "./pages/Setup";
import { SignIn } from "./pages/SignIn";
import { Palette } from "./pages/Palette";

// ---- Where we are: a path, changed with the History API.

export function navigate(to: string) {
  if (to === location.pathname + location.search) return;
  history.pushState(null, "", to);
  window.dispatchEvent(new PopStateEvent("popstate"));
  window.scrollTo(0, 0);
}

// usePath is the page's path. It follows the query too (?key= on the
// settings), so Back and Forward between two queries draw the page again.
function usePath(): string {
  const [p, setP] = useState(location.pathname + location.search);
  useEffect(() => {
    const on = () => setP(location.pathname + location.search);
    window.addEventListener("popstate", on);
    return () => window.removeEventListener("popstate", on);
  }, []);
  return p.split("?")[0];
}

export function Link({ to, className, children, title, onClick }: { to: string; className?: string; children: ReactNode; title?: string; onClick?: () => void }) {
  return (
    <a
      href={to}
      className={className}
      title={title}
      onClick={(e) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
        e.preventDefault();
        onClick?.();
        navigate(to);
      }}
    >
      {children}
    </a>
  );
}

// ---- What every page shares.

interface HostInfo {
  machine: string;
  started: string;
  version: string;
  serve?: string;
}

export interface Shared {
  session: SessionInfo;
  theme: Theme;
  host: HostInfo | null;
  runs: RunItem[] | null;
  runsError: string;
  reloadRuns: () => void;
  // tick changes when the host says something changed, so pages reload.
  tick: { runs: number; plans: number; config: number };
  lastEvent: HostEvent | null;
  say: (msg: string, bad?: boolean) => void;
  canManage: boolean;
  canStart: boolean;
  lastLooked: number;
}

const Ctx = createContext<Shared | null>(null);
export function useShared(): Shared {
  const s = useContext(Ctx);
  if (!s) throw new Error("no shared state");
  return s;
}

// useLoad loads a resource, again whenever deps change.
export function useLoad<T>(path: string | null, deps: unknown[] = []): { data: T | null; error: string; loading: boolean; reload: () => void } {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [n, setN] = useState(0);
  const loaded = useRef<string | null>(null);
  useEffect(() => {
    if (!path) {
      // Nothing to load (a cleared search): a request still out is
      // dropped, so it no longer counts as loading.
      setLoading(false);
      return;
    }
    let live = true;
    if (loaded.current !== path) {
      // Another path (another month, another run): what the last one
      // said is not this one's, so show nothing until it loads.
      loaded.current = path;
      setData(null);
      setError("");
    }
    setLoading(true);
    get<T>(path)
      .then((d) => {
        if (!live) return;
        setData(d);
        setError("");
      })
      .catch((e) => live && setError(String(e.message ?? e)))
      .finally(() => live && setLoading(false));
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [path, n, ...deps]);
  return { data, error, loading, reload: () => setN((x) => x + 1) };
}

function lastLookedAt(): number {
  try {
    return Number(localStorage.getItem("afk.looked") || 0);
  } catch {
    return 0;
  }
}

export function App() {
  const [sess, setSess] = useState<SessionInfo | null>(null);
  const [failed, setFailed] = useState("");
  const [choice, setChoice] = useState<Theme | null>(storedTheme());
  const [sys, setSys] = useState<Theme>(systemTheme());
  const theme = choice ?? sys;

  useEffect(() => {
    const m = window.matchMedia?.("(prefers-color-scheme: light)");
    const on = () => setSys(systemTheme());
    m?.addEventListener("change", on);
    return () => m?.removeEventListener("change", on);
  }, []);
  useEffect(() => {
    document.documentElement.dataset.theme = theme;
  }, [theme]);

  const check = useCallback(() => {
    session()
      .then((s) => {
        setSess(s);
        setFailed("");
      })
      .catch(() => setFailed("afk host doesn't answer. Is it running? afk host status says."));
  }, []);
  useEffect(() => {
    check();
    whenSignedOut(() => check());
  }, [check]);

  const toggleTheme = () => {
    const next: Theme = theme === "dark" ? "light" : "dark";
    const c = next === sys ? null : next;
    setChoice(c);
    storeTheme(c);
  };

  if (!sess) {
    return (
      <div className="app">
        <div className="si">{failed ? <div className="err">{failed}</div> : <Esc />}</div>
      </div>
    );
  }
  if (!sess.signed_in) return <SignIn s={sess} />;
  return <Shell sess={sess} theme={theme} toggleTheme={toggleTheme} />;
}

function Shell({ sess, theme, toggleTheme }: { sess: SessionInfo; theme: Theme; toggleTheme: () => void }) {
  const path = usePath();
  const [runs, setRuns] = useState<RunItem[] | null>(null);
  const [runsError, setRunsError] = useState("");
  const [tick, setTick] = useState({ runs: 0, plans: 0, config: 0 });
  const [lastEvent, setLastEvent] = useState<HostEvent | null>(null);
  const [toast, setToast] = useState<{ msg: string; bad?: boolean } | null>(null);
  const [palette, setPalette] = useState(false);
  const [host, setHost] = useState<HostInfo | null>(null);
  const [hostUp, setHostUp] = useState(true);
  // lastLooked is fixed while you are in the inbox, and moves to when you
  // left it, so coming back shows only what ended since.
  const [lastLooked, setLastLooked] = useState(lastLookedAt());
  const toastTimer = useRef<number>(0);

  const say = useCallback((msg: string, bad?: boolean) => {
    setToast({ msg, bad });
    clearTimeout(toastTimer.current);
    toastTimer.current = window.setTimeout(() => setToast(null), bad ? 9000 : 4500);
  }, []);

  const reloadRuns = useCallback(() => {
    get<{ runs: RunItem[] }>("/v1/afk/runs?limit=500")
      .then((d) => {
        setRuns(d.runs);
        setRunsError("");
        setHostUp(true);
      })
      .catch((e) => {
        setRunsError(String(e.message ?? e));
        setHostUp(false);
      });
  }, []);

  useEffect(() => {
    reloadRuns();
    get<HostInfo>("/v1/afk/host").then(setHost).catch(() => setHostUp(false));
  }, [reloadRuns]);

  // Live: the host's events. Runs reload at most every 1.5 s.
  useEffect(() => {
    let pending = 0;
    const stop = follow({ kinds: ["run.event", "runs.changed", "plans.changed", "config.changed"] }, (e) => {
      setLastEvent(e);
      setHostUp(true);
      if (e.kind === "gap") {
        reloadRuns();
        setTick((t) => ({ runs: t.runs + 1, plans: t.plans + 1, config: t.config + 1 }));
        return;
      }
      if (e.kind === "plans.changed") setTick((t) => ({ ...t, plans: t.plans + 1 }));
      if (e.kind === "config.changed") setTick((t) => ({ ...t, config: t.config + 1 }));
      if (e.kind === "runs.changed" || (e.kind === "run.event" && ["started", "ended", "route"].includes(e.data?.kind))) {
        if (!pending) {
          pending = window.setTimeout(() => {
            pending = 0;
            reloadRuns();
            setTick((t) => ({ ...t, runs: t.runs + 1 }));
          }, 1500);
        }
      }
    });
    // Also every minute, for what has no event (records of runs in AFK).
    const t = setInterval(reloadRuns, 60000);
    return () => {
      stop();
      clearInterval(t);
      clearTimeout(pending);
    };
  }, [reloadRuns]);

  // Remember when the inbox was last looked at.
  useEffect(() => {
    if (path !== "/") return;
    const mark = () => {
      try {
        localStorage.setItem("afk.looked", String(Date.now()));
      } catch {
        /* private window */
      }
    };
    window.addEventListener("beforeunload", mark);
    return () => {
      mark();
      setLastLooked(Date.now());
      window.removeEventListener("beforeunload", mark);
    };
  }, [path]);

  // Ctrl K opens the palette; g i / g r / g p / g s go to a page.
  useEffect(() => {
    let g = 0;
    const on = (e: KeyboardEvent) => {
      const typing = e.target instanceof HTMLElement && (e.target.tagName === "INPUT" || e.target.tagName === "TEXTAREA" || e.target.tagName === "SELECT" || e.target.isContentEditable);
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPalette((p) => !p);
        return;
      }
      if (typing || e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.key === "g") {
        g = Date.now();
        return;
      }
      if (Date.now() - g < 1200) {
        const to = { i: "/", r: "/runs", p: "/plans", s: "/setup" }[e.key];
        if (to) {
          e.preventDefault();
          navigate(to);
        }
        g = 0;
      }
    };
    window.addEventListener("keydown", on);
    return () => window.removeEventListener("keydown", on);
  }, []);

  const shared: Shared = useMemo(
    () => ({
      session: sess,
      theme,
      host,
      runs,
      runsError,
      reloadRuns,
      tick,
      lastEvent,
      say,
      canManage: sess.control === "manage" || sess.control === "manage+start-runs",
      canStart: sess.control === "manage+start-runs",
      lastLooked,
    }),
    [sess, theme, host, runs, runsError, reloadRuns, tick, lastEvent, say, lastLooked],
  );

  const need = inboxCount(runs);
  const section = path === "/" ? "inbox" : path.split("/")[1];
  let page: ReactNode;
  let title: ReactNode = null;
  if (path === "/") page = <Inbox />;
  else if (path === "/runs") page = <Runs />;
  else if (path.startsWith("/runs/")) page = <RunDetail key={path} id={decodeURIComponent(path.slice(6))} />;
  else if (path.startsWith("/plans")) page = <Plans view={path.split("/")[2] ?? ""} />;
  else if (path.startsWith("/setup")) page = <Setup view={path.split("/")[2] ?? ""} />;
  else {
    title = "Not found";
    page = (
      <div className="main">
        <div className="empty">
          There's nothing at {path}. <Link to="/">Go to the inbox</Link>
        </div>
      </div>
    );
  }
  void title;

  const nav = [
    { to: "/", id: "inbox", label: "Inbox", icon: "inbox", badge: need },
    { to: "/runs", id: "runs", label: "Runs", icon: "runs" },
    { to: "/plans", id: "plans", label: "Plans", icon: "plans" },
    { to: "/setup", id: "setup", label: "Setup", icon: "setup" },
  ];

  return (
    <Ctx.Provider value={shared}>
      <div className="app">
        <nav className="rail" aria-label="AFK">
          {nav.map((n) => (
            <Link key={n.id} to={n.to} className={section === n.id ? "on" : ""} title={n.label + (n.badge ? `, ${n.badge} need you` : "")}>
              <Icon name={n.icon} size={19} />
              {n.badge ? <span className="badge">{n.badge}</span> : null}
            </Link>
          ))}
          <div style={{ marginTop: "auto", display: "flex", flexDirection: "column", alignItems: "center", gap: 10 }}>
            <button type="button" title={theme === "dark" ? "Light theme" : "Dark theme"} onClick={toggleTheme}>
              <Icon name={theme === "dark" ? "sun" : "moon"} size={17} />
            </button>
            <span className={"dot" + (hostUp ? " pulse" : "")} style={hostUp ? undefined : { background: "var(--bad)" }} title={hostUp ? "afk host is running" : "afk host doesn't answer"} />
          </div>
        </nav>
        <div className="content">
          {page}
          {palette && <Palette close={() => setPalette(false)} />}
          {toast && (
            <div className={"toast" + (toast.bad ? " bad" : "")} role="status">
              {toast.bad ? <Icon name="warn" size={15} /> : <Icon name="check" size={15} />}
              <span>{toast.msg}</span>
            </div>
          )}
        </div>
        <nav className="tabbar" aria-label="AFK">
          {nav.map((n) => (
            <Link key={n.id} to={n.to} className={section === n.id ? "on" : ""}>
              <Icon name={n.icon} size={20} />
              {n.label}
              {n.badge ? <span className="badge">{n.badge}</span> : null}
            </Link>
          ))}
        </nav>
      </div>
    </Ctx.Provider>
  );
}

// Bar is a page's header: Esc, where you are, the search, the host.
export function Bar({ children, right }: { children: ReactNode; right?: ReactNode }) {
  const { host } = useShared();
  const up = host?.started ? Math.max(0, (Date.now() - new Date(host.started).getTime()) / 1000) : 0;
  const upText = up >= 86400 ? `${Math.floor(up / 86400)}d` : up >= 3600 ? `${Math.floor(up / 3600)}h` : `${Math.max(1, Math.floor(up / 60))}m`;
  return (
    <header className="bar">
      <span style={{ display: "flex", margin: "-2px 2px -2px -4px" }}>
        <Esc />
      </span>
      <div style={{ display: "flex", alignItems: "baseline", gap: 10, flexWrap: "wrap", minWidth: 0 }}>{children}</div>
      {right ?? (
        <>
          <button className="search" type="button" aria-label="Search and run commands" onClick={() => window.dispatchEvent(new KeyboardEvent("keydown", { key: "k", ctrlKey: true }))}>
            <Icon name="search" size={15} />
            <span style={{ flex: 1, textAlign: "left" }}>Runs, plans, settings, commands</span>
            <Kbd>Ctrl K</Kbd>
          </button>
          <div className="muted hostline" style={{ display: "flex", alignItems: "center", gap: 8, fontSize: 12.5 }}>
            <span className="dot" style={{ background: host ? "var(--good)" : "var(--fg3)" }} />
            {host ? `host up ${upText} · this computer` : "host"}
          </div>
        </>
      )}
    </header>
  );
}
