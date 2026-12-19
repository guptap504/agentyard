import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { AlertTriangle, ArrowLeft, Boxes, FolderOpen, FolderPlus, Loader2, Network, PackageSearch, Tag } from "lucide-react";
import { ToolchainPicker, toolchainNames } from "./Toolchains";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Svc, errText, type AddPlan, type Settings } from "@/lib/api";
import { agents, openAgent, set, show, useStore } from "@/lib/store";
import { ErrorBox, Note, OptionSelect, PickChips, Row, Section } from "./fields";
import { NoIsolation, isolationOf, keyRefProblem, needsAuth, sandboxLabel, useMachine } from "./setup";
import { PYTHON, PYTHON_AUTO, SettingsTabs } from "./SettingsTabs";

const AUTH_LABEL: Record<string, string> = {
  "": "reuse this machine's login",
  reuse: "reuse this machine's login",
  forward: "a short-lived token from this Mac",
  login: "its own login, made once in its window",
  api_key: "an API key",
};

const blank = (): Settings =>
  ({
    harness: "",
    model: "",
    description: "",
    lifecycle: "",
    inbound: "",
    idle_timeout: "",
    approval: "",
    cpus: "",
    memory: "",
    egress: [],
    init: [],
    remote: false,
    reads: [],
    ports: [],
    instructions: "",
    permissions: "",
    allow: [],
    mcp: [],
    isolation: "",
    auth: "",
    api_key: "",
    layers: [],
    python: "",
    toolchains: null, // the dialog's own picker, above the tabs
  }) as Settings;

// extras are the settings the add plan doesn't carry, as labels: they're
// saved onto the new entry once it's written.
function extras(st: Settings, init: string): string[] {
  const out: string[] = [];
  const s = (k: keyof Settings, label: string) => st[k] && out.push(label);
  const l = (v: unknown[] | null | undefined, label: string) => v?.length && out.push(`${label} (${v.length})`);
  s("description", "description");
  s("instructions", "instructions");
  s("lifecycle", "lifecycle");
  s("idle_timeout", "idle timeout");
  s("inbound", "new tasks");
  s("approval", "approval");
  if (st.auth === "api_key") out.push("API key");
  l(st.egress, "network hosts");
  l(st.reads, "reads");
  l(st.ports, "ports");
  s("permissions", "permissions");
  l(st.allow, "allowed tools");
  l(st.mcp, "MCP servers");
  s("cpus", "CPUs");
  s("memory", "memory");
  if (init.trim()) out.push("setup steps");
  return out;
}

const union = <T,>(a: T[] | null | undefined, b: T[] | null | undefined, key: (t: T) => string = String) => {
  const seen = new Set((a ?? []).map(key));
  return [...(a ?? []), ...(b ?? []).filter((x) => !seen.has(key(x)))];
};

// merged is the written entry with the form's other settings on top:
// lists join what detection found, so its setup and hosts stay.
function merged(cur: Settings, st: Settings, init: string): Settings {
  const pick = (k: keyof Settings) => ((st[k] as string) || (cur[k] as string)) as never;
  const steps = init.split("\n").map((l) => l.trim()).filter(Boolean);
  return {
    ...cur,
    description: pick("description"),
    instructions: pick("instructions"),
    lifecycle: pick("lifecycle"),
    idle_timeout: pick("idle_timeout"),
    inbound: pick("inbound"),
    approval: pick("approval"),
    permissions: pick("permissions"),
    cpus: pick("cpus"),
    memory: pick("memory"),
    auth: st.auth === "api_key" ? "api_key" : cur.auth,
    api_key: st.auth === "api_key" ? st.api_key.trim() : cur.api_key,
    egress: union(cur.egress, st.egress),
    reads: union(cur.reads, st.reads),
    ports: union(cur.ports, st.ports),
    allow: union(cur.allow, st.allow),
    mcp: union(cur.mcp, st.mcp, (m) => m.name),
    init: union(cur.init, steps),
  } as Settings;
}

// AddProject registers a folder as a project: pick it, set its agent up
// with every setting its settings sheet has, check what detection found,
// then write it to mesh.yaml and start it.
export function AddProject() {
  const open = useStore((s) => s.addOpen);
  const meshFile = useStore((s) => s.snap?.mesh_file ?? "mesh.yaml");
  const others = useStore((s) => agents(s).filter((a) => a.kind !== "worker").map((a) => a.address));
  const local = useStore((s) => agents(s).filter((a) => a.kind === "project" && !a.host).map((a) => a.name));
  const { machine, loaded, err: machineErr } = useMachine("", open);
  const [path, setPath] = useState("");
  const [name, setName] = useState("");
  const [peers, setPeers] = useState<string[]>([]);
  // The toolchains it gets: the folder's to start with, until you change them.
  const [tools, setTools] = useState<string[]>([]);
  const [touched, setTouched] = useState(false);
  const [found, setFound] = useState<Record<string, string>>({});
  const [python, setPython] = useState("");
  const [st, setSt] = useState<Settings>(blank);
  const [init, setInit] = useState("");
  const [tab, setTab] = useState("agent");
  const [plan, setPlan] = useState<AddPlan | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  useEffect(() => {
    if (open) {
      setPath("");
      setName("");
      setPeers([]);
      setTools([]);
      setTouched(false);
      setFound({});
      setPython("");
      setSt(blank());
      setInit("");
      setTab("agent");
      setPlan(null);
      setErr("");
    }
  }, [open]);

  // What the folder's files call for, to tick those boxes to start with.
  useEffect(() => {
    if (!open || !path.trim()) {
      setFound({});
      return;
    }
    let live = true;
    const t = setTimeout(async () => {
      try {
        const f = await Svc.Toolchains(path);
        if (!live) return;
        const m = Object.fromEntries((f ?? []).map((x) => [x.key, x.from]));
        setFound(m);
        if (!touched) setTools(Object.keys(m));
      } catch {
        /* not a folder yet */
      }
    }, 250);
    return () => {
      live = false;
      clearTimeout(t);
    };
  }, [open, path, touched]);
  const chooseTools = (v: string[]) => {
    setTouched(true);
    setTools(v);
  };

  const up =
    <K extends keyof Settings>(k: K) =>
    (v: Settings[K]) =>
      setSt((s) => ({ ...s, [k]: v }));
  const iso = isolationOf(machine, st.isolation);
  const vmLess = iso === "none";
  const askAuth = needsAuth(machine, st.harness, st.auth, loaded);
  const keyBad = st.auth === "api_key" ? keyRefProblem(st.api_key) : "";
  const blocked = !path.trim() ? "Choose the project's folder." : askAuth ? "Choose how it logs in." : keyBad ? "Say where its API key is kept." : "";
  const more = extras(st, init);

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
    if (busy) return;
    if (blocked) {
      setTab(path.trim() ? "isolation" : "agent");
      return;
    }
    setBusy(true);
    setErr("");
    try {
      // An API key is saved with the rest, once the entry is written.
      const auth = st.auth === "api_key" ? "" : st.auth;
      const py = tools.includes("python") ? python : "";
      setPlan(await Svc.PlanAdd({ path, name, harness: st.harness, model: st.model, peers, detect: true, isolation: st.isolation, auth, python: py, toolchains: tools }));
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  const add = async () => {
    if (!plan || plan.already || busy) return;
    setBusy(true);
    const n = plan.name;
    try {
      await Svc.Add(plan.token);
    } catch (e) {
      setErr(errText(e));
      setBusy(false);
      return;
    }
    try {
      if (more.length) await Svc.SaveSettings(n, merged(await Svc.GetSettings(n), st, init));
    } catch (e) {
      // It's in the mesh: say what didn't stick, and where to fix it.
      toast.error(`Added ${n}, but its other settings weren't saved`, { description: errText(e) + " Set them in its settings.", duration: 20000 });
      setBusy(false);
      close();
      show({ kind: "agent", agent: n });
      return;
    }
    setBusy(false);
    toast.success(`Added ${n}: starting it`, {
      description: vmLess ? "It runs on this machine, as you, with no isolation." : "Its first start builds its template (about a minute).",
    });
    close();
    // Adding it here means using it: start it and show the steps.
    setTimeout(() => {
      show({ kind: "agent", agent: n });
      openAgent(n);
    }, 300);
  };

  const project = (
    <>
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
        {others.length > 0 && (
          <Row group label="Peers" icon={Network} hint="It and these may message each other, both ways. Change it later in Peers.">
            <PickChips options={others} values={peers} onChange={setPeers} />
          </Row>
        )}
        <Row
          group
          label="Toolchains"
          icon={PackageSearch}
          disabled={vmLess && "With no isolation it uses this machine's own tools: there's no template to give them to."}
          hint="What its sandbox gets, on top of git, curl, make and a C compiler. Ticked to start with: what the folder's files call for. Each is shared between agents and filled once."
        >
          <ToolchainPicker value={tools} onChange={chooseTools} found={found} disabled={!!vmLess} />
        </Row>
        {tools.includes("python") && !vmLess && (
          <Row group label="Python" icon={Boxes} hint="Where its Python comes from. Each is a shared tool layer.">
            <OptionSelect value={python} onChange={setPython} options={[PYTHON_AUTO, ...PYTHON]} label="Python environment" />
          </Row>
        )}
      </Section>
    </>
  );

  return (
    <Dialog open={open} onOpenChange={(v) => !v && close()}>
      <DialogContent className="flex max-h-[min(900px,92vh)] flex-col gap-0 p-0 sm:max-w-3xl">
        <form onSubmit={check} className="flex min-h-0 flex-1 flex-col">
          <DialogHeader className="p-4 pb-3">
            <DialogTitle className="flex items-center gap-2">
              <FolderPlus className="size-4 text-muted-foreground" />
              {plan ? `Add ${plan.name}?` : "Add a project"}
            </DialogTitle>
            <DialogDescription>
              Nothing in the folder changes; the entry goes in {meshFile}. "Default" leaves a key unset, so the project's .smolmesh.yaml or your mesh defaults apply.
            </DialogDescription>
          </DialogHeader>

          <div className="min-h-0 flex-1 overflow-y-auto px-4 pb-4">
            {!plan ? (
              <SettingsTabs
                st={st}
                up={up}
                init={init}
                setInit={setInit}
                machine={machine}
                loaded={loaded}
                machineErr={machineErr}
                others={local}
                tab={tab}
                setTab={setTab}
                vmLess={vmLess}
                contained={iso === "devcontainer" || iso === "gvisor"}
                gvisor={iso === "gvisor"}
                askAuth={askAuth}
                attention={askAuth || !!keyBad}
                lead={project}
              />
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
                    {st.isolation === "" && <span className="text-muted-foreground"> (automatic)</span>}
                  </Fact>
                  <Fact label="Login">{AUTH_LABEL[st.auth] ?? st.auth}</Fact>
                  <Fact label="Toolchains">
                    {vmLess ? "this machine's own (no isolation)" : plan.found?.length ? plan.found.join(", ") : plan.skipped || toolchainNames(tools)}
                  </Fact>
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
                  {more.length > 0 && <Fact label="Also">{more.join(", ")}</Fact>}
                </dl>
                {vmLess && <NoIsolation automatic={st.isolation === ""} />}
                {plan.note && <p className="text-muted-foreground select-text">{plan.note}</p>}
                {plan.yaml && (
                  <div>
                    <p className="mb-1 text-xs text-muted-foreground">
                      It adds this to {meshFile}
                      {more.length > 0 && ", then the settings under Also"}:
                    </p>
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
                  {busy && <Loader2 className="animate-spin" />} Add and start {plan.name}
                </Button>
              </>
            ) : (
              <>
                {blocked && path.trim() && (
                  <button type="button" className="mr-auto flex items-center gap-1.5 text-xs text-amber-700 hover:underline dark:text-amber-200" onClick={() => setTab("isolation")}>
                    <AlertTriangle className="size-3.5" /> {blocked}
                  </button>
                )}
                <Button type="button" variant="ghost" onClick={close}>
                  Cancel
                </Button>
                <Button type="submit" disabled={busy || !path.trim()}>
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
