// MacPermissions: what macOS lets Mac shells and agents without isolation
// do here, and a way to ask it properly. macOS grants Screen Recording and
// Accessibility to the app it holds responsible for a process: for those
// it's Rex Server (Rex.app), which runs their sessions, and macOS never
// asks for these two by itself, so without this they just fail. Asking
// runs the request in a Rex session, so macOS's own prompt names Rex
// Server and puts it in the list, ready to switch on.
import { useCallback, useEffect, useState } from "react";
import { Check, ExternalLink, Loader2, ShieldAlert } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Svc, errText, isMac } from "@/lib/api";
import { Note } from "./fields";
import { cn } from "@/lib/utils";

type Perms = { supported: boolean; app: string; screen_recording: boolean; accessibility: boolean; why?: string };

const PERMS = [
  { id: "screen-recording", key: "screen_recording" as const, label: "Screen Recording", what: "take screenshots and record the screen" },
  { id: "accessibility", key: "accessibility" as const, label: "Accessibility", what: "click and type in other apps" },
];

export function MacPermissions() {
  const [p, setP] = useState<Perms | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState("");
  const [asked, setAsked] = useState("");
  const check = useCallback((ask = "") => {
    setBusy(ask || "check");
    setErr("");
    return Svc.MacPermissions(ask)
      .then((r) => setP(r as Perms))
      .catch((e) => setErr(errText(e)))
      .finally(() => setBusy(""));
  }, []);
  useEffect(() => {
    if (!isMac) return;
    check();
    // Switched on in System Settings: see it when you come back.
    const again = () => check();
    window.addEventListener("focus", again);
    return () => window.removeEventListener("focus", again);
  }, [check]);
  if (!isMac) return null;
  const app = p?.app || "Rex Server";
  return (
    <div className="mt-4 border-t border-border/60 pt-3">
      <h3 className="text-sm font-medium">Mac permissions</h3>
      <p className="mt-0.5 mb-2.5 text-xs text-muted-foreground">
        For Mac shells and agents without isolation. macOS asks on behalf of “{app}”, the part of Rex.app their sessions run in, and never asks for
        these two by itself. Agents in a sandbox run Linux and don't need them.
      </p>
      {err && <p className="mb-2 text-xs text-red-300 select-text">{err}</p>}
      {p && !p.supported && <p className="text-xs text-muted-foreground">Can't tell: {p.why || "this build can't ask macOS"}.</p>}
      {!p && !err && <Loader2 className="size-4 animate-spin text-muted-foreground" />}
      {p?.supported && (
        <div className="space-y-2">
          {PERMS.map((x) => {
            const on = p[x.key];
            return (
              <div key={x.id} className="flex items-center gap-3 text-sm">
                <span className={cn("flex size-4 shrink-0 items-center justify-center rounded-full", on ? "bg-emerald-500/20 text-emerald-400" : "bg-zinc-500/20")}>
                  {on && <Check className="size-3" />}
                </span>
                <div className="min-w-0 flex-1">
                  <span>{x.label}</span>
                  <span className="ml-2 text-xs text-muted-foreground">{on ? "allowed" : "off"}: to {x.what}</span>
                </div>
                {!on && (
                  <Button size="sm" variant="outline" disabled={!!busy} onClick={() => check(x.id).then(() => setAsked(x.id))}>
                    {busy === x.id && <Loader2 className="animate-spin" />} Ask macOS
                  </Button>
                )}
                <Button size="sm" variant="ghost" title={`System Settings › Privacy & Security › ${x.label}`} onClick={() => Svc.OpenPrivacySettings(x.id).catch((e) => setErr(errText(e)))}>
                  <ExternalLink /> Settings
                </Button>
              </div>
            );
          })}
          {asked && !p[PERMS.find((x) => x.id === asked)!.key] && (
            <Note tone="info" title={`macOS is asking about ${app}`}>
              <p>
                In its prompt choose Open System Settings, and switch {app} on under {PERMS.find((x) => x.id === asked)!.label}. No prompt? It was asked
                before: use Settings here. This page checks again when you come back.
              </p>
            </Note>
          )}
          <Note tone="warn" icon={ShieldAlert}>
            <p>Once on, every Mac shell and every agent without isolation, in any Rex session, has it too.</p>
          </Note>
          <button type="button" className="text-xs text-muted-foreground hover:underline disabled:opacity-50" disabled={!!busy} onClick={() => check()}>
            {busy === "check" ? "Checking…" : "Check again"}
          </button>
        </div>
      )}
    </div>
  );
}
