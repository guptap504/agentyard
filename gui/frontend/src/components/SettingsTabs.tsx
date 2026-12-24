// SettingsTabs is an agent's settings, by tab: the settings sheet edits a
// project's keys with it, and the add dialog sets them for a new one.
import { ToolchainPicker } from "./Toolchains";
import type { ReactNode } from "react";
import {
  AlertTriangle,
  Boxes,
  Brain,
  Clock,
  Cpu,
  FileText,
  FolderSymlink,
  FolderTree,
  KeyRound,
  Gauge,
  Globe,
  Hand,
  Hourglass,
  Layers,
  ListChecks,
  ListOrdered,
  MemoryStick,
  MessageSquareText,
  Network,
  Plug,
  Power,
  Send,
  ShieldAlert,
  SlidersHorizontal,
  Sparkles,
  SquareTerminal,
  Timer,
  Wrench,
  Zap,
  PackageSearch,
} from "lucide-react";
import { AgentIcon, ApprovalIcon, CredentialsIcon, HarnessIcon, IsolationIcon, MessagesIcon, TaskIcon, WorkerIcon } from "@/components/icons";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import type { Machine, Settings } from "@/lib/api";
import { Chips, Combo, ErrorBox, Note, OptionSelect, PickChips, Row, Section, type Opt } from "./fields";
import { McpServers } from "./McpServers";
import { Mounts } from "./Mounts";
import { SSHAccess } from "./SSHAccess";
import { AuthPicker, HarnessSelect, IsolationPicker, ModelPicker, harnessNeedsVM } from "./setup";

const LIFECYCLE: Opt[] = [
  { value: "", label: "Default", detail: "the project's or mesh's setting, else on-demand", icon: Sparkles },
  { value: "resident", label: "Resident", detail: "starts with agentyard up and keeps running", icon: Power },
  { value: "on-demand", label: "On demand", detail: "starts when a task arrives; stops after its idle timeout", icon: Zap },
  { value: "ephemeral", label: "Ephemeral", detail: "a fresh VM and clone for each task, thrown away after (VM only)", icon: WorkerIcon },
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
  { value: "true", label: "Approve each task", detail: "every task sent to it waits for you in Messages", icon: ApprovalIcon },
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

export const VM_ONLY = "VM only.";
// What a dev container or a gVisor sandbox can't do.
export const CONTAINER_NO_WORKERS = "a dev container can't: each task's fresh clone needs a microVM";
export const GVISOR_NO_WORKERS = "a gVisor sandbox can't: each task's fresh clone needs a microVM";
export const GVISOR_NO_LIMITS = "a rootless gVisor sandbox gets no cgroup of its own, so CPU and memory limits aren't enforced";

// PYTHON is where a Python project's Python comes from: each is a shared,
// read-only tool layer. The add dialog also offers Automatic ("").
export const PYTHON: Opt[] = [
  { value: "uv", label: "uv", detail: "a standalone CPython at the project's version, and uv for venvs and installs", icon: Zap },
  { value: "pyenv", label: "pyenv", detail: "CPython built by pyenv, which .python-version files steer", icon: Layers },
  { value: "conda", label: "conda", detail: "Miniforge (conda and mamba, conda-forge); environments go in the agent's home", icon: Boxes },
];
export const PYTHON_AUTO: Opt = { value: "", label: "Automatic", detail: "conda for an environment.yml, else uv", icon: Sparkles };

export type SettingsTabsProps = {
  st: Settings;
  up: <K extends keyof Settings>(k: K) => (v: Settings[K]) => void;
  init: string;
  setInit: (v: string) => void;
  machine: Machine;
  loaded: boolean;
  machineErr?: string;
  reloadMachine?: () => void; // read the machine again (after Check again)
  others: string[]; // other local projects, for reads
  tab: string;
  setTab: (t: string) => void;
  vmLess: boolean;
  contained?: boolean; // a dev container or gVisor sandbox: what needs a microVM is disabled
  gvisor?: boolean; // a gVisor sandbox: no CPU or memory limits either
  askAuth: boolean;
  attention: boolean; // the login tab needs an answer
  lead?: ReactNode; // first on the Agent tab (the add dialog's folder and name)
};

export function SettingsTabs({ st, up, init, setInit, machine, loaded, machineErr, reloadMachine, others, tab, setTab, vmLess, contained, gvisor, askAuth, attention, lead }: SettingsTabsProps) {
  const mcp = st.mcp ?? [];
  const where = vmLess ? "on this machine" : gvisor ? "in the sandbox" : contained ? "in the container" : "in the VM";
  const noWorkers = gvisor ? GVISOR_NO_WORKERS : CONTAINER_NO_WORKERS;
  const lifecycles = contained ? LIFECYCLE.map((o) => (o.value === "ephemeral" ? { ...o, disabled: true, why: noWorkers } : o)) : LIFECYCLE;
  return (
    <Tabs value={tab} onValueChange={(v) => setTab(String(v))}>
      <TabsList className="mb-4 w-full">
        <TabsTrigger value="agent">
          <AgentIcon /> Agent
        </TabsTrigger>
        <TabsTrigger value="isolation">
          <IsolationIcon /> Isolation & login
          {attention && <span className="size-1.5 rounded-full bg-amber-600 dark:bg-amber-400" aria-label="needs an answer" />}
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
      {lead}
        <Section icon={AgentIcon} title="Who it is">
          <Row label="Agent" icon={HarnessIcon} hint={harnessNeedsVM(machine, st.harness, st.isolation) || undefined}>
            <HarnessSelect machine={machine} value={st.harness} onChange={up("harness")} />
          </Row>
          <Row group label="Model" icon={Brain} hint="Its own default. Choose another model to ask it what it can use with its login, or type a model ID.">
            <ModelPicker host={st.host ?? ""} machine={machine} harness={st.harness} value={st.model} onChange={up("model")} />
          </Row>
          <Row label="Description" icon={FileText} hint="Shown to other agents in their peer list, so they know what to ask it.">
            <Input value={st.description} onChange={(e) => up("description")(e.target.value)} placeholder="what this project is" />
          </Row>
          <Row label="Instructions" icon={MessageSquareText} hint="Extra system-prompt text for its work in the mesh. The repo's CLAUDE.md is still read as usual.">
            <Textarea value={st.instructions} onChange={(e) => up("instructions")(e.target.value)} rows={3} placeholder="e.g. Run make test before you reply." />
          </Row>
        </Section>
        <Section icon={MessagesIcon} title="How it takes work">
          <Row group label="Runs" icon={Power} hint={contained && st.lifecycle === "ephemeral" ? `Ephemeral: ${noWorkers}. Pick another, or a microVM.` : undefined}>
            <OptionSelect value={st.lifecycle} onChange={up("lifecycle")} options={lifecycles} label="Lifecycle" />
          </Row>
          {st.lifecycle !== "resident" && (
            <Row group label="Idle timeout" icon={Timer} hint="Stop it after this long with nothing to do. Type another, e.g. 90m.">
              <Combo value={st.idle_timeout} onChange={up("idle_timeout")} options={IDLE} search="Search, or type e.g. 45m…" mono label="Idle timeout" check={durationProblem} />
            </Row>
          )}
          <Row group label="New tasks" icon={TaskIcon}>
            <OptionSelect value={st.inbound} onChange={up("inbound")} options={INBOUND} label="Inbound" />
          </Row>
          <Row group label="Approval" icon={ApprovalIcon}>
            <OptionSelect value={st.approval} onChange={up("approval")} options={APPROVAL} label="Approve tasks" />
          </Row>
        </Section>
      </TabsContent>

      <TabsContent value="isolation" className="space-y-6">
        <Section icon={IsolationIcon} title="Isolation" hint="What contains the agent. It takes effect on its next start.">
          <IsolationPicker machine={machine} value={st.isolation} onChange={up("isolation")} loaded={loaded} onChecked={reloadMachine} harness={st.harness} />
        </Section>
        <Section icon={CredentialsIcon} title="Login" hint="How the agent signs in to its model, whatever its isolation." attention={askAuth}>
          <AuthPicker
            machine={machine}
            harness={st.harness}
            value={st.auth}
            onChange={up("auth")}
            apiKey={st.api_key}
            onApiKey={up("api_key")}
            loaded={loaded}
            sandboxed={!vmLess}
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
        <Row
          group
          label="Folders"
          icon={FolderTree}
          disabled={vmLess && "With no isolation it already reaches your folders at their own paths."}
          hint={
            <>
              Folders of {st.host ? st.host : "this computer"} it can use, at the path you choose inside the sandbox. Read-only unless you make one writable. A change applies at its next start, which
              recreates its {gvisor ? "sandbox" : contained ? "container" : "VM"}.
            </>
          }
        >
          <Mounts value={st.mounts ?? []} onChange={up("mounts")} where={st.host ?? ""} harnessMounts={machine.harness_mounts ?? []} />
        </Row>
        <Row
          group
          label="SSH"
          icon={KeyRound}
          disabled={vmLess && "With no isolation it uses your SSH keys and settings directly."}
          hint="Lets it push and pull with git over SSH, using keys from your SSH agent without copying them in."
        >
          <SSHAccess
            keys={st.ssh_keys ?? []}
            hosts={st.ssh_hosts ?? []}
            onChange={(k, h) => {
              up("ssh_keys")(k);
              up("ssh_hosts")(h);
            }}
            host={st.host ?? ""}
            os={machine.os}
          />
        </Row>
        <Row group label="Ports" icon={SquareTerminal} disabled={vmLess && VM_ONLY} hint="Forwarded from this computer into the VM: 8080, or host:guest such as 5433:5432.">
          <Chips values={st.ports ?? []} onChange={up("ports")} placeholder="8080 or 5433:5432" check={portProblem} label="Ports" />
        </Row>
      </TabsContent>

      <TabsContent value="tools" className="space-y-6">
        <Section icon={Wrench} title="Permissions" hint={"Whether it asks before using a tool." + (machine.project_settings ? ` The repo's own ${machine.project_settings} applies as well.` : "")}>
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
              ? "On top of the repo's own .mcp.json; agentyard's own (messages to peers) is always there. A command runs on this machine, as you."
              : "On top of the repo's own .mcp.json; agentyard's own (messages to peers) is always there. A command runs inside the VM and a URL is reached from it, so allow what they need under Access → Network."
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
        {gvisor && (
          <Note tone="warn" icon={AlertTriangle} title="Not enforced in a gVisor sandbox">
            {GVISOR_NO_LIMITS[0].toUpperCase() + GVISOR_NO_LIMITS.slice(1)}. They're kept for when it runs in a VM.
          </Note>
        )}
        <Section icon={Gauge} title="VM resources" hint="Set when its VM is created.">
          <Row group label="CPUs" icon={Cpu} disabled={(vmLess && VM_ONLY) || (gvisor && "Not enforced in gVisor.")}>
            <Combo value={st.cpus} onChange={up("cpus")} options={CPUS} search="Search, or type a number…" label="CPUs" check={(v) => (/^\d+$/.test(v) ? "" : "A whole number.")} />
          </Row>
          <Row group label="Memory" icon={MemoryStick} disabled={(vmLess && VM_ONLY) || (gvisor && "Not enforced in gVisor.")}>
            <Combo value={st.memory} onChange={up("memory")} options={MEMORY} search="Search, or type MiB…" label="Memory" check={(v) => (/^\d+$/.test(v) ? "" : "Memory in MiB, e.g. 6144.")} />
          </Row>
        </Section>
        {st.toolchains != null && (
          <Section icon={Layers} title="Toolchains" hint="What its sandbox gets, on top of git, curl, make and a C compiler. Saving another choice re-plans its tool layers and setup; its template rebuilds at the next start.">
            <Row
              group
              label="Toolchains"
              icon={PackageSearch}
              disabled={(vmLess && VM_ONLY) || (st.remote && "Set on the machine it runs on.")}
            >
              <ToolchainPicker value={st.toolchains ?? []} onChange={up("toolchains")} disabled={vmLess || st.remote} />
            </Row>
            {(st.toolchains ?? []).includes("python") && (
              <Row group label="Python" icon={Boxes} disabled={(vmLess && VM_ONLY) || (st.remote && "Set on the machine it runs on.")} hint="Where its Python comes from. Changing it swaps its layers.">
                <OptionSelect value={st.python} onChange={up("python")} options={[PYTHON_AUTO, ...PYTHON]} label="Python environment" />
              </Row>
            )}
            {(st.layers?.length ?? 0) > 0 && (
              <Row group label="Layers" icon={Layers} hint="Shared and read-only: filled once, used by every agent that lists them.">
                <div className="flex flex-wrap gap-1 pt-1">
                  {st.layers!.map((l) => (
                    <span key={l} className="rounded-md bg-muted px-1.5 py-0.5 font-mono text-xs">
                      {l}
                    </span>
                  ))}
                </div>
              </Row>
            )}
          </Section>
        )}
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
  );
}

export function hostProblem(h: string): string {
  if (/^https?:\/\//.test(h) || h.includes("/")) return `${h}: a host name only, such as github.com (no scheme or path).`;
  return "";
}

export function portProblem(p: string): string {
  return /^\d{1,5}(:\d{1,5})?$/.test(p) ? "" : `${p}: a port such as 8080, or host:guest such as 5433:5432.`;
}

export function durationProblem(d: string): string {
  return /^(\d+(\.\d+)?(ms|s|m|h))+$/.test(d) ? "" : "A duration such as 45m or 2h.";
}
