import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { AlertTriangle, ArrowLeft, Bot, Brain, FolderOpen, FolderPlus, KeyRound, Loader2, Network, PackageSearch, Shield, Tag } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Svc, errText, type AddPlan } from "@/lib/api";
import { agents, openAgent, set, show, useStore } from "@/lib/store";
import { ErrorBox, Note, PickChips, Row, Section } from "./fields";
import { AuthPicker, HarnessSelect, IsolationPicker, ModelPicker, NoIsolation, harnessNeedsVM, isolationOf, needsAuth, sandboxLabel, useMachine } from "./setup";

const AUTH_LABEL: Record<string, string> = {
  "": "reuse this machine's login",
  reuse: "reuse this machine's login",
  forward: "a short-lived token from this Mac",
  login: "its own login, made once in its window",
};

// AddProject registers a folder as a project: pick it, say how its agent
// should run (isolated how, logged in how), check what detection found,
// then write it to mesh.yaml.
export function AddProject() {
  const open = useStore((s) => s.addOpen);
  const meshFile = useStore((s) => s.snap?.mesh_file ?? "mesh.yaml");
  const others = useStore((s) => agents(s).filter((a) => a.kind !== "worker").map((a) => a.address));
  const { machine, loaded, err: machineErr } = useMachine("", open);
  const [path, setPath] = useState("");
  const [name, setName] = useState("");
  const [harness, setHarness] = useState("");
  const [model, setModel] = useState("");
  const [peers, setPeers] = useState<string[]>([]);
  const [detect, setDetect] = useState(true);
  const [isolation, setIsolation] = useState("");
  const [auth, setAuth] = useState("");
  const [plan, setPlan] = useState<AddPlan | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  useEffect(() => {
    if (open) {
      setPath("");
      setName("");
      setHarness("");
      setModel("");
      setPeers([]);
      setDetect(true);
      setIsolation("");
      setAuth("");
      setPlan(null);
      setErr("");
    }
  }, [open]);

  const iso = isolationOf(machine, isolation);
  const askAuth = needsAuth(machine, harness, auth, loaded);
  const blocked = !path.trim() ? "Choose the project's folder." : askAuth ? "Choose how it logs in." : "";

  const close = () => set({ addOpen: false });
  const pick = async () => {
    try {
      const p = await Svc.PickFolder();
      if (p) setPath(p);
    } catch (e) {
      setErr(errText(e));
    }
  };
  const check = async (e?: FormEvent) => {
    e?.preventDefault();
    if (plan) return add();
    if (blocked || busy) return;
    setBusy(true);
    setErr("");
    try {
      setPlan(await Svc.PlanAdd({ path, name, harness, model, peers, detect, isolation, auth }));
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  const add = async () => {
    if (!plan || plan.already || busy) return;
    setBusy(true);
    try {
      await Svc.Add(plan.token);
      toast.success(`Added ${plan.name}: starting it`, {
        description: iso === "none" ? "It runs on this machine, as you, with no isolation." : "Its first start builds its template (about a minute).",
      });
      close();
      // Adding it here means using it: start it and show the steps.
      const name = plan.name;
      setTimeout(() => {
        show({ kind: "agent", agent: name });
        openAgent(name);
      }, 300);
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={(v) => !v && close()}>
      <DialogContent className="flex max-h-[min(860px,92vh)] flex-col gap-0 p-0 sm:max-w-2xl">
        <form onSubmit={check} className="flex min-h-0 flex-1 flex-col">
          <DialogHeader className="p-4 pb-3">
            <DialogTitle className="flex items-center gap-2">
              <FolderPlus className="size-4 text-muted-foreground" />
              {plan ? `Add ${plan.name}?` : "Add a project"}
            </DialogTitle>
            <DialogDescription>Nothing in the folder changes; the entry goes in {meshFile}.</DialogDescription>
          </DialogHeader>

          <div className="min-h-0 flex-1 overflow-y-auto px-4 pb-4">
            {!plan ? (
              <div className="space-y-6">
                <Section icon={FolderOpen} title="Project">
                  <Row group label="Folder" icon={FolderOpen} hint="A git repository is best: smolmesh checkpoints it.">
                    <div className="flex gap-2">
                      <Input value={path} onChange={(e) => setPath(e.target.value)} placeholder="~/code/myproject" className="font-mono text-xs" aria-label="Folder" autoFocus />
                      <Button type="button" variant="outline" onClick={pick}>
                        <FolderOpen /> Choose…
                      </Button>
                    </div>
                  </Row>
                  <Row label="Name" icon={Tag} hint="How other agents and the CLI address it.">
                    <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="the folder's name" />
                  </Row>
                </Section>

                <Section icon={Bot} title="Agent">
                  <Row group label="Agent" icon={Bot} hint={harnessNeedsVM(machine, harness, isolation) || undefined}>
                    <HarnessSelect machine={machine} value={harness} onChange={setHarness} />
                  </Row>
                  <Row group label="Model" icon={Brain} hint="A choice here, or type any other model ID.">
                    <ModelPicker machine={machine} harness={harness} value={model} onChange={setModel} />
                  </Row>
                  {others.length > 0 && (
                    <Row group label="Peers" icon={Network} hint="It and these may message each other, both ways. Change it later in Peers.">
                      <PickChips options={others} values={peers} onChange={setPeers} />
                    </Row>
                  )}
                  <Row
                    group
                    label="Toolchain"
                    icon={PackageSearch}
                    disabled={iso === "none" && "With no isolation it uses this machine's own tools: there's no template to give them to."}
                    hint="Look at the folder (go.mod, package.json, Cargo.toml…) and give its VM what it needs."
                  >
                    <label className="flex items-center gap-2 pt-1">
                      <Switch checked={detect} onCheckedChange={setDetect} />
                      <span className="text-sm">{detect ? "Detect it" : "Don't detect"}</span>
                    </label>
                  </Row>
                </Section>

                <Section icon={Shield} title="Isolation" hint="What contains the agent.">
                  <IsolationPicker machine={machine} value={isolation} onChange={setIsolation} loaded={loaded} />
                </Section>

                <Section icon={KeyRound} title="Login" hint="How the agent signs in to its model, whatever its isolation. An API key can be set later, in its settings." attention={askAuth}>
                  <AuthPicker machine={machine} harness={harness} value={auth} onChange={setAuth} loaded={loaded} />
                </Section>
                {machineErr && <ErrorBox text={`What this machine offers couldn't be read: ${machineErr}`} />}
              </div>
            ) : (
              <div className="space-y-4 text-sm">
                {plan.already && (
                  <Note tone="warn" icon={AlertTriangle} title="Already in the mesh">
                    This folder is already in the mesh as {plan.already}.
                  </Note>
                )}
                <dl className="grid grid-cols-[8.5rem_1fr] gap-x-4 gap-y-2">
                  <Fact label="Folder">
                    <span className="font-mono text-xs select-text">{plan.dir}</span>
                  </Fact>
                  <Fact label="Name">{plan.name}</Fact>
                  <Fact label="Isolation">
                    {sandboxLabel(machine, iso) || "automatic"}
                    {isolation === "" && <span className="text-muted-foreground"> (automatic)</span>}
                  </Fact>
                  <Fact label="Login">{AUTH_LABEL[auth] ?? auth}</Fact>
                  <Fact label="Found">{plan.found?.length ? plan.found.join(", ") : plan.skipped || "no toolchain detected"}</Fact>
                  {(plan.egress?.length ?? 0) > 0 && (
                    <Fact label="Network">
                      <span className="flex flex-wrap gap-1">
                        {plan.egress!.map((h) => (
                          <span key={h} className="rounded-md bg-muted px-1.5 py-0.5 font-mono text-xs">
                            {h}
                          </span>
                        ))}
                      </span>
                    </Fact>
                  )}
                </dl>
                {iso === "none" && <NoIsolation automatic={isolation === ""} />}
                {plan.note && <p className="text-muted-foreground select-text">{plan.note}</p>}
                {plan.yaml && (
                <div>
                  <p className="mb-1 text-xs text-muted-foreground">It adds this to {meshFile}:</p>
                  <pre className="max-h-64 overflow-auto rounded-md bg-muted/50 p-3 font-mono text-xs select-text">{plan.yaml}</pre>
                </div>
                )}
              </div>
            )}
            <ErrorBox text={err} className="mt-4" />
          </div>

          <DialogFooter className="m-0 flex-row items-center gap-2 rounded-b-xl border-t bg-muted/30 p-3 sm:justify-end">
            {plan ? (
              <>
                <Button type="button" variant="ghost" onClick={() => setPlan(null)} disabled={busy} className="mr-auto">
                  <ArrowLeft /> Back
                </Button>
                <Button type="submit" disabled={busy || !!plan.already}>
                  {busy && <Loader2 className="animate-spin" />} Add {plan.name}
                </Button>
              </>
            ) : (
              <>
                {blocked && path.trim() && (
                  <span className="mr-auto flex items-center gap-1.5 text-xs text-amber-700 dark:text-amber-200">
                    <AlertTriangle className="size-3.5" /> {blocked}
                  </span>
                )}
                <Button type="button" variant="ghost" onClick={close}>
                  Cancel
                </Button>
                <Button type="submit" disabled={busy || !!blocked}>
                  {busy && <Loader2 className="animate-spin" />} Check
                </Button>
              </>
            )}
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  );
}
