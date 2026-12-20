// McpServers edits an agent's own MCP servers: each a name, then a
// command it runs or a URL it reaches, and the server's environment.
import { useRef, useState } from "react";
import { Globe, Plug, Plus, SquareTerminal, Trash2, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import type { MCPServer } from "@/lib/api";

const tog = "text-muted-foreground data-pressed:bg-accent data-pressed:text-foreground";

// Each card keeps what's being typed in it, so it's keyed by an id of its
// own, not its place: removing a server mustn't hand its card (and its
// half-typed command) to the server after it. The ids live here, beside
// the list, and never reach the settings saved.
let nextId = 0;

export function McpServers({ value, onChange, where }: { value: MCPServer[]; onChange: (v: MCPServer[]) => void; where: string }) {
  const ids = useRef<number[]>([]);
  // A list from elsewhere (the sheet opened for another agent): new cards.
  if (ids.current.length !== value.length) ids.current = value.map(() => nextId++);
  const remove = (i: number) => {
    ids.current = ids.current.filter((_, j) => j !== i);
    onChange(value.filter((_, j) => j !== i));
  };
  const add = () => {
    ids.current = [...ids.current, nextId++];
    onChange([...value, { name: "", command: [], url: "", env: {} }]);
  };
  return (
    <div className="space-y-2">
      {value.length === 0 && (
        <div className="flex flex-col items-center gap-1 rounded-lg border border-dashed border-border py-5 text-center text-xs text-muted-foreground">
          <Plug className="size-5" />
          No servers of its own yet: the repo's .mcp.json and agentyard's own still apply.
        </div>
      )}
      {value.map((m, i) => (
        <McpCard
          key={ids.current[i]}
          m={m}
          where={where}
          onChange={(v) => onChange(value.map((x, j) => (j === i ? v : x)))}
          onRemove={() => remove(i)}
        />
      ))}
      <Button type="button" variant="outline" size="sm" onClick={add}>
        <Plus /> Add a server
      </Button>
    </div>
  );
}

function McpCard({ m, onChange, onRemove, where }: { m: MCPServer; onChange: (m: MCPServer) => void; onRemove: () => void; where: string }) {
  const [kind, setKind] = useState<"command" | "url">(m.url ? "url" : "command");
  const [cmd, setCmd] = useState(joinArgs(m.command ?? []));
  // Rows keep their order (and a half-typed one) while they're edited;
  // the server gets those with a name.
  const [env, setEnv] = useState<[string, string][]>(Object.entries(m.env ?? {}).map(([k, v]) => [k, v ?? ""]));
  const putEnv = (rows: [string, string][]) => {
    setEnv(rows);
    const out: Record<string, string> = {};
    for (const [k, v] of rows) if (k.trim()) out[k.trim()] = v;
    onChange({ ...m, env: out });
  };
  const pick = (k: "command" | "url") => {
    setKind(k);
    onChange(k === "url" ? { ...m, command: [], url: m.url } : { ...m, url: "", command: splitArgs(cmd) });
  };
  return (
    <div className="space-y-2.5 rounded-lg border border-border/70 bg-muted/20 p-3">
      <div className="flex items-center gap-2">
        <Plug className="size-4 shrink-0 text-muted-foreground" />
        <Input value={m.name} onChange={(e) => onChange({ ...m, name: e.target.value })} placeholder="name, e.g. github" className="h-7 max-w-48" aria-label="Server name" />
        <ToggleGroup
          value={[kind]}
          onValueChange={(v) => v[0] && pick(v[0] as "command" | "url")}
          variant="outline"
          size="sm"
          spacing={0}
          aria-label="Command or URL"
        >
          <ToggleGroupItem value="command" aria-label="A command" className={tog}>
            <SquareTerminal /> Command
          </ToggleGroupItem>
          <ToggleGroupItem value="url" aria-label="A URL" className={tog}>
            <Globe /> URL
          </ToggleGroupItem>
        </ToggleGroup>
        <Button type="button" variant="ghost" size="icon-sm" className="ml-auto text-muted-foreground" aria-label="Remove this server" title="Remove this server" onClick={onRemove}>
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
      <div className="space-y-1">
        {env.map(([k, v], i) => (
          <div key={i} className="flex items-center gap-1.5">
            <Input
              value={k}
              onChange={(e) => putEnv(env.map((r, j) => (j === i ? [e.target.value, r[1]] : r)))}
              placeholder="NAME"
              className="h-7 w-40 font-mono text-xs"
              aria-label="Variable name"
            />
            <span className="text-muted-foreground">=</span>
            <Input
              value={v}
              onChange={(e) => putEnv(env.map((r, j) => (j === i ? [r[0], e.target.value] : r)))}
              placeholder="value"
              className="h-7 flex-1 font-mono text-xs"
              aria-label="Value"
            />
            <Button type="button" variant="ghost" size="icon-xs" aria-label="Remove this variable" onClick={() => putEnv(env.filter((_, j) => j !== i))}>
              <X />
            </Button>
          </div>
        ))}
        <Button type="button" variant="ghost" size="xs" className="text-muted-foreground" onClick={() => setEnv([...env, ["", ""]])}>
          <Plus /> Environment variable
        </Button>
        {env.length > 0 && <p className="text-[11px] text-muted-foreground">As the server sees them, {where}.</p>}
      </div>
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
