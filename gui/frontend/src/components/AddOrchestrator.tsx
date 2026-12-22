// AddOrchestrator makes an orchestrator: an agent with no project of its
// own that plans across the projects it coordinates, sends them tasks and
// manages them (and agentyard) for you. Pick its projects, its agent and
// model and its sandbox; it's written to mesh.yaml and started.
import { useEffect, useState, type FormEvent } from "react";
import { AlertTriangle, Brain, Check, FileText, Loader2, ShieldCheck, Tag } from "lucide-react";
import { HarnessIcon, IsolationIcon, LeadIcon, MachineIcon, ThisComputerIcon } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Svc, errText } from "@/lib/api";
import { agents, openAgent, set, show, useStore } from "@/lib/store";
import { cn } from "@/lib/utils";
import { ErrorBox, Note, Row, Section } from "./fields";
import { HarnessSelect, IsolationPicker, ModelPicker, isolationOf, useMachine } from "./setup";

const NAME = /^[a-z0-9][a-z0-9-]{0,39}$/;

export function AddOrchestrator() {
  const open = useStore((s) => s.orchOpen);
  const all = useStore((s) => agents(s));
  const hostNames = useStore((s) => (s.snap?.links ?? []).map((l) => l.host));
  const meshFile = useStore((s) => s.snap?.mesh_file ?? "mesh.yaml");
  const projects = all.filter((a) => a.kind === "project");
  const taken = new Set([...all.map((a) => a.name), ...hostNames]);
  const { machine, loaded, reload: reloadMachine } = useMachine("", open);
  const [name, setName] = useState("lead");
  const [description, setDescription] = useState("");
  const [coords, setCoords] = useState<string[]>([]);
  const [harness, setHarness] = useState("");
  const [model, setModel] = useState("");
  const [isolation, setIsolation] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  useEffect(() => {
    if (!open) return;
    // A fresh form each time: a name that's free, and every project of
    // this machine to start with.
    let n = "lead";
    for (let i = 2; taken.has(n); i++) n = `lead-${i}`;
    setName(n);
    setDescription("");
    setCoords(projects.filter((p) => !p.host).map((p) => p.address));
    setHarness("");
    setModel("");
    setIsolation("");
    setErr("");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  // An orchestrator manages agentyard for you, so it never runs unisolated.
  const sandboxed = { ...machine, sandboxes: (machine.sandboxes ?? []).filter((s) => s.id !== "none") };
  const noSandbox = loaded && isolationOf(machine, isolation) === "none" && !sandboxed.sandboxes.some((s) => s.available);
  const nameProblem = !name ? "Give it a name." : !NAME.test(name) ? "Lowercase letters, digits and dashes, up to 40." : taken.has(name) ? `${name} is taken: pick another.` : "";
  const blocked = nameProblem || (coords.length === 0 ? "Pick at least one project for it." : "") || (noSandbox ? "This computer has no sandbox for it yet." : "");

  const close = () => set({ orchOpen: false });
  const add = async (e?: FormEvent) => {
    e?.preventDefault();
    if (busy || blocked) return;
    setBusy(true);
    setErr("");
    try {
      await Svc.AddOrchestrator({ name, description, coordinates: coords, harness, model, isolation });
    } catch (e) {
      setErr(errText(e));
      setBusy(false);
      return;
    }
    setBusy(false);
    close(); // its page shows the start, step by step
    setTimeout(() => {
      show({ kind: "agent", agent: name });
      openAgent(name);
    }, 300);
  };
  const toggle = (addr: string) => setCoords((c) => (c.includes(addr) ? c.filter((x) => x !== addr) : [...c, addr]));

  return (
    <Dialog open={open} onOpenChange={(v) => !v && close()}>
      <DialogContent className="flex max-h-[min(900px,92vh)] flex-col gap-0 p-0 sm:max-w-3xl">
        <form onSubmit={add} className="flex min-h-0 flex-1 flex-col">
          <DialogHeader className="p-4 pb-3">
            <DialogTitle className="flex items-center gap-2">
              <LeadIcon className="size-4 text-muted-foreground" />
              Add an orchestrator
            </DialogTitle>
            <DialogDescription>
              An agent with no project of its own: it asks the agents it coordinates about their projects, plans across them and sends each its part. It also manages
              agentyard for you. It goes in {meshFile}.
            </DialogDescription>
          </DialogHeader>

          <div className="min-h-0 flex-1 space-y-6 overflow-y-auto px-4 pb-4">
            <Section icon={LeadIcon} title="Its projects" hint="It asks their agents about their code, sends them tasks, and may start, stop and restart them, on this computer or another. It gets no copy of their folders, so it can coordinate any number. Change them later in Peers.">
              {projects.length === 0 ? (
                <p className="text-sm text-muted-foreground">Add a project first: an orchestrator coordinates projects.</p>
              ) : (
                <div className="grid grid-cols-2 gap-2" role="group" aria-label="Its projects">
                  {projects.map((p) => {
                    const on = coords.includes(p.address);
                    const Icon = p.host ? MachineIcon : ThisComputerIcon;
                    return (
                      <button
                        key={p.address}
                        type="button"
                        role="checkbox"
                        aria-checked={on}
                        onClick={() => toggle(p.address)}
                        className={cn(
                          "flex items-start gap-2 rounded-md border p-2.5 text-left transition-colors hover:bg-muted/60",
                          on ? "border-sky-500/60 bg-sky-500/10" : "border-border",
                        )}
                      >
                        <span className={cn("mt-0.5 flex size-4 shrink-0 items-center justify-center rounded border", on ? "border-sky-500 bg-sky-500 text-white" : "border-muted-foreground/50")}>
                          {on && <Check className="size-3" />}
                        </span>
                        <span className="min-w-0">
                          <span className="flex items-center gap-1.5 text-sm font-medium">
                            {p.name}
                            <span className="flex items-center gap-1 text-xs font-normal text-muted-foreground">
                              <Icon className="size-3" />
                              {p.host || "here"}
                            </span>
                          </span>
                          {p.description && <span className="line-clamp-2 text-xs text-muted-foreground">{p.description}</span>}
                        </span>
                      </button>
                    );
                  })}
                </div>
              )}
            </Section>

            <Section icon={HarnessIcon} title="Who it is">
              <Row label="Name" icon={Tag} hint={nameProblem ? <span className="text-red-700 dark:text-red-300">{nameProblem}</span> : "How you, the CLI and its window name it."}>
                <Input value={name} onChange={(e) => setName(e.target.value.toLowerCase())} aria-invalid={!!nameProblem} autoFocus />
              </Row>
              <Row label="Description" icon={FileText} hint="What it's for, in a line. Optional.">
                <Input value={description} onChange={(e) => setDescription(e.target.value)} placeholder="e.g. Plans releases across the web app and its API" />
              </Row>
              <Row label="Agent" icon={HarnessIcon}>
                <HarnessSelect machine={machine} value={harness} onChange={setHarness} />
              </Row>
              <Row group label="Model" icon={Brain} hint="Planning across projects goes well with a strong model.">
                <ModelPicker host="" machine={machine} harness={harness} value={model} onChange={setModel} />
              </Row>
            </Section>

            <Section icon={IsolationIcon} title="Isolation" hint="It runs in a sandbox of its own, always: it can change agentyard for you, so never unisolated.">
              <IsolationPicker machine={sandboxed} value={isolation} onChange={setIsolation} loaded={loaded} folder="no project folders (it asks their agents)" onChecked={reloadMachine} harness={harness} />
              {noSandbox && (
                <Note tone="warn" icon={AlertTriangle} title="No sandbox on this computer yet">
                  <p>An orchestrator needs a microVM, gVisor or a dev container. The steps above set one up.</p>
                </Note>
              )}
            </Section>

            <Section icon={ShieldCheck} title="What it may do">
              <ul className="list-disc space-y-1 pl-5 text-sm text-muted-foreground">
                <li>Send its projects tasks, and start, stop and restart their agents, even ones you stopped.</li>
                <li>Add and remove projects, change their settings, link agents, and pause or resume delivery.</li>
                <li>
                  Ask first, in Messages: deleting an agent's VM and history, a restart that replaces a VM, and anything with no isolation. You approve or deny
                  each.
                </li>
                <li>Never: manage itself, your machines, the daemon, or anyone's login.</li>
              </ul>
              <p className="pt-2 text-xs text-muted-foreground">Everything it does is in Activity, under its name, with its reason.</p>
            </Section>
          </div>

          {err && (
            <div className="max-h-40 shrink-0 overflow-y-auto border-t px-4 py-3">
              <ErrorBox text={err} />
            </div>
          )}
          <DialogFooter className="m-0 flex-row items-center gap-2 rounded-b-xl border-t bg-muted/30 p-3 sm:justify-end">
            {blocked && <span className="mr-auto flex items-center gap-1.5 text-xs text-amber-700 dark:text-amber-200"><AlertTriangle className="size-3.5" /> {blocked}</span>}
            <Button type="button" variant="ghost" onClick={close}>
              Cancel
            </Button>
            <Button type="submit" disabled={busy || !!blocked}>
              {busy && <Loader2 className="animate-spin" />} Add and start {name || "it"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
