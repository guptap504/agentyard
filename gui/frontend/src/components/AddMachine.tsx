// AddMachine sets up another machine over ssh (agentyard host add): as
// your user there, never root. You pick or type the ssh host, and it
// shows each step as it runs, then what the machine offers agents and,
// when it has no Claude login, how they should sign in.
import { useEffect, useRef, useState, type FormEvent } from "react";
import { ArrowLeft, Check, CircleAlert, CircleDashed, Loader2, MinusCircle, Tag, Terminal, TriangleAlert, X } from "lucide-react";
import { AddMachineIcon, AddProjectIcon, CredentialsIcon, MachineIcon } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { Svc, errText, on, type Machine, type ProgressEvent, type SSHTarget } from "@/lib/api";
import { set, useStore } from "@/lib/store";
import { CodeBox, ErrorBox, Note, Row } from "./fields";
import { isTick, withRate } from "@/lib/download";
import { Download } from "./Download";
import { MachineBody } from "./HostSheet";

type Phase = "form" | "running" | "failed" | "done";

interface Step {
  step: string;
  status: string;
  msg: string;
  elapsed: number;
  dl?: ProgressEvent; // its download's latest tick, while it downloads
}

// nameOf turns an ssh host into a machine name: lower case letters,
// digits and dashes, at most 40.
export function nameOf(target: string): string {
  const host = target.trim().replace(/^.*@/, "").split(/[.:]/)[0];
  return host
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, "-")
    .replace(/^-+/, "")
    .slice(0, 40)
    .replace(/-+$/, "");
}

const NAME = /^[a-z0-9][a-z0-9-]{0,39}$/;

export function AddMachine() {
  const req = useStore((s) => s.machineAdd);
  const taken = useStore((s) => (s.snap?.agents ?? []).filter((a) => !a.host).map((a) => a.name));
  const [target, setTarget] = useState("");
  const [name, setName] = useState("");
  const [key, setKey] = useState("");
  const [aliases, setAliases] = useState<SSHTarget[]>([]);
  const [phase, setPhase] = useState<Phase>("form");
  const [steps, setSteps] = useState<Step[]>([]);
  const [err, setErr] = useState("");
  const [machine, setMachine] = useState<Machine | null>(null);
  const [began, setBegan] = useState(0);
  const [now, setNow] = useState(0);
  const call = useRef<{ cancel(): void } | null>(null);
  const open = req != null;
  const update = !!req?.update;

  useEffect(() => {
    if (!req) return;
    setTarget(req.target ?? "");
    setName(req.name ?? "");
    setKey("");
    setPhase("form");
    setSteps([]);
    setErr("");
    setMachine(null);
    Svc.SSHTargets()
      .then((t) => setAliases(t ?? []))
      .catch(() => setAliases([]));
    if (req.update && req.name && req.target) run(req.name, req.target, req.sshArgs ?? []);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [req]);

  useEffect(() => {
    if (phase !== "running") return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [phase]);

  const finalName = name.trim() || nameOf(target);
  const problem = !target.trim()
    ? ""
    : /\s/.test(target.trim())
      ? "An ssh host has no spaces: write user@host, or a Host from ~/.ssh/config."
      : !NAME.test(finalName) || finalName.endsWith("-")
        ? "The name is lowercase letters, digits and dashes, at most 40."
        : finalName === "local"
          ? "local means this computer: give it another name."
          : !update && taken.includes(finalName)
            ? `${finalName} is already an agent's name here: give the machine another.`
            : "";

  function run(n: string, t: string, args: string[]) {
    setPhase("running");
    setSteps([]);
    setErr("");
    setBegan(Date.now());
    setNow(Date.now());
    const off = on<ProgressEvent>("host-progress", (e) => {
      if (e.agent !== n) return;
      const ev = withRate(e);
      setSteps((prev) => {
        const next = [...prev];
        const i = next.findIndex((s) => s.step === e.step);
        const s: Step = isTick(ev)
          ? { ...(i < 0 ? { step: e.step, status: "start", msg: e.msg, elapsed: 0 } : next[i]), dl: ev }
          : { step: e.step, status: e.status, msg: e.msg, elapsed: e.elapsed_ms };
        if (i < 0) next.push(s);
        else next[i] = s;
        return next;
      });
    });
    const p = Svc.AddHost(n, t, args);
    call.current = p;
    p.then((m) => {
      setMachine(m);
      setPhase("done");
    })
      .catch((e) => {
        setErr(/cancel/i.test(errText(e)) ? "Stopped. Run it again to carry on: steps already done are skipped." : errText(e));
        setPhase("failed");
      })
      .finally(() => {
        off();
        call.current = null;
      });
  }

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!target.trim() || problem) return;
    run(finalName, target.trim(), key.trim() ? ["-i", key.trim()] : (req?.sshArgs ?? []));
  };
  const close = () => {
    call.current?.cancel();
    set({ machineAdd: null });
  };
  const pick = (a: SSHTarget) => {
    setTarget(a.alias);
    if (!name || name === nameOf(target)) setName("");
  };
  const where = target.trim() || "the machine";

  return (
    <Dialog open={open} onOpenChange={(v) => !v && phase !== "running" && close()}>
      <DialogContent className="flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-2xl" showCloseButton={phase !== "running"}>
        <form onSubmit={submit} className="flex min-h-0 flex-1 flex-col">
          <DialogHeader className="p-4 pb-3">
            <DialogTitle className="flex items-center gap-2">
              <MachineIcon className="size-4" /> {phase === "done" ? `${finalName} is ${update ? "up to date" : "set up"}` : update ? `Updating ${req?.name}` : phase === "form" ? "Add a machine" : `Setting up ${finalName}`}
            </DialogTitle>
            <DialogDescription>
              {update
                ? `Copies this build of agentyard to ${req?.name} again and re-runs its setup. Its agents and settings stay.`
                : "Another computer for agents, over ssh: a dev box, a cloud VM, a server. Set up as your user there, never as root, like VS Code Remote-SSH."}
            </DialogDescription>
          </DialogHeader>

          <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-4 pb-4">
            {phase === "form" && (
              <>
                <Row label="SSH host" icon={Terminal} hint="Your ~/.ssh/config and ssh agent apply. It has to log in without a password prompt.">
                  <Input value={target} onChange={(e) => setTarget(e.target.value)} placeholder="devbox, or me@devbox.example.com" autoFocus className="font-mono" aria-label="SSH host" spellCheck={false} autoCapitalize="off" />
                  {aliases.length > 0 && (
                    <div className="flex flex-wrap gap-1.5 pt-1">
                      {aliases.map((a) => {
                        const added = !!a.host;
                        const detail = [a.user && a.user + "@", a.hostname || "", a.port && ":" + a.port].join("");
                        return (
                          <button
                            key={a.alias}
                            type="button"
                            disabled={added}
                            onClick={() => pick(a)}
                            title={added ? `Already added, as ${a.host}` : detail ? `${a.alias}: ${detail}` : a.alias}
                            aria-pressed={target === a.alias}
                            className={cn(
                              "flex items-center gap-1.5 rounded-md border px-2 py-1 text-left text-xs transition-colors hover:bg-muted/60 disabled:cursor-default disabled:opacity-50 disabled:hover:bg-transparent",
                              target === a.alias && "border-sky-500/60 bg-sky-500/10",
                            )}
                          >
                            <MachineIcon className="size-3 shrink-0 text-muted-foreground" />
                            <span className="font-mono font-medium">{a.alias}</span>
                            {added ? <span className="text-muted-foreground">added</span> : detail && <span className="max-w-40 truncate text-muted-foreground">{detail}</span>}
                          </button>
                        );
                      })}
                    </div>
                  )}
                  {aliases.length > 0 && <span className="text-[11px] text-muted-foreground/70">From ~/.ssh/config.</span>}
                </Row>
                <Row label="Name" icon={Tag} hint={`How this app and agents address it: an agent there is name@${finalName || "machine"}.`}>
                  <Input value={name} onChange={(e) => setName(e.target.value)} placeholder={nameOf(target) || "devbox"} aria-label="Name" spellCheck={false} autoCapitalize="off" disabled={update} />
                </Row>
                <Row label="Key file" icon={CredentialsIcon} hint="Only if ssh doesn't find the key by itself (it adds -i).">
                  <Input value={key} onChange={(e) => setKey(e.target.value)} placeholder="optional: ~/.ssh/id_ed25519" className="font-mono" aria-label="Key file" spellCheck={false} />
                </Row>
                {problem && <p className="text-xs text-amber-700 dark:text-amber-200">{problem}</p>}
                <Note tone="info" title="What it does there, as you">
                  <ul className="list-disc space-y-0.5 pl-4">
                    <li>Copies agentyard for that machine's OS and CPU to ~/.agentyard/bin.</li>
                    <li>Sets up isolation (a microVM, else gVisor) and Rex under your home: a few minutes the first time.</li>
                    <li>Adds each machine to the other's mesh.yaml, so they link over ssh. Nothing listens on a port.</li>
                    <li>If isolation there needs an admin (the kvm group, say), it shows the command and runs nothing.</li>
                  </ul>
                </Note>
              </>
            )}

            {phase !== "form" && (
              <ol className="space-y-1.5" aria-label="Steps">
                {steps.length === 0 && phase === "running" && (
                  <li className="flex items-center gap-2 text-sm text-muted-foreground">
                    <Loader2 className="size-4 animate-spin" /> Connecting to {where}…
                  </li>
                )}
                {steps.map((s) => (
                  <li key={s.step} className="text-sm">
                    <div className="flex items-start gap-2">
                      <StepIcon status={s.status} live={phase === "running"} />
                      <span className={cn("min-w-0 flex-1 select-text", s.status === "fail" && "text-red-700 dark:text-red-300")}>{s.msg}</span>
                      {s.elapsed > 900 && <span className="shrink-0 text-xs text-muted-foreground tabular-nums">{fmtMs(s.elapsed)}</span>}
                    </div>
                    {s.dl && phase === "running" && <Download e={s.dl} className="mt-1 pl-6" />}
                  </li>
                ))}
                {phase === "running" && began > 0 && <li className="pt-1 text-xs text-muted-foreground tabular-nums">{fmtMs(now - began)} so far</li>}
              </ol>
            )}

            {phase === "failed" && (
              <>
                <ErrorBox text={err} />
                {/ssh/i.test(err) && /permission denied|password|publickey|host key|could not resolve|timed out|connection refused/i.test(err) && (
                  <Note tone="info" title="Check ssh first">
                    <p>In a terminal, this should print the machine's name without asking for anything:</p>
                    <CodeBox code={`ssh -o BatchMode=yes ${key.trim() ? `-i ${key.trim()} ` : ""}${where} uname -n`} />
                  </Note>
                )}
              </>
            )}

            {phase === "done" && machine && (
              <div className="space-y-6 border-t pt-4">
                <p className="flex items-center gap-2 text-sm font-medium">
                  <Check className="size-4 text-emerald-600 dark:text-emerald-500" /> {finalName} is set up ({machine.platform}), and this computer links to it.
                </p>
                <MachineBody
                  host={finalName}
                  m={machine}
                  onForwarded={(on) =>
                    setMachine((m) => (m ? { ...m, logins: (m.logins ?? []).map((l) => (l.harness === m.default_harness ? { ...l, forwarding: on } : l)) } : m))
                  }
                />
                {!update && (
                  <Button type="button" variant="outline" onClick={() => set({ machineAdd: null, addOpen: true, addHost: finalName })}>
                    <AddProjectIcon /> Add a project on {finalName}
                  </Button>
                )}
              </div>
            )}
          </div>

          <DialogFooter className="m-0 flex-row items-center gap-2 rounded-b-xl border-t bg-muted/30 p-3 sm:justify-end">
            {phase === "form" && (
              <>
                <Button type="button" variant="ghost" onClick={close}>
                  Cancel
                </Button>
                <Button type="submit" disabled={!target.trim() || !!problem}>
                  <AddMachineIcon /> Set it up
                </Button>
              </>
            )}
            {phase === "running" && (
              <Button type="button" variant="outline" onClick={() => call.current?.cancel()}>
                <X /> Stop
              </Button>
            )}
            {phase === "failed" && (
              <>
                {!update && (
                  <Button type="button" variant="ghost" className="mr-auto" onClick={() => setPhase("form")}>
                    <ArrowLeft /> Back
                  </Button>
                )}
                <Button type="button" variant="ghost" onClick={close}>
                  Close
                </Button>
                <Button type="button" onClick={() => run(finalName, target.trim(), key.trim() ? ["-i", key.trim()] : (req?.sshArgs ?? []))}>
                  Try again
                </Button>
              </>
            )}
            {phase === "done" && <Button onClick={close}>Done</Button>}
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function StepIcon({ status, live }: { status: string; live: boolean }) {
  const c = "mt-0.5 size-4 shrink-0";
  switch (status) {
    case "start":
      return live ? <Loader2 className={cn(c, "animate-spin text-sky-600 dark:text-sky-500")} /> : <CircleDashed className={cn(c, "text-muted-foreground")} />;
    case "ok":
      return <Check className={cn(c, "text-emerald-600 dark:text-emerald-500")} />;
    case "fail":
      return <CircleAlert className={cn(c, "text-red-600 dark:text-red-500")} />;
    case "warn":
      return <TriangleAlert className={cn(c, "text-amber-600 dark:text-amber-500")} />;
    case "skip":
      return <MinusCircle className={cn(c, "text-muted-foreground")} />;
    default:
      return <CircleDashed className={cn(c, "text-muted-foreground")} />;
  }
}

function fmtMs(ms: number) {
  const s = Math.round(ms / 1000);
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`;
}
