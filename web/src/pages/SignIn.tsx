import type { SessionInfo } from "../api";
import { Esc, Kbd } from "../ui";

// SignIn is what a browser without a session sees: how to get a
// one-time link. A used or expired link lands here too.
export function SignIn({ s }: { s: SessionInfo }) {
  const why = new URLSearchParams(window.location.search).get("signin");
  return (
    <div className="si">
      <div className="sicard">
        <div style={{ display: "flex", justifyContent: "center" }}>
          <Esc awake scale={6} />
        </div>
        <h1>Open AFK from this computer</h1>
        {why === "used" && <p className="warn">That link was already used or has run out. Ask AFK for a new one.</p>}
        {(why === "locked" || s.locked) && <p className="bad">Too many links that didn't work. Sign-in is paused for a few minutes.</p>}
        <p className="muted">This page needs a one-time link from AFK. A link works once, only from this computer, and runs out after 2 minutes.</p>
        <div className="ways">
          <div className="way">
            <div className="faint" style={{ fontSize: 12 }}>In a terminal</div>
            <div className="cmd">
              <span className="faint">$</span> afk web open
            </div>
            <div className="faint" style={{ fontSize: 12 }}>opens your browser already signed in</div>
          </div>
          <div className="way">
            <div className="faint" style={{ fontSize: 12 }}>In the TUI</div>
            <div className="cmd" style={{ fontFamily: "Geist, sans-serif" }}>
              Config tab, <b style={{ fontWeight: 500 }}>Web UI</b>
            </div>
            <div className="faint" style={{ fontSize: 12 }}>
              the row "Open the web UI", then <Kbd>Enter</Kbd>
            </div>
          </div>
        </div>
        <div className="why faint">Used or old links land here too, so a link copied out of your history or a screenshot opens nothing.</div>
      </div>
      <div className="faint" style={{ display: "flex", alignItems: "center", gap: 10, fontSize: 12.5 }}>
        <span className="dot pulse" />
        afk host is running{s.machine ? ` on ${s.machine}` : ""} · web UI on <span className="mono">{s.listen}</span> · this computer only
      </div>
    </div>
  );
}
