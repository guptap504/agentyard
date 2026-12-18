import { useEffect, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  Bell,
  Bot,
  Brain,
  Clock,
  Cpu,
  FileText,
  FolderSymlink,
  Gauge,
  Globe,
  Hand,
  Hourglass,
  Inbox,
  KeyRound,
  ListChecks,
  ListOrdered,
  Loader2,
  MemoryStick,
  MessageSquareText,
  Network,
  Plug,
  Power,
  Recycle,
  Send,
  Shield,
  ShieldAlert,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  SquareTerminal,
  Timer,
  Wrench,
  Zap,
} from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Svc, errText, type Settings } from "@/lib/api";
import { agent, agents, getState, set, useStore } from "@/lib/store";
import { restartWhenStale } from "./AgentMenu";
import { Chips, Combo, ErrorBox, Note, OptionSelect, PickChips, Row, Section, type Opt } from "./fields";
import { McpServers } from "./McpServers";
import {
  AuthPicker,
  HarnessSelect,
  IsolationPicker,
  ModelPicker,
  harnessNeedsVM,
  isolationOf,
  keyRefProblem,
  needsAuth,
  sandboxLabel,
  useMachine,
} from "./setup";

const LIFECYCLE: Opt[] = [
  { value: "", label: "Default", detail: "the project's or mesh's setting, else on-demand", icon: Sparkles },
  { value: "resident", label: "Resident", detail: "starts with smolmesh up and keeps running", icon: Power },
  { value: "on-demand", label: "On demand", detail: "starts when a task arrives; stops after its idle timeout", icon: Zap },
  { value: "ephemeral", label: "Ephemeral", detail: "a fresh VM and clone for each task, thrown away after (VM only)", icon: Recycle },
];
const INBOUND: Opt[] = [
  { value: "", label: "Default", detail: "the mesh's setting, else automatic", icon: Sparkles },
  { value: "auto", label: "Automatic", detail: "tasks are typed in, unless you're using its window", icon: Send },
  { value: "ask", label: "Ask me", detail: "while you're at its window, a task waits for you to accept it", icon: Hand },
  { value: "queue", label: "Queue", detail: "tasks wait until you've left its window", icon: ListOrdered },
];
const APPROVAL: Opt[] = [
  { value: "", label: "Default", detail: "the mesh's setting, else no approval", icon: Sparkles },
  { value: "false", label: "No approval", detail: "tasks sent to it go straight in", icon: Zap },
  { value: "true", label: "Approve each task", detail: "every task sent to it waits for you in Messages", icon: Bell },
];
const IDLE: Opt[] = [
  { value: "", label: "Default", detail: "the mesh's setting, else it isn't stopped", icon: Sparkles },
  { value: "15m", label: "15 minutes" },
  { value: "30m", label: "30 minutes" },
  { value: "1h", label: "1 hour" },
  { value: "4h", label: "4 hours" },
];
const CPUS: Opt[] = [{ value: "", label: "Default", detail: "the VM default", icon: Sparkles }, ...["1", "2", "4", "8"].map((n) => ({ value: n, label: `${n} CPU${n === "1" ? "" : "s"}` }))];
const MEMORY: Opt[] = [
  { value: "", label: "Default", detail: "the VM default", icon: Sparkles },
  ...[2048, 4096, 8192, 16384].map((n) => ({ value: String(n), label: `${n / 1024} GiB`, detail: `${n} MiB` })),
];
const EGRESS = ["github.com", "registry.npmjs.org", "proxy.golang.org", "sum.golang.org", "pypi.org", "files.pythonhosted.org", "crates.io", "static.crates.io", "index.crates.io"];
const TOOLS = ["Read", "Edit", "Write", "Grep", "Glob", "WebFetch", "Bash(git status:*)", "Bash(git diff:*)"];

const permsOf = (vmLess: boolean): Opt[] => [
  {
    value: "",
    label: vmLess ? "Default: ask" : "Default: allow every tool",
    detail: vmLess ? "with no isolation it asks before each tool use" : "the sandbox, its network allowlist and the checkpoints are the boundary",
    icon: Sparkles,
  },
  { value: "skip", label: "Allow every tool", detail: "no prompts at all", icon: ShieldAlert },
  { value: "default", label: "Ask for each tool", detail: "it asks you before each tool use, in its window", icon: Hand },
  { value: "allow", label: "Ask, except for some", detail: "it asks, except for the tools you list", icon: ListChecks },
];

const VM_ONLY = "VM only.";

// AgentSettings edits a project's own keys in mesh.yaml. An empty field
// leaves the key unset: the repo's .smolmesh.yaml or the mesh defaults
// apply. The repo's own .mcp.json, .claude/settings.json and CLAUDE.md
// apply too; these come on top of them.
export function AgentSettings() {
  const name = useStore((s) => s.settingsFor);
  const meshFile = useStore((s) => s.snap?.mesh_file ?? "mesh.yaml");
  const others = useStore((s) =>
    agents(s)
      .filter((a) => a.kind === "project" && !a.host && a.name !== s.settingsFor)
      .map((a) => a.name),
  );
  const [st, setSt] = useState<Settings | null>(null);
  const [init, setInit] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [tab, setTab] = useState("agent");
  const { machine, loaded, err: machineErr } = useMachine("", !!name && !!st && !st.remote);

  useEffect(() => {
    setSt(null);
    setErr("");
    setTab("agent");
    if (!name) return;
    Svc.GetSettings(name)
      .then((s) => {
        setSt({ ...s, egress: s.egress ?? [], reads: s.reads ?? [], ports: s.ports ?? [], allow: s.allow ?? [], mcp: s.mcp ?? [] });
        setInit((s.init ?? []).join("\n"));
      })
      .catch((e) => setErr(errText(e)));
  }, [name]);

  const close = () => set({ settingsFor: "" });
  const up =
    <K extends keyof Settings>(k: K) =>
    (v: Settings[K]) =>
      setSt((s) => (s ? { ...s, [k]: v } : s));

  const iso = st ? isolationOf(machine, st.isolation) : "";
  const vmLess = iso === "none";
  const askAuth = !!st && needsAuth(machine, st.harness, st.auth, loaded);
  const keyBad = st?.auth === "api_key" ? keyRefProblem(st.api_key) : "";
  const blocked = askAuth ? "Choose how it logs in first." : keyBad ? "Say where its API key is kept first." : "";

  const save = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!st || st.remote) return;
    if (blocked) {
      setTab("isolation");
      return;
    }
    setBusy(true);
    setErr("");
    const next: Settings = {
      ...st,
      init: init.split("\n").map((l) => l.trim()).filter(Boolean),
      api_key: st.auth === "api_key" ? st.api_key.trim() : "",
    };
    try {
      await Svc.SaveSettings(name, next);
      const a = agent(name, getState());
      close();
      if (a?.running)
        toast.success(`Saved ${name}'s settings`, {
          description: "They apply when it restarts; its page says whether that keeps its VM.",
          action: { label: "Restart now", onClick: () => restartWhenStale(name) },
          duration: 15000,
        });
      else toast.success(`Saved ${name}'s settings`);
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const mcp = st?.mcp ?? [];
  const where = vmLess ? "on this machine" : "in the VM";
  return (
    <Sheet open={!!name} onOpenChange={(v) => !v && close()}>
      <SheetContent className="data-[side=right]:w-[680px] data-[side=right]:sm:max-w-[min(680px,94vw)]">
        <form onSubmit={save} className="flex min-h-0 flex-1 flex-col gap-4">
          <SheetHeader>
            <SheetTitle className="flex items-center gap-2">
              <SlidersHorizontal className="size-4 text-muted-foreground" />
              {name}
              {st && !st.remote && loaded && (
                <span
                  className={
                    "rounded-full px-2 py-0.5 text-[11px] font-normal " +
                    (vmLess ? "bg-amber-500/15 text-amber-700 dark:text-amber-200" : "bg-muted text-muted-foreground")
                  }
                >
                  {vmLess ? <ShieldAlert className="mr-1 inline size-3" /> : <ShieldCheck className="mr-1 inline size-3" />}
                  {sandboxLabel(machine, iso) || "isolation"}
                </span>
              )}
            </SheetTitle>
            <SheetDescription>
              Its own keys in {meshFile}. "Default" leaves a key unset, so the project's .smolmesh.yaml or your mesh defaults apply.
            </SheetDescription>
          </SheetHeader>
          <div className="min-h-0 flex-1 overflow-y-auto px-4">
            {!st && !err && <Loader2 className="animate-spin text-muted-foreground" />}
            {st?.remote && (
              <Note tone="info" icon={Globe} title={`${name} runs on another host`}>
                Edit it there: that machine's mesh.yaml configures it.
              </Note>
            )}
            {st && !st.remote && (
              <Tabs value={tab} onValueChange={(v) => setTab(String(v))}>
                <TabsList className="mb-4 w-full">
                  <TabsTrigger value="agent">
                    <Bot /> Agent
                  </TabsTrigger>
                  <TabsTrigger value="isolation">
                    <Shield /> Isolation & login
                    {(askAuth || keyBad) && <span className="size-1.5 rounded-full bg-amber-400" aria-label="needs an answer" />}
                  </TabsTrigger>
                  <TabsTrigger value="access">
                    <Network /> Access
                  </TabsTrigger>
                  <TabsTrigger value="tools">
                    <Wrench /> Tools & MCP{mcp.length ? ` (${mcp.length})` : ""}
                  </TabsTrigger>
                  <TabsTrigger value="advanced">
                    <SlidersHorizontal /> Advanced
                  </TabsTrigger>
                </TabsList>

                <TabsContent value="agent" className="space-y-6">
                  <Section icon={Bot} title="Who it is">
                    <Row label="Agent" icon={Bot} hint={harnessNeedsVM(machine, st.harness, st.isolation) || undefined}>
                      <HarnessSelect machine={machine} value={st.harness} onChange={up("harness")} />
                    </Row>
                    <Row group label="Model" icon={Brain} hint="A choice here, or type any other model ID.">
                      <ModelPicker machine={machine} harness={st.harness} value={st.model} onChange={up("model")} />
                    </Row>
                    <Row label="Description" icon={FileText} hint="Shown to other agents in their peer list, so they know what to ask it.">
                      <Input value={st.description} onChange={(e) => up("description")(e.target.value)} placeholder="what this project is" />
                    </Row>
                    <Row label="Instructions" icon={MessageSquareText} hint="Extra system-prompt text for its work in the mesh. The repo's CLAUDE.md is still read as usual.">
                      <Textarea value={st.instructions} onChange={(e) => up("instructions")(e.target.value)} rows={3} placeholder="e.g. Run make test before you reply." />
                    </Row>
                  </Section>
                  <Section icon={Inbox} title="How it takes work">
                    <Row group label="Runs" icon={Power}>
                      <OptionSelect value={st.lifecycle} onChange={up("lifecycle")} options={LIFECYCLE} label="Lifecycle" />
                    </Row>
                    {st.lifecycle !== "resident" && (
                      <Row group label="Idle timeout" icon={Timer} hint="Stop it after this long with nothing to do. Type another, e.g. 90m.">
                        <Combo value={st.idle_timeout} onChange={up("idle_timeout")} options={IDLE} search="Search, or type e.g. 45m…" mono label="Idle timeout" check={durationProblem} />
                      </Row>
                    )}
                    <Row group label="New tasks" icon={Send}>
                      <OptionSelect value={st.inbound} onChange={up("inbound")} options={INBOUND} label="Inbound" />
                    </Row>
                    <Row group label="Approval" icon={Bell}>
                      <OptionSelect value={st.approval} onChange={up("approval")} options={APPROVAL} label="Approve tasks" />
                    </Row>
                  </Section>
                </TabsContent>

                <TabsContent value="isolation" className="space-y-6">
                  <Section icon={Shield} title="Isolation" hint="What contains the agent. It takes effect on its next start.">
                    <IsolationPicker machine={machine} value={st.isolation} onChange={up("isolation")} loaded={loaded} />
                  </Section>
                  <Section icon={KeyRound} title="Login" hint="How the agent signs in to its model, whatever its isolation." attention={askAuth}>
                    <AuthPicker
                      machine={machine}
                      harness={st.harness}
                      value={st.auth}
                      onChange={up("auth")}
                      apiKey={st.api_key}
                      onApiKey={up("api_key")}
                      loaded={loaded}
                    />
                  </Section>
                  {machineErr && <ErrorBox text={`What this machine offers couldn't be read: ${machineErr}`} />}
                </TabsContent>

                <TabsContent value="access" className="space-y-5">
                  {vmLess && (
                    <Note tone="warn" icon={AlertTriangle} title="These apply only in a sandbox">
                      With no isolation the agent reaches whatever your account can: any host, any folder, any port. They're kept for when it runs isolated again.
                    </Note>
                  )}
                  <Row group label="Network" icon={Globe} disabled={vmLess && VM_ONLY} hint="Hosts it may reach, besides its model's API, the project's own list and what detection found.">
                    <Chips values={st.egress ?? []} onChange={up("egress")} placeholder="type a host, then Enter" suggestions={EGRESS} check={hostProblem} label="Allowed hosts" />
                  </Row>
                  <Row
                    group
                    label="Reads"
                    icon={FolderSymlink}
                    disabled={vmLess && VM_ONLY}
                    hint={
                      <>
                        Other projects mounted read-only at <code>/peers/&lt;name&gt;</code>, to read their code without asking them. Its own folder is <code>/workspace</code>.
                      </>
                    }
                  >
                    <PickChips options={others} values={st.reads ?? []} onChange={up("reads")} empty="No other projects on this computer yet." />
                  </Row>
                  <Row group label="Ports" icon={SquareTerminal} disabled={vmLess && VM_ONLY} hint="Forwarded from this computer into the VM: 8080, or host:guest such as 5433:5432.">
                    <Chips values={st.ports ?? []} onChange={up("ports")} placeholder="8080 or 5433:5432" check={portProblem} label="Ports" />
                  </Row>
                </TabsContent>

                <TabsContent value="tools" className="space-y-6">
                  <Section icon={Wrench} title="Permissions" hint="Whether it asks before using a tool. The repo's own .claude/settings.json applies as well.">
                    <Row group label="Tool use" icon={Hand}>
                      <OptionSelect value={st.permissions} onChange={up("permissions")} options={permsOf(vmLess)} label="Permissions" />
                    </Row>
                    {vmLess && st.permissions === "skip" && (
                      <Note tone="danger" icon={ShieldAlert} title="It won't ask before anything">
                        With no isolation, it can run any command as you, without asking.
                      </Note>
                    )}
                    {st.permissions === "allow" && (
                      <Row group label="Allowed tools" icon={ListChecks} hint="Claude Code permission rules, such as Bash(go test:*), Read, Edit or mcp__github. Enter adds one.">
                        <Chips values={st.allow ?? []} onChange={up("allow")} placeholder="Bash(go test:*)" spaces suggestions={TOOLS} label="Allowed tools" />
                      </Row>
                    )}
                  </Section>
                  <Section
                    icon={Plug}
                    title={`MCP servers${mcp.length ? ` (${mcp.length})` : ""}`}
                    hint={
                      vmLess
                        ? "On top of the repo's own .mcp.json; smolmesh's own (messages to peers) is always there. A command runs on this machine, as you."
                        : "On top of the repo's own .mcp.json; smolmesh's own (messages to peers) is always there. A command runs inside the VM and a URL is reached from it, so allow what they need under Access → Network."
                    }
                  >
                    <McpServers value={mcp} onChange={up("mcp")} where={where} />
                  </Section>
                </TabsContent>

                <TabsContent value="advanced" className="space-y-6">
                  {vmLess && (
                    <Note tone="warn" icon={AlertTriangle} title="These apply only in a VM">
                      With no isolation the agent runs straight on this machine, with its own tools and all its CPUs and memory. They're kept for when it runs in a VM again.
                    </Note>
                  )}
                  <Section icon={Gauge} title="VM resources" hint="Set when its VM is created.">
                    <Row group label="CPUs" icon={Cpu} disabled={vmLess && VM_ONLY}>
                      <Combo value={st.cpus} onChange={up("cpus")} options={CPUS} search="Search, or type a number…" label="CPUs" check={(v) => (/^\d+$/.test(v) ? "" : "A whole number.")} />
                    </Row>
                    <Row group label="Memory" icon={MemoryStick} disabled={vmLess && VM_ONLY}>
                      <Combo value={st.memory} onChange={up("memory")} options={MEMORY} search="Search, or type MiB…" label="Memory" check={(v) => (/^\d+$/.test(v) ? "" : "Memory in MiB, e.g. 6144.")} />
                    </Row>
                  </Section>
                  <Section icon={Hourglass} title="Template setup">
                    <Row
                      label="Setup"
                      icon={Clock}
                      disabled={vmLess && VM_ONLY}
                      hint="Shell commands run once, as root, when its template is built (debian:trixie). One per line."
                    >
                      <Textarea value={init} onChange={(e) => setInit(e.target.value)} rows={4} className="font-mono text-xs" placeholder="apt-get install -y postgresql-client" />
                    </Row>
                  </Section>
                </TabsContent>
              </Tabs>
            )}
            <ErrorBox text={err} className="mt-4" />
          </div>
          <SheetFooter className="flex-row items-center justify-end gap-2">
            {blocked && st && !st.remote && (
              <button type="button" className="mr-auto flex items-center gap-1.5 text-xs text-amber-700 hover:underline dark:text-amber-200" onClick={() => setTab("isolation")}>
                <AlertTriangle className="size-3.5" /> {blocked}
              </button>
            )}
            <Button type="button" variant="ghost" onClick={close}>
              Cancel
            </Button>
            <Button type="submit" disabled={busy || !st || st.remote || !!blocked}>
              {busy && <Loader2 className="animate-spin" />} Save
            </Button>
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  );
}

function hostProblem(h: string): string {
  if (/^https?:\/\//.test(h) || h.includes("/")) return `${h}: a host name only, such as github.com (no scheme or path).`;
  return "";
}

function portProblem(p: string): string {
  return /^\d{1,5}(:\d{1,5})?$/.test(p) ? "" : `${p}: a port such as 8080, or host:guest such as 5433:5432.`;
}

function durationProblem(d: string): string {
  return /^(\d+(\.\d+)?(ms|s|m|h))+$/.test(d) ? "" : "A duration such as 45m or 2h.";
}
