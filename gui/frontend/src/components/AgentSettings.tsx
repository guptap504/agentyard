import { useEffect, useState, type KeyboardEvent } from "react";
import { Loader2, Plus, Trash2, X } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Svc, errText, type MCPServer, type Settings } from "@/lib/api";
import { act } from "@/lib/act";
import { agent, agents, getState, restartAgent, set, useStore } from "@/lib/store";
import { cn } from "@/lib/utils";
import { Choice, Row } from "./fields";

const HARNESS = ["", "claude", "agy", "codex"];
const LIFECYCLE = ["", "resident", "on-demand", "ephemeral"];
const INBOUND = ["", "auto", "ask", "queue"];
const APPROVAL = ["", "true", "false"];
const PERMS = ["", "skip", "default", "allow"];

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
  const [tab, setTab] = useState("general");

  useEffect(() => {
    setSt(null);
    setErr("");
    setTab("general");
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
  const save = async () => {
    if (!st) return;
    setBusy(true);
    setErr("");
    const next: Settings = { ...st, init: init.split("\n").map((l) => l.trim()).filter(Boolean) };
    try {
      await Svc.SaveSettings(name, next);
      const a = agent(name, getState());
      close();
      if (a?.running)
        toast.success(`Saved ${name}'s settings`, {
          description: "Most changes take effect when it restarts.",
          action: { label: "Restart now", onClick: () => act("Restarting " + name, () => restartAgent(name), () => name + " restarted") },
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
  return (
    <Sheet open={!!name} onOpenChange={(v) => !v && close()}>
      <SheetContent className="data-[side=right]:w-[640px] data-[side=right]:sm:max-w-[min(640px,92vw)]">
        <SheetHeader>
          <SheetTitle>{name}: settings</SheetTitle>
          <SheetDescription>
            Its own keys in {meshFile}. "(default)" or empty leaves a key unset, so the project's .smolmesh.yaml or your mesh defaults apply.
          </SheetDescription>
        </SheetHeader>
        <div className="min-h-0 flex-1 overflow-y-auto px-4">
          {!st && !err && <Loader2 className="animate-spin text-muted-foreground" />}
          {st?.remote && <p className="text-sm text-amber-200">{name} runs on another host: edit it there (its mesh.yaml configures it).</p>}
          {st && !st.remote && (
            <Tabs value={tab} onValueChange={(v) => setTab(String(v))}>
              <TabsList className="mb-4">
                <TabsTrigger value="general">General</TabsTrigger>
                <TabsTrigger value="tools">Tools</TabsTrigger>
                <TabsTrigger value="mcp">MCP{mcp.length ? ` (${mcp.length})` : ""}</TabsTrigger>
                <TabsTrigger value="access">Access</TabsTrigger>
                <TabsTrigger value="vm">VM</TabsTrigger>
              </TabsList>

              <TabsContent value="general" className="space-y-4">
                <Row label="Agent" hint="claude, agy (Antigravity) or codex">
                  <Choice value={st.harness} onChange={up("harness")} options={HARNESS} />
                </Row>
                <Row label="Model" hint="sonnet, opus, haiku… or the harness's own model id">
                  <Input value={st.model} onChange={(e) => up("model")(e.target.value)} placeholder="the agent's default" />
                </Row>
                <Row label="Description" hint="Shown to other agents in their peer list, so they know what to ask it.">
                  <Input value={st.description} onChange={(e) => up("description")(e.target.value)} placeholder="what this project is" />
                </Row>
                <Row label="Instructions" hint="Extra system-prompt text for its work in the mesh. The repo's CLAUDE.md is still read as usual.">
                  <Textarea value={st.instructions} onChange={(e) => up("instructions")(e.target.value)} rows={4} placeholder="e.g. Run make test before you reply." />
                </Row>
              </TabsContent>

              <TabsContent value="tools" className="space-y-4">
                <Row
                  label="Permissions"
                  hint={
                    st.permissions === "default"
                      ? "The agent asks you before each tool use, in its window."
                      : st.permissions === "allow"
                        ? "The agent asks before each tool use, except for the tools below."
                        : "No prompts: the VM, its network allowlist and the checkpoint before every task are the boundary."
                  }
                >
                  <Choice
                    value={st.permissions}
                    onChange={up("permissions")}
                    options={PERMS}
                    unset="(default) skip: allow every tool"
                    labels={{ skip: "skip: allow every tool", default: "default: ask for each tool", allow: "allow: ask, except for these tools" }}
                  />
                </Row>
                {st.permissions === "allow" && (
                  <Row group label="Allowed tools" hint="Claude Code permission rules, such as Bash(go test:*), Read, Edit or mcp__github. Enter adds one.">
                    <Chips values={st.allow ?? []} onChange={up("allow")} placeholder="Bash(go test:*)" spaces />
                  </Row>
                )}
                <p className="text-xs text-muted-foreground">
                  The repo's own <code>.claude/settings.json</code> applies as well, inside the VM.
                </p>
              </TabsContent>

              <TabsContent value="mcp" className="space-y-3">
                <p className="text-xs text-muted-foreground">
                  MCP servers for this agent, on top of the repo's own <code>.mcp.json</code>; smolmesh's own (messages to peers) is always there. A command runs
                  inside the VM and a URL is reached from it, so add what they need (npm's registry, the server's host) under Access → Network.
                </p>
                {mcp.map((m, i) => (
                  <McpCard
                    key={i}
                    m={m}
                    onChange={(v) => up("mcp")(mcp.map((x, j) => (j === i ? v : x)))}
                    onRemove={() => up("mcp")(mcp.filter((_, j) => j !== i))}
                  />
                ))}
                <Button variant="outline" size="sm" onClick={() => up("mcp")([...mcp, { name: "", command: [], url: "", env: {} }])}>
                  <Plus /> Add a server
                </Button>
              </TabsContent>

              <TabsContent value="access" className="space-y-5">
                <Row group label="Network" hint="Hosts the VM may reach, besides the agent's own API, the project's own list and what detection found. Enter adds one.">
                  <Chips values={st.egress ?? []} onChange={up("egress")} placeholder="proxy.golang.org" />
                </Row>
                <Row
                  group
                  label="Folders"
                  hint={
                    <>
                      Other projects mounted read-only at <code>/peers/&lt;name&gt;</code>, to read their code without asking them. Its own folder is{" "}
                      <code>/workspace</code>.
                    </>
                  }
                >
                  {others.length === 0 && (st.reads ?? []).length === 0 ? (
                    <span className="pt-1.5 text-sm text-muted-foreground">No other projects on this computer yet.</span>
                  ) : (
                    <div className="flex flex-wrap gap-x-4 gap-y-2 pt-1.5">
                      {[...new Set([...others, ...(st.reads ?? [])])].map((o) => (
                        <label key={o} className="flex items-center gap-1.5 text-sm">
                          <Checkbox
                            checked={(st.reads ?? []).includes(o)}
                            onCheckedChange={(c) => up("reads")(c ? [...(st.reads ?? []), o] : (st.reads ?? []).filter((x) => x !== o))}
                          />
                          {o}
                        </label>
                      ))}
                    </div>
                  )}
                </Row>
                <Row group label="Ports" hint="Forwarded from this computer into the VM: 8080, or host:guest such as 5433:5432.">
                  <Chips values={st.ports ?? []} onChange={up("ports")} placeholder="8080" />
                </Row>
              </TabsContent>

              <TabsContent value="vm" className="space-y-4">
                <Row label="Lifecycle" hint="resident: starts with up · on-demand: starts when a task arrives · ephemeral: a fresh VM per task">
                  <Choice value={st.lifecycle} onChange={up("lifecycle")} options={LIFECYCLE} />
                </Row>
                <Row label="Inbound" hint="auto: tasks are typed in unless you're at it · ask: wait for you while you're at it · queue: only once you've left">
                  <Choice value={st.inbound} onChange={up("inbound")} options={INBOUND} />
                </Row>
                <Row label="Idle timeout" hint="Stop it after this long idle, e.g. 30m (on-demand agents).">
                  <Input value={st.idle_timeout} onChange={(e) => up("idle_timeout")(e.target.value)} placeholder="off" />
                </Row>
                <Row label="Approve tasks" hint="true: every task sent to it waits for you in Messages.">
                  <Choice value={st.approval} onChange={up("approval")} options={APPROVAL} />
                </Row>
                <Row label="CPUs">
                  <Input value={st.cpus} onChange={(e) => up("cpus")(e.target.value)} placeholder="default" />
                </Row>
                <Row label="Memory" hint="VM memory in MiB, e.g. 8192">
                  <Input value={st.memory} onChange={(e) => up("memory")(e.target.value)} placeholder="default" />
                </Row>
                <Row label="Setup" hint="Shell commands run once, as root, when its template is built (debian:trixie). One per line.">
                  <Textarea value={init} onChange={(e) => setInit(e.target.value)} rows={4} className="font-mono text-xs" />
                </Row>
              </TabsContent>
            </Tabs>
          )}
          {err && <p className="mt-4 text-sm whitespace-pre-wrap text-red-300 select-text">{err}</p>}
        </div>
        <SheetFooter>
          <Button onClick={save} disabled={busy || !st || st.remote}>
            {busy && <Loader2 className="animate-spin" />} Save
          </Button>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  );
}

// Chips edits a list of short strings: Enter adds what's typed (and a comma
// or, unless spaces, a space splits it), × removes one, Backspace in an
// empty input removes the last.
function Chips(p: { values: string[]; onChange: (v: string[]) => void; placeholder?: string; spaces?: boolean }) {
  const [text, setText] = useState("");
  const add = () => {
    const items = text
      .split(p.spaces ? /,/ : /[,\s]+/)
      .map((x) => x.trim())
      .filter((x) => x && !p.values.includes(x));
    if (items.length) p.onChange([...p.values, ...items]);
    setText("");
  };
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Enter" || e.key === "," || (e.key === " " && !p.spaces)) {
      e.preventDefault();
      add();
    } else if (e.key === "Backspace" && !text && p.values.length) {
      p.onChange(p.values.slice(0, -1));
    }
  };
  return (
    <div className="flex min-h-8 flex-wrap items-center gap-1 rounded-lg border border-input px-1.5 py-1 focus-within:border-ring focus-within:ring-3 focus-within:ring-ring/50 dark:bg-input/30">
      {p.values.map((v) => (
        <span key={v} className="flex items-center gap-1 rounded-md bg-muted px-1.5 py-0.5 font-mono text-xs">
          {v}
          <button type="button" aria-label={"Remove " + v} className="text-muted-foreground hover:text-foreground" onClick={() => p.onChange(p.values.filter((x) => x !== v))}>
            <X className="size-3" />
          </button>
        </span>
      ))}
      <input
        value={text}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={onKey}
        onBlur={add}
        placeholder={p.values.length ? "" : p.placeholder}
        className="min-w-28 flex-1 bg-transparent px-1 font-mono text-xs outline-none placeholder:text-muted-foreground"
      />
    </div>
  );
}

// McpCard edits one MCP server: its name, then a command run in the VM or
// a URL, and its environment.
function McpCard({ m, onChange, onRemove }: { m: MCPServer; onChange: (m: MCPServer) => void; onRemove: () => void }) {
  const [kind, setKind] = useState<"command" | "url">(m.url ? "url" : "command");
  const [cmd, setCmd] = useState(joinArgs(m.command ?? []));
  const [env, setEnv] = useState(
    Object.entries(m.env ?? {})
      .map(([k, v]) => `${k}=${v}`)
      .join("\n"),
  );
  const setEnvText = (t: string) => {
    setEnv(t);
    const out: Record<string, string> = {};
    for (const line of t.split("\n")) {
      const i = line.indexOf("=");
      if (i > 0) out[line.slice(0, i).trim()] = line.slice(i + 1).trim();
    }
    onChange({ ...m, env: out });
  };
  const pick = (k: "command" | "url") => {
    setKind(k);
    onChange(k === "url" ? { ...m, command: [], url: m.url } : { ...m, url: "", command: splitArgs(cmd) });
  };
  return (
    <div className="space-y-2 rounded-lg border border-border/60 p-3">
      <div className="flex items-center gap-2">
        <Input value={m.name} onChange={(e) => onChange({ ...m, name: e.target.value })} placeholder="name, e.g. github" className="max-w-52" aria-label="Server name" />
        <div className="flex overflow-hidden rounded-md border border-border text-xs">
          {(["command", "url"] as const).map((k) => (
            <button
              type="button"
              key={k}
              onClick={() => pick(k)}
              className={cn("px-2.5 py-1", kind === k ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:text-foreground")}
            >
              {k === "command" ? "Command" : "URL"}
            </button>
          ))}
        </div>
        <Button variant="ghost" size="icon-sm" className="ml-auto text-muted-foreground" aria-label="Remove this server" onClick={onRemove}>
          <Trash2 />
        </Button>
      </div>
      {kind === "command" ? (
        <Input
          value={cmd}
          onChange={(e) => {
            setCmd(e.target.value);
            onChange({ ...m, command: splitArgs(e.target.value), url: "" });
          }}
          placeholder="npx -y @modelcontextprotocol/server-github"
          className="font-mono text-xs"
          aria-label="Command"
        />
      ) : (
        <Input
          value={m.url}
          onChange={(e) => onChange({ ...m, url: e.target.value, command: [] })}
          placeholder="https://mcp.example.com/mcp"
          className="font-mono text-xs"
          aria-label="URL"
        />
      )}
      <Textarea
        value={env}
        onChange={(e) => setEnvText(e.target.value)}
        rows={2}
        placeholder="Environment (optional): one KEY=value a line, as the server sees it in the VM"
        className="font-mono text-xs"
        aria-label="Environment"
      />
    </div>
  );
}

// splitArgs splits a command line on spaces, keeping "quoted" or 'quoted'
// words whole.
export function splitArgs(s: string): string[] {
  const out: string[] = [];
  let cur = "";
  let q: string | null = null;
  let word = false;
  for (const ch of s) {
    if (q) {
      if (ch === q) q = null;
      else cur += ch;
    } else if (ch === '"' || ch === "'") {
      q = ch;
      word = true;
    } else if (/\s/.test(ch)) {
      if (word) out.push(cur);
      cur = "";
      word = false;
    } else {
      cur += ch;
      word = true;
    }
  }
  if (word) out.push(cur);
  return out;
}

function joinArgs(a: string[]): string {
  return a.map((x) => (x === "" || /[\s"']/.test(x) ? `"${x.replace(/"/g, '\\"')}"` : x)).join(" ");
}
