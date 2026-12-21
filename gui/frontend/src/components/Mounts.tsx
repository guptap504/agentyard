// Mounts edits the folders of an agent's machine shared into its sandbox:
// each a folder there, the path it appears at inside, and whether the
// agent may change it (read-only by default).
import { useRef } from "react";
import { ArrowRight, FolderOpen, FolderPlus, KeyRound, PenLine, Plus, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Svc, errText, type Mount } from "@/lib/api";
import { Note } from "./fields";

// The sandbox's own paths (config.ReservedMountPaths, with the paths the
// harnesses reserve from the machine): the first ones, up to
// /agentyard-rex, are agentyard's mounts, which a folder can't go inside
// either.
const reserved = (harness: string[]) => [
  ...["/workspace", "/state", "/peers", "/out", "/opt/agentyard", "/opt/agentyard-trust", "/opt/layers"],
  ...harness,
  "/agentyard-rex",
  ...["/", "/bin", "/boot", "/dev", "/etc", "/home", "/home/agent", "/lib", "/lib64", "/opt", "/proc", "/root", "/run", "/sbin", "/sys", "/tmp", "/usr", "/var"],
];

// atProblem is config.MountAtProblem, said shorter.
export function atProblem(at: string, harness: string[] = []): string {
  const RESERVED = reserved(harness);
  const OWN = 8 + harness.length;
  if (!at) return "";
  if (!at.startsWith("/")) return "an absolute path, such as /data";
  if (/[\\:\0]/.test(at) || at.split("/").includes("..")) return "no \\, : or ..";
  const p = at.replace(/\/+/g, "/").replace(/(.)\/$/, "$1");
  for (const [i, r] of RESERVED.entries()) {
    if (p === r) return `${r} is the sandbox's own`;
    if (i < OWN && p.startsWith(r + "/")) return `inside ${r}, agentyard's own`;
    if (r !== "/" && r.startsWith(p + "/")) return `it would hide ${r}`;
  }
  return "";
}

// Folders that hold logins and keys: sharing one hands them to the agent.
const SECRET = /(^|[\\/])(\.ssh|\.aws|\.gnupg|\.kube|\.docker|\.azure|\.netrc|\.config[\\/](gh|gcloud)|Library[\\/]Keychains)([\\/]|$)/;

const base = (p: string) => p.replace(/[\\/]+$/, "").split(/[\\/]/).pop()?.replace(/^\./, "") || "data";

// Each row is keyed by an id of its own, as McpServers' cards are.
let nextId = 0;

export function Mounts({ value, onChange, where, harnessMounts = [] }: { value: Mount[]; onChange: (v: Mount[]) => void; where: string; harnessMounts?: string[] }) {
  const ids = useRef<number[]>([]);
  if (ids.current.length !== value.length) ids.current = value.map(() => nextId++);
  const put = (i: number, m: Mount) => onChange(value.map((x, j) => (j === i ? m : x)));
  const remove = (i: number) => {
    ids.current = ids.current.filter((_, j) => j !== i);
    onChange(value.filter((_, j) => j !== i));
  };
  const add = (m: Mount) => {
    ids.current = [...ids.current, nextId++];
    onChange([...value, m]);
  };
  const local = where === "";
  const choose = async (i?: number) => {
    try {
      const p = await Svc.PickFolder();
      if (!p) return;
      if (i === undefined) add({ path: p, at: "/mnt/" + base(p), writable: false });
      else put(i, { ...value[i], path: p, at: value[i].at || "/mnt/" + base(p) });
    } catch (e) {
      console.warn(errText(e));
    }
  };
  const dup = (at: string, i: number) => !!at && value.some((m, j) => j !== i && m.at === at);
  const secret = value.filter((m) => SECRET.test(m.path));
  const writable = value.some((m) => m.writable);
  return (
    <div className="space-y-2">
      {value.length === 0 && (
        <div className="flex flex-col items-center gap-1 rounded-lg border border-dashed border-border py-4 text-center text-xs text-muted-foreground">
          <FolderPlus className="size-5" />
          None yet: it sees only its own project, and the projects it reads.
        </div>
      )}
      {value.map((m, i) => {
        const bad = atProblem(m.at, harnessMounts) || (dup(m.at, i) ? "another folder is mounted here" : "");
        return (
          <div key={ids.current[i]} className="space-y-1 rounded-lg border border-border p-2">
            <div className="flex items-center gap-1.5">
              <Input
                value={m.path}
                onChange={(e) => put(i, { ...m, path: e.target.value })}
                placeholder={local ? "~/data" : `a folder on ${where}`}
                aria-label="Folder on this machine"
                className="h-8 min-w-0 flex-1 font-mono text-xs"
                spellCheck={false}
              />
              {local && (
                <Button type="button" variant="ghost" size="icon-sm" onClick={() => void choose(i)} aria-label="Choose the folder" title="Choose the folder">
                  <FolderOpen />
                </Button>
              )}
              <ArrowRight className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
              <Input
                value={m.at}
                onChange={(e) => put(i, { ...m, at: e.target.value })}
                placeholder="/data"
                aria-label="Where it appears in the sandbox"
                aria-invalid={bad ? true : undefined}
                className="h-8 w-40 font-mono text-xs"
                spellCheck={false}
              />
              <label className="flex shrink-0 items-center gap-1 text-xs text-muted-foreground" title="Let the agent change files in it">
                <Switch size="sm" checked={m.writable} onCheckedChange={(v) => put(i, { ...m, writable: v })} aria-label="Writable" />
                {m.writable ? "writable" : "read-only"}
              </label>
              <Button type="button" variant="ghost" size="icon-sm" onClick={() => remove(i)} aria-label="Remove the folder" title="Remove">
                <Trash2 />
              </Button>
            </div>
            {bad && <div className="pl-1 text-xs text-destructive">At {m.at}: {bad}.</div>}
          </div>
        );
      })}
      <div className="flex gap-2">
        {local && (
          <Button type="button" variant="outline" size="sm" onClick={() => void choose()}>
            <FolderOpen /> Choose a folder…
          </Button>
        )}
        <Button type="button" variant={local ? "ghost" : "outline"} size="sm" onClick={() => add({ path: "", at: "", writable: false })}>
          <Plus /> {local ? "Type a path" : "Add a folder"}
        </Button>
      </div>
      {secret.length > 0 && (
        <Note tone="danger" icon={KeyRound} title={`${secret.map((m) => m.path).join(", ")} ${secret.length > 1 ? "hold" : "holds"} credentials`}>
          The agent can read every key and token in it, and send them anywhere its network allows. agentyard keeps its own logins out of
          sandboxes; this hands yours in.
        </Note>
      )}
      {writable && (
        <Note tone="warn" icon={PenLine} title="Writable folders are your own files">
          The agent can change or delete what's in them. They're outside its project, so git and its checkpoints don't cover them.
        </Note>
      )}
    </div>
  );
}
