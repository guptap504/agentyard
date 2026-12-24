// HostSheet is one linked machine: what isolation its agents can get, and
// how they log in. When it has no Claude login of its own it asks,
// separately from isolation, whether this machine forwards short-lived
// tokens of its login there.
import { useEffect, useState } from "react";
import { AlertTriangle, CheckCircle2, CircleHelp, Loader2, Send } from "lucide-react";
import { CredentialsIcon, IsolationIcon, LoginIcon, MachineIcon } from "@/components/icons";
import { toast } from "sonner";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Svc, errText, type Machine } from "@/lib/api";
import { set, useStore } from "@/lib/store";
import { cn } from "@/lib/utils";
import { ErrorBox, Section } from "./fields";
import { AdminSteps, loginOf } from "./setup";

export function HostSheet() {
  const host = useStore((s) => s.hostFor);
  // What the machine offers, for the host it came from: another host's
  // shows nothing until it answers, and reading the same one again (after
  // a login choice) keeps the sheet, and the choice made in it, on screen.
  const [got, setGot] = useState<{ host: string; m: Machine } | null>(null);
  const m = got?.host === host ? got.m : null;
  const [err, setErr] = useState("");
  const [nonce, setNonce] = useState(0);
  useEffect(() => {
    if (!host) return;
    let live = true;
    setErr("");
    Svc.Machine(host)
      .then((r) => live && setGot({ host, m: r }))
      .catch((e) => live && setErr(errText(e)));
    return () => {
      live = false;
    };
  }, [host, nonce]);
  const close = () => set({ hostFor: "" });

  return (
    <Sheet open={!!host} onOpenChange={(v) => !v && close()}>
      <SheetContent className="data-[side=right]:w-[560px] data-[side=right]:sm:max-w-[min(560px,94vw)]">
        <SheetHeader>
          <SheetTitle className="flex items-center gap-2">
            <MachineIcon className="size-4" /> {host}
            {m?.platform && <span className="rounded-md bg-muted px-1.5 py-0.5 text-xs font-normal text-muted-foreground">{m.platform}</span>}
          </SheetTitle>
          <SheetDescription>What agents on {host} get. Its own mesh.yaml sets each agent there; this is the machine's side.</SheetDescription>
        </SheetHeader>
        <div className="flex-1 space-y-6 overflow-y-auto px-4 pb-6">
          {err && <ErrorBox text={err} />}
          {!m && !err && <Loader2 className="size-4 animate-spin text-muted-foreground" />}
          {m && <MachineBody key={host} host={host} m={m} onForwarded={() => setNonce((n) => n + 1)} />}
        </div>
      </SheetContent>
    </Sheet>
  );
}

// MachineBody is another machine's isolation and Claude login: the sheet's
// content, and the last step of adding one.
export function MachineBody({ host, m, onForwarded }: { host: string; m: Machine; onForwarded: (on: boolean) => void }) {
  const [busy, setBusy] = useState(false);
  const [declined, setDeclined] = useState(false); // chose to log in there
  const login = loginOf(m, ""); // the default harness's
  const self = login?.forward_from || "this machine";
  const ask = !!login && !login.here && !login.forwarding && !declined;

  const forward = async (on: boolean) => {
    setBusy(true);
    try {
      await Svc.ForwardLogin(host, on);
      onForwarded(on);
    } catch (e) {
      toast.error(errText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <Section icon={IsolationIcon} title="Isolation" hint="What an agent there can run in. Each agent picks one in that machine's settings.">
        <ul className="grid gap-1.5">
          {(m.sandboxes ?? []).map((s) => (
            <li key={s.id} className={cn("flex items-start gap-2 rounded-lg border px-3 py-2 text-sm", !s.available && "opacity-60")}>
              {s.available ? <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-emerald-600 dark:text-emerald-500" /> : <CircleHelp className="mt-0.5 size-4 shrink-0 text-muted-foreground" />}
              <span>
                <span className="font-medium">{s.label}</span>
                {m.default === s.id && <span className="ml-1.5 rounded bg-muted px-1 text-xs text-muted-foreground">its default</span>}
                <span className="block text-xs text-muted-foreground select-text">{s.available ? s.detail : `Unavailable: ${s.why}.${s.upgrade ? " One admin command makes it available: see below." : ""}`}</span>
                {s.available && s.warning && <span className="mt-1 block text-xs text-amber-700 select-text dark:text-amber-300">{s.warning}</span>}
              </span>
            </li>
          ))}
        </ul>
        <AdminSteps machine={{ ...m, host }} />
      </Section>

      <Section icon={CredentialsIcon} title="Claude login" attention={ask} hint="How agents there sign in, whatever their isolation.">
        {login?.here ? (
          <p className="flex items-center gap-2 text-sm">
            <CheckCircle2 className="size-4 text-emerald-600 dark:text-emerald-500" /> {host} has its own Claude login, and agents there reuse it.
          </p>
        ) : (
          <>
            {ask && (
              <p className="flex items-center gap-1.5 text-sm font-medium text-amber-700 dark:text-amber-200">
                <AlertTriangle className="size-4" /> {host} has no Claude login of its own. How should its agents sign in?
              </p>
            )}
            <div className="grid gap-2">
              <Choice
                icon={Send}
                on={!!login?.forwarding}
                title={`Short-lived tokens from ${self}`}
                busy={busy}
                onClick={() => forward(true)}
              >
                While {self} is linked to {host}, agents there get the access token of {self}'s login, isolated or not: never the refresh token, and it
                expires within hours. The agent holds only a stand-in; agentyard's proxy there swaps the token in. Anyone with root on {host} could read it while it lasts.
              </Choice>
              <Choice icon={LoginIcon} on={!login?.forwarding && declined} title="Log in on that machine" busy={busy} onClick={() => (login?.forwarding ? forward(false).then(() => setDeclined(true)) : setDeclined(true))}>
                Nothing leaves {self}. Each agent there shows Claude's own login the first time; log in once in its window.
              </Choice>
            </div>
          </>
        )}
      </Section>
    </>
  );
}

function Choice(p: { icon: typeof Send; on: boolean; title: string; busy: boolean; onClick: () => void; children: React.ReactNode }) {
  const Icon = p.icon;
  return (
    <button
      type="button"
      disabled={p.busy}
      onClick={p.onClick}
      aria-pressed={p.on}
      className={cn(
        "flex items-start gap-2.5 rounded-lg border px-3 py-2.5 text-left text-sm transition-colors hover:bg-muted/50 disabled:opacity-60",
        p.on && "border-primary/60 bg-primary/5",
      )}
    >
      <Icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
      <span className="space-y-0.5">
        <span className="flex items-center gap-2 font-medium">
          {p.title}
          {p.on && <CheckCircle2 className="size-3.5 text-primary" />}
        </span>
        <span className="block text-xs text-muted-foreground">{p.children}</span>
      </span>
    </button>
  );
}
