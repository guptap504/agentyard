import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { AlertTriangle, ArrowLeft, Boxes, FolderOpen, Loader2, PackageSearch, Tag } from "lucide-react";
import { AddProjectIcon, MachineIcon, PeersIcon, ThisComputerIcon } from "@/components/icons";
import { FolderBrowser } from "./FolderBrowser";
import { cn } from "@/lib/utils";
import { ToolchainPicker, toolchainNames } from "./Toolchains";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Svc, errText, type AddPlan, type Settings } from "@/lib/api";
import { agents, openAgent, set, show, useStore } from "@/lib/store";
import { ErrorBox, OptionSelect, PickChips, Row, Section } from "./fields";
import { NoIsolation, isolationOf, keyRefProblem, needsAuth, sandboxLabel, useMachine } from "./setup";
import { PYTHON, PYTHON_AUTO, SettingsTabs } from "./SettingsTabs";

const NAME = /^[a-z0-9][a-z0-9-]{0,39}$/;

// sanitizeName is config.SanitizeName: a folder's name as an agent's
// (lowercase; anything else becomes one dash; at most 40 characters).
export function sanitizeName(s: string): string {
  let out = "";
  let dash = false;
  for (const r of s.toLowerCase()) {
    if ((r >= "a" && r <= "z") || (r >= "0" && r <= "9")) {
      out += r;
      dash = false;
    } else if (!dash && out.length > 0) {
      out += "-";
      dash = true;
    }
  }
  out = out.replace(/-$/, "");
  if (out.length > 40) out = out.slice(0, 40).replace(/-$/, "");
  return out;
}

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
    host: "",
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
  const startOn = useStore((s) => s.addHost);
  const links = useStore((s) => (s.snap?.links ?? []).filter((l) => l.dials));
  // A computer that runs no agents (a Windows PC) adds on its machines only.
  const noAgentsHere = useStore((s) => s.snap?.no_agents_here ?? "");
  const all = useStore((s) => agents(s));
  const [host, setHost] = useState("");
  // Its neighbours on the same machine, for reads.
  const local = all.filter((a) => a.kind === "project" && (a.host ?? "") === host).map((a) => a.name);
  const meshFile = useStore((s) => s.snap?.mesh_file ?? "mesh.yaml");
  const others = useStore((s) => agents(s).filter((a) => a.kind !== "worker").map((a) => a.address));
  const { machine, loaded, err: machineErr, reload: reloadMachine } = useMachine(host, open);
  const [path, setPath] = useState("");
  const [name, setName] = useState("");
  const hostNames = useStore((s) => (s.snap?.links ?? []).map((l) => l.host));
  // The name it gets: the one typed, else the folder's, made into a name
  // as the backend makes it (config.SanitizeName); a machine's name and
  // another agent's on the same machine are taken.
  const fromFolder = sanitizeName(path.trim().replace(/\/+$/, "").split("/").pop() || "");
  const wanted = name.trim() || fromFolder;
  const takenHere = all.some((a) => a.name === wanted && (a.host ?? "") === host);
  const nameClash = !wanted
    ? ""
    : !NAME.test(wanted)
      ? "Lowercase letters, digits and dashes, up to 40, starting with a letter or digit."
      : hostNames.includes(wanted)
        ? `${wanted} is a machine's name: give the agent another, such as ${wanted}-app.`
        : takenHere
          ? `${wanted} is already an agent${host ? ` on ${host}` : ""}: give this one another name, such as ${wanted}-2.`
          : "";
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
      setHost(startOn || (noAgentsHere ? (links.find((l) => l.up)?.host ?? links[0]?.host ?? "") : ""));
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
        const f = await Svc.Toolchains(host, path);
        if (!live) return;
        const m = Object.fromEntries((f ?? []).map((x) => [x.key, x.from]));
        setFound(m);
        if (!touched) setTools(Object.keys(m));
      } catch {
        // Not a folder (yet): nothing found there, so nothing from the
        // last folder stays ticked.
        if (!live) return;
        setFound({});
        if (!touched) setTools([]);
      }
    }, 250);
    return () => {
      live = false;
      clearTimeout(t);
    };
  }, [open, path, touched, host]);
  const chooseHost = (h: string) => {
    if (h === host) return;
    setHost(h);
    setPath("");
    setFound({});
    setTools([]);
    setTouched(false);
    setPeers([]);
    setSt((s) => ({ ...s, isolation: "" })); // that machine's own choices
  };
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

  const close = () => set({ addOpen: false, addHost: "" });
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
      setPlan(await Svc.PlanAdd({ host, path, name, harness: st.harness, model: st.model, peers: host ? [] : peers, detect: true, isolation: st.isolation, auth, python: py, toolchains: tools }));
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  const add = async () => {
    if (!plan || busy) return;
    setBusy(true);
    const n = host ? `${plan.name}@${host}` : plan.name;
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
    close(); // its page shows the start, step by step
    // Adding it here means using it: start it and show the steps.
    setTimeout(() => {
      show({ kind: "agent", agent: n });
      openAgent(n);
    }, 300);
  };

  const project = (
    <>
      <Section icon={FolderOpen} title="Project">
        {links.length > 0 && (
          <Row group label="Machine" icon={MachineIcon} hint={host ? `The folder is on ${host}, and so is the agent: it goes in ${host}'s mesh.yaml, and shows here as name@${host}.` : "Where the folder is, and where its agent runs."}>
            <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="Machine">
              {[...(noAgentsHere ? [] : [{ host: "", up: true, last_error: "" }]), ...links].map((l) => {
                const on = host === l.host;
                const Icon = l.host ? MachineIcon : ThisComputerIcon;
                return (
                  <button
                    key={l.host || "here"}
                    type="button"
                    role="radio"
                    aria-checked={on}
                    disabled={!l.up}
                    title={l.up ? undefined : `${l.host} isn't linked${l.last_error ? `: ${l.last_error}` : ""}`}
                    onClick={() => chooseHost(l.host)}
                    className={cn(
                      "flex items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-sm transition-colors hover:bg-muted/60 disabled:cursor-not-allowed disabled:opacity-50",
                      on && "border-sky-500/60 bg-sky-500/10",
                    )}
                  >
                    <Icon className="size-3.5 text-muted-foreground" />
                    {l.host || "This computer"}
                    {!l.up && <span className="text-xs text-muted-foreground">not linked</span>}
                  </button>
                );
              })}
            </div>
          </Row>
        )}
        <Row group label="Folder" icon={FolderOpen} hint={host ? `A folder on ${host}. A git repository is best: agentyard checkpoints it.` : "A git repository is best: agentyard checkpoints it."}>
          <div className="flex gap-2">
            <Input value={path} onChange={(e) => setPath(e.target.value)} placeholder="~/code/myproject" className="font-mono text-xs" aria-label="Folder" autoFocus />
            {host ? (
              <FolderBrowser host={host} value={path} onPick={setPath} />
            ) : (
              <Button type="button" variant="outline" onClick={pick}>
                <FolderOpen /> Choose…
              </Button>
            )}
          </div>
        </Row>
        <Row
          label="Name"
          icon={Tag}
          hint={
            nameClash ? (
              <span className="text-red-700 dark:text-red-300">{nameClash}</span>
            ) : !name.trim() && fromFolder ? (
              <>
                Left empty, it's <span className="font-mono">{fromFolder}</span>, from the folder. How other agents and the CLI address it.
              </>
            ) : (
              "How other agents and the CLI address it. Left empty: the folder's name."
            )
          }
        >
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder={fromFolder || "the folder's name"} aria-invalid={!!nameClash} />
        </Row>
        {others.length > 0 && !host && (
          <Row group label="Peers" icon={PeersIcon} hint="It and these may message each other, both ways. Change it later in Peers.">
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
              <AddProjectIcon className="size-4 text-muted-foreground" />
              {plan ? `Add ${plan.name}?` : "Add a project"}
            </DialogTitle>
            <DialogDescription>
              Nothing in the folder changes; the entry goes in {host ? `${host}'s mesh.yaml` : meshFile}. "Default" leaves a key unset, so the project's .agentyard.yaml or your mesh defaults apply.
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
                reloadMachine={reloadMachine}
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
                      It adds this to {host ? `${host}'s mesh.yaml` : meshFile}
                      {more.length > 0 && ", then the settings under Also"}:
                    </p>
                    <pre className="max-h-64 overflow-auto rounded-md bg-muted/50 p-3 font-mono text-xs select-text">{plan.yaml}</pre>
                  </div>
                )}
              </div>
            )}
          </div>
          {/* Outside the scrolling body: an error from Check or Add shows
              by the buttons, whatever tab or scroll position it's at. */}
          {err && (
            <div className="max-h-40 shrink-0 overflow-y-auto border-t px-4 py-3">
              <ErrorBox text={err} />
            </div>
          )}

          <DialogFooter className="m-0 flex-row items-center gap-2 rounded-b-xl border-t bg-muted/30 p-3 sm:justify-end">
            {plan ? (
              <>
                <Button type="button" variant="ghost" onClick={() => setPlan(null)} disabled={busy} className="mr-auto">
                  <ArrowLeft /> Back
                </Button>
                <Button type="submit" disabled={busy}>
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
                <Button type="submit" disabled={busy || !path.trim() || !!nameClash} title={nameClash || undefined}>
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
