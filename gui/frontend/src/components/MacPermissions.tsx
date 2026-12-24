// MacPermissions: how to let an agent without isolation record the screen
// or control other apps (computer use, screenshots) on this Mac, and
// whether it may.
//
// macOS gives these to the app responsible for a process, and a process
// answers to its starter's: every agent runs in a terminal of agentyard's
// Rex server, which answers to the app that started the daemon that
// started it (this app, or the terminal `agentyard up` ran in). The server
// outlives that daemon, so it keeps that app until agentyard down stops
// it. The grant goes to that app, never to Claude Code or Rex, and only by
// hand: macOS doesn't ask for these two on its own. The daemon asks macOS
// from inside the server, so the answer is an agent's.
import { useCallback, useEffect, useState } from "react";
import { Check, ChevronDown, Copy, ExternalLink, FolderSearch, RefreshCw, ShieldAlert, ShieldCheck, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Svc, errText, isMac } from "@/lib/api";
import { Note } from "./fields";

type Perms = {
  app: string;
  name: string;
  adHoc: boolean;
  rex: boolean;
  checked: boolean;
  accessibility: boolean;
  screenRecording: boolean;
  error: string;
};

const LISTS = [
  { id: "screen-recording", key: "screenRecording", label: "Screen Recording", what: "screenshots and recording the screen" },
  { id: "accessibility", key: "accessibility", label: "Accessibility", what: "clicking and typing in other apps" },
] as const;

// MacPermissions is a row of the machine card's facts (inside its <dl>):
// one line, and the how-to on hover.
export function MacPermissions() {
  const [p, setP] = useState<Perms | null>(null);
  const [err, setErr] = useState("");
  const [copied, setCopied] = useState(false);
  const [busy, setBusy] = useState(false);
  const load = useCallback(() => {
    setBusy(true);
    Svc.MacPermissions()
      .then((r) => {
        setP(r as Perms | null);
        setErr("");
      })
      .catch((e) => setErr(errText(e)))
      .finally(() => setBusy(false));
  }, []);
  useEffect(() => {
    if (isMac) load();
  }, [load]);
  if (!isMac || (!p && !err)) return null;
  const fail = (e: unknown) => setErr(errText(e));
  const name = p?.name || "the app";
  const off = p?.checked ? LISTS.filter((l) => !p[l.key]) : [];
  const allOn = !!p?.checked && off.length === 0;
  const summary = !p?.checked
    ? "Screen Recording and Accessibility: added by hand, for agents without isolation"
    : allOn
      ? `Screen Recording and Accessibility: on for agents without isolation (via ${name})`
      : `${off.map((l) => l.label).join(" and ")}: off for agents without isolation`;
  return (
    <div className="contents">
      <dt className="text-muted-foreground">Permissions</dt>
      <dd className="min-w-0">
        <Popover>
          <PopoverTrigger
            openOnHover
            delay={150}
            className="inline-flex items-center gap-1.5 rounded-md text-left text-sm text-muted-foreground decoration-dotted underline-offset-4 outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring"
          >
            {allOn ? <ShieldCheck className="size-3.5 shrink-0 text-emerald-600 dark:text-emerald-500" /> : <ShieldAlert className="size-3.5 shrink-0 text-amber-600 dark:text-amber-500" />}
            {summary}
            <ChevronDown className="size-3 shrink-0 opacity-60" />
          </PopoverTrigger>
          <PopoverContent align="start" className="w-[30rem] max-w-[90vw] gap-2 p-3 text-xs">
            {p?.app && p.rex ? (
              <p className="text-muted-foreground">
                For computer use or screenshots by an agent without isolation. Every agent runs in a terminal of agentyard's Rex server, and macOS judges
                them all as the app that started it: here <span className="text-foreground">{name}</span>, which started the daemon that started the
                server. The server keeps running across daemon restarts and keeps that app; to change it, run agentyard down and start agentyard from
                the app you want. macOS never asks for these two on its own, so add {name} to each list yourself. Claude Code and Rex don't need
                adding. Agents in a sandbox run Linux and can't use them.
              </p>
            ) : p?.rex ? (
              <p className="text-muted-foreground">
                agentyard's Rex server wasn't started from an app that agentyard knows of (launchd, ssh or another program started it), so macOS may have
                no app to give these to. Run agentyard down, then start agentyard from this app or with <span className="font-mono">agentyard up</span> in
                a terminal app; then add that app to each list.
              </p>
            ) : p?.app ? (
              <p className="text-muted-foreground">
                For computer use or screenshots by an agent without isolation. macOS gives these to the app that started agentyard's daemon, here{" "}
                <span className="text-foreground">{name}</span>: the daemon, Rex and every agent in it, with all they run, share its permissions. macOS
                never asks for these two on its own, so add {name} to each list yourself. Claude Code and Rex don't need adding. Agents in a sandbox run
                Linux and can't use them.
              </p>
            ) : (
              <p className="text-muted-foreground">
                agentyard's daemon wasn't started from an app (launchd or ssh started it), so macOS has no app to give these to, and agents without
                isolation can't have them. Quit the daemon and start it from this app, or with <span className="font-mono">agentyard up</span> in a
                terminal app; then add that app to each list.
              </p>
            )}
            {(err || p?.error) && <p className="text-xs text-red-700 dark:text-red-300 select-text">{err || p?.error}</p>}
            {p?.app && (
              <div className="space-y-2">
                <div className="flex items-center gap-2 text-sm text-foreground">
                  <span className="font-medium">{name}</span>
                  <span className="ml-auto flex gap-1">
                    <Button size="xs" variant="ghost" onClick={() => Svc.RevealInFinder(p.app).catch(fail)}>
                      <FolderSearch /> Show in Finder
                    </Button>
                    <Button size="xs" variant="ghost" onClick={() => navigator.clipboard.writeText(p.app).then(() => setCopied(true), fail)}>
                      <Copy /> {copied ? "Copied" : "Copy path"}
                    </Button>
                  </span>
                </div>
                <p className="font-mono text-xs break-all text-muted-foreground select-text">{p.app}</p>
                <ol className="list-decimal space-y-1.5 pl-4 text-xs text-muted-foreground">
                  {LISTS.map((l) => (
                    <li key={l.id}>
                      <button type="button" className="inline-flex items-center gap-1 text-foreground underline" onClick={() => Svc.OpenPrivacySettings(l.id).catch(fail)}>
                        <ExternalLink className="size-3" /> {l.label}
                      </button>
                      , for {l.what}: click +, choose {name} (or drag it in from Finder), and switch it on.{" "}
                      {p.checked &&
                        (p[l.key] ? (
                          <span className="inline-flex items-center gap-0.5 text-emerald-700 dark:text-emerald-400">
                            <Check className="size-3" /> on
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-0.5 text-amber-700 dark:text-amber-400">
                            <X className="size-3" /> off
                          </span>
                        ))}
                    </li>
                  ))}
                </ol>
                {p.adHoc && (
                  <Note tone="warn" icon={ShieldAlert}>
                    <p>
                      {name} isn't signed with an Apple Developer ID, so macOS takes each update for a new app: its entry stays in the list, even switched
                      on, but no longer counts. After an update, select {name} in each list, remove it with −, and add it again.
                    </p>
                  </Note>
                )}
                <div className="flex items-center gap-2">
                  <p className="text-xs text-muted-foreground">A program that's already running may need a restart to get them.</p>
                  <Button size="xs" variant="ghost" className="ml-auto" disabled={busy} onClick={load}>
                    <RefreshCw className={busy ? "animate-spin" : undefined} /> Check again
                  </Button>
                </div>
              </div>
            )}
            <Note tone="warn" icon={ShieldAlert} className="mt-1">
              <p>
                Once on, every agent without isolation, and anything else {name} runs, can see your screen or control your Mac.
              </p>
            </Note>
          </PopoverContent>
        </Popover>
      </dd>
    </div>
  );
}
