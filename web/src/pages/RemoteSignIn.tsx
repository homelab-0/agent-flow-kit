import { useEffect, useRef, useState } from "react";
import type { Dispatch, SetStateAction } from "react";
import { APIError, call, get, post } from "../api";
import type { SigninFlow, SigninList } from "../api";
import { useShared } from "../App";
import { cliName } from "../ui";

const gone = "afk host no longer has this sign-in (did it restart?); start it again";

const done = (f: SigninFlow) => f.state === "signed_in" || f.state === "failed" || f.state === "cancelled";

// useSignin follows the sign-in afk host is running, if any: the one
// this page started, or one already going when it opened.
export function useSignin(onEnd: () => void) {
  const [flow, setFlow] = useState<SigninFlow | null>(null);
  // err is what the user did (a code refused, a start refused); pollErr
  // is the host not answering, which clears itself once it answers.
  const [err, setErr] = useState("");
  const [pollErr, setPollErr] = useState("");
  const ended = useRef(onEnd);
  ended.current = onEnd;
  const { canStart } = useShared();

  // A sign-in this page saw running has ended, whichever answer said so
  // (a poll, the code's reply, cancel): the CLIs' rows change.
  const running = useRef("");
  useEffect(() => {
    if (!flow) return;
    if (!done(flow)) running.current = flow.id;
    else if (running.current === flow.id) {
      running.current = "";
      ended.current();
    }
  }, [flow]);

  useEffect(() => {
    if (!canStart) return;
    let stop = false;
    let t = 0;
    const look = () =>
      get<SigninList>("/v1/afk/signin")
        .then((l) => {
          if (stop) return;
          setPollErr("");
          if (l.current) setFlow((f) => f ?? l.current!);
        })
        .catch((e) => {
          if (stop) return;
          setPollErr(e instanceof APIError ? e.message : "Can't reach afk host; trying again…");
          t = window.setTimeout(look, 2000);
        });
    look();
    return () => {
      stop = true;
      clearTimeout(t);
    };
  }, [canStart]);

  const id = flow && !done(flow) ? flow.id : "";
  useEffect(() => {
    if (!id) return;
    let stop = false;
    let t = 0;
    // One read at a time, each after the last: an old answer never lands
    // after a newer one.
    const next = async () => {
      try {
        const f = await get<SigninFlow>(`/v1/afk/signin/${encodeURIComponent(id)}`);
        if (stop) return;
        setFlow((cur) => (cur && cur.id !== f.id ? cur : f));
        setPollErr("");
        if (done(f)) return;
      } catch (e) {
        if (stop) return;
        if (e instanceof APIError && e.status === 404) {
          setFlow((f) => (f && f.id === id ? { ...f, state: "failed", link: undefined, code: undefined, needs_code: false, error: gone } : f));
          setPollErr("");
          return;
        }
        setPollErr(e instanceof APIError ? e.message : "Can't reach afk host; trying again…");
      }
      t = window.setTimeout(next, 1000);
    };
    t = window.setTimeout(next, 1000);
    return () => {
      stop = true;
      clearTimeout(t);
    };
  }, [id]);

  const start = async (cli: string) => {
    setErr("");
    try {
      setFlow(await post<SigninFlow>(`/v1/afk/signin/${encodeURIComponent(cli)}/start`));
    } catch (e) {
      setErr(String((e as Error).message ?? e));
      // Another sign-in, started from the TUI or a terminal: show it, so
      // it can be followed or cancelled here.
      if (e instanceof APIError && e.status === 409) {
        get<SigninList>("/v1/afk/signin")
          .then((l) => {
            if (l.current) {
              setFlow(l.current);
              setErr("");
            }
          })
          .catch(() => {});
      }
    }
  };
  return { flow, err: err || pollErr, start, setFlow, setErr, busy: !!id };
}

// SigninBox shows a sign-in afk host is running: the vendor's link, the
// device code, or a box for the code the vendor's page shows.
export function SigninBox({ flow, err, setFlow, setErr }: { flow: SigninFlow | null; err: string; setFlow: Dispatch<SetStateAction<SigninFlow | null>>; setErr: (s: string) => void }) {
  const [code, setCode] = useState("");
  const [sending, setSending] = useState(false);
  const [copied, setCopied] = useState(false);
  const fid = flow?.id ?? "";
  useEffect(() => setCode(""), [fid]);
  if (!flow && !err) return null;
  const name = flow ? cliName(flow.cli) : "";

  const send = async () => {
    if (!flow) return;
    setSending(true);
    setErr("");
    try {
      const f = await post<SigninFlow>(`/v1/afk/signin/${encodeURIComponent(flow.id)}/code`, { code });
      setFlow((cur) => (cur && cur.id === f.id ? f : cur));
      setCode("");
    } catch (e) {
      setErr(String((e as Error).message ?? e));
    } finally {
      setSending(false);
    }
  };
  const cancel = async () => {
    if (!flow) return;
    try {
      // A late answer about a sign-in that was since replaced is dropped.
      const f = await call<SigninFlow>("DELETE", `/v1/afk/signin/${encodeURIComponent(flow.id)}`);
      setFlow((cur) => (cur && cur.id === f.id ? f : cur));
    } catch (e) {
      const id = flow.id;
      if (e instanceof APIError && e.status === 404) setFlow((cur) => (cur && cur.id === id ? { ...cur, state: "failed", link: undefined, code: undefined, needs_code: false, error: gone } : cur));
      else setErr(String((e as Error).message ?? e));
    }
  };
  const copy = async (s: string) => {
    try {
      await navigator.clipboard.writeText(s);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      /* the code is on screen to type */
    }
  };

  return (
    <section className="box signin" aria-live="polite">
      <div className="boxh">
        <h2>{flow ? `Sign in ${name}` : "Sign in"}</h2>
        {flow && <span className="faint" style={{ fontSize: 12.5 }}>afk host runs {name}'s own sign-in on this machine; it writes its own login</span>}
        <span style={{ marginLeft: "auto", display: "flex", gap: 8 }}>
          {flow && !done(flow) && (
            <button className="btn sm danger" type="button" onClick={cancel}>Cancel</button>
          )}
          {(!flow || done(flow)) && (
            <button className="btn sm ghost" type="button" onClick={() => { setFlow(null); setErr(""); }}>Close</button>
          )}
        </span>
      </div>
      <div style={{ padding: "14px 16px", display: "flex", flexDirection: "column", gap: 12 }}>
        {err && <div className="err">{err}</div>}
        {flow?.state === "starting" && <div className="muted"><span className="dot pulse" /> Waiting for {name} to give its sign-in link…</div>}
        {flow?.state === "waiting" && flow.link && (
          <>
            <div>
              <div className="faint" style={{ fontSize: 12 }}>1. Open the vendor's page and sign in</div>
              <a className="mono" href={flow.link} target="_blank" rel="noopener noreferrer" style={{ wordBreak: "break-all" }}>{flow.link}</a>
            </div>
            {flow.code && (
              <div>
                <div className="faint" style={{ fontSize: 12 }}>2. The page asks for this code</div>
                <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                  <span className="cmd" style={{ fontSize: 22, letterSpacing: ".06em" }}>{flow.code}</span>
                  <button className="btn sm" type="button" onClick={() => copy(flow.code!)}>{copied ? "Copied" : "Copy"}</button>
                </div>
                <div className="faint" style={{ fontSize: 12, marginTop: 6 }}>This page moves on by itself once you've finished there.</div>
              </div>
            )}
            {flow.needs_code && (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  if (code.trim()) send();
                }}
              >
                <div className="faint" style={{ fontSize: 12 }}>2. Paste the code the page shows you</div>
                <div style={{ display: "flex", gap: 8, marginTop: 4 }}>
                  <input className="input" style={{ flex: "1 1 320px" }} value={code} onChange={(e) => setCode(e.target.value)} autoComplete="off" spellCheck={false} aria-label="The code from the vendor's page" />
                  <button className="btn pri" type="submit" disabled={sending || !code.trim()}>Give it to {name}</button>
                </div>
              </form>
            )}
            {!flow.code && !flow.needs_code && <div className="faint" style={{ fontSize: 12 }}>This page moves on by itself once you've finished there.</div>}
          </>
        )}
        {flow?.state === "waiting" && !flow.needs_code && flow.kind === "paste" && <div className="muted"><span className="dot pulse" /> {name} is checking the code…</div>}
        {flow?.state === "checking" && <div className="muted"><span className="dot pulse" /> Asking {name} whether it is signed in…</div>}
        {flow?.state === "signed_in" && (
          <div>{flow.unconfirmed ? `${name} finished its sign-in. It has no check AFK can read, so AFK can't confirm it.` : `${name} is signed in.`}</div>
        )}
        {flow?.state === "failed" && <div className="err">{flow.error || "The sign-in didn't work."}</div>}
        {flow?.state === "cancelled" && <div className="muted">The sign-in was cancelled.</div>}
      </div>
    </section>
  );
}
