// HostSheet is one linked machine: what isolation its agents can get, and
// how they log in. When it has no Claude login of its own it asks,
// separately from isolation, whether this machine forwards short-lived
// tokens of its login there.
import { useEffect, useState } from "react";
import { AlertTriangle, CheckCircle2, CircleHelp, KeyRound, Loader2, LogIn, Send, Server, ShieldCheck } from "lucide-react";
import { toast } from "sonner";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Svc, errText, type Machine } from "@/lib/api";
import { set, useStore } from "@/lib/store";
import { cn } from "@/lib/utils";
import { CodeBox, ErrorBox, Note, Section } from "./fields";
import { loginOf } from "./setup";

export function HostSheet() {
  const host = useStore((s) => s.hostFor);
  const [m, setM] = useState<Machine | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [nonce, setNonce] = useState(0);
  const [declined, setDeclined] = useState(false); // chose to log in there
  useEffect(() => {
    if (!host) return;
    let live = true;
    setErr("");
    setM(null);
    setDeclined(false);
    Svc.Machine(host)
      .then((r) => live && setM(r))
      .catch((e) => live && setErr(errText(e)));
    return () => {
      live = false;
    };
  }, [host, nonce]);
  const close = () => set({ hostFor: "" });
  const login = m ? loginOf(m, "claude") : undefined;
  const self = login?.forward_from || "this machine";
  const ask = !!login && !login.here && !login.forwarding && !declined;

  const forward = async (on: boolean) => {
    setBusy(true);
    try {
      await Svc.ForwardLogin(host, on);
      toast.success(on ? `${self} forwards its Claude login to ${host}` : `${host} no longer gets ${self}'s login`);
      setNonce((n) => n + 1);
    } catch (e) {
      toast.error(errText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Sheet open={!!host} onOpenChange={(v) => !v && close()}>
      <SheetContent className="data-[side=right]:w-[560px] data-[side=right]:sm:max-w-[min(560px,94vw)]">
        <SheetHeader>
          <SheetTitle className="flex items-center gap-2">
            <Server className="size-4" /> {host}
            {m?.platform && <span className="rounded-md bg-muted px-1.5 py-0.5 text-xs font-normal text-muted-foreground">{m.platform}</span>}
          </SheetTitle>
          <SheetDescription>What agents on {host} get. Its own mesh.yaml sets each agent there; this is the machine's side.</SheetDescription>
        </SheetHeader>
        <div className="flex-1 space-y-6 overflow-y-auto px-4 pb-6">
          {err && <ErrorBox text={err} />}
          {!m && !err && <Loader2 className="size-4 animate-spin text-muted-foreground" />}
          {m && (
            <>
              <Section icon={ShieldCheck} title="Isolation" hint="What an agent there can run in. Each agent picks one in that machine's settings.">
                <ul className="grid gap-1.5">
                  {(m.sandboxes ?? []).map((s) => (
                    <li key={s.id} className={cn("flex items-start gap-2 rounded-lg border px-3 py-2 text-sm", !s.available && "opacity-60")}>
                      {s.available ? <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-emerald-500" /> : <CircleHelp className="mt-0.5 size-4 shrink-0 text-muted-foreground" />}
                      <span>
                        <span className="font-medium">{s.label}</span>
                        {m.default === s.id && <span className="ml-1.5 rounded bg-muted px-1 text-xs text-muted-foreground">its default</span>}
                        <span className="block text-xs text-muted-foreground">{s.available ? s.detail : `Unavailable: ${s.why}`}</span>
                      </span>
                    </li>
                  ))}
                </ul>
                {(m.sandboxes ?? [])
                  .filter((s) => !s.available && s.upgrade)
                  .map((s) => (
                    <Note key={s.id} tone="info" icon={CircleHelp} title={`To make ${s.label} available`}>
                      <p>An admin runs this once on {host}:</p>
                      <CodeBox code={s.upgrade!.command} />
                      {s.upgrade!.then && <p>Then: {s.upgrade!.then}</p>}
                      <p className="opacity-80">smolmesh never runs it for you.</p>
                    </Note>
                  ))}
              </Section>

              <Section icon={KeyRound} title="Claude login" attention={ask} hint="How agents there sign in, whatever their isolation.">
                {login?.here ? (
                  <p className="flex items-center gap-2 text-sm">
                    <CheckCircle2 className="size-4 text-emerald-500" /> {host} has its own Claude login, and agents there reuse it.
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
                        expires within hours. The agent holds only a stand-in; smolmesh's proxy there swaps the token in. Anyone with root on {host} could read it while it lasts.
                      </Choice>
                      <Choice icon={LogIn} on={!login?.forwarding && declined} title="Log in on that machine" busy={busy} onClick={() => (login?.forwarding ? forward(false).then(() => setDeclined(true)) : setDeclined(true))}>
                        Nothing leaves {self}. Each agent there shows Claude's own login the first time; log in once in its window.
                      </Choice>
                    </div>
                  </>
                )}
              </Section>
            </>
          )}
        </div>
      </SheetContent>
    </Sheet>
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
