import { ExternalLink, Network, Plus, Unplug } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { act } from "@/lib/act";
import { Svc, type Port, type TabInfo } from "@/lib/api";
import { addPortToSettings, agent, refreshTabState, setTabState, useStore } from "@/lib/store";

// TabProgress is a program's progress bar (OSC 9;4) along the bottom of
// its tab: a share of it, or moving when the program gave none; red for
// an error, amber while paused.
export function TabProgress({ t }: { t?: TabInfo }) {
  const p = t?.progress;
  if (!p) return null;
  const pct = p.percent >= 0 ? Math.max(2, Math.min(100, p.percent)) : 100;
  const color = p.state === "error" ? "bg-red-500" : p.state === "pause" ? "bg-amber-500" : "bg-sky-500";
  return (
    <span className="pointer-events-none absolute inset-x-1.5 bottom-0 h-0.5 overflow-hidden rounded-full bg-foreground/10">
      <span
        className={cn("block h-full rounded-full transition-[width] duration-300", color, p.percent < 0 && p.state !== "error" && "animate-pulse")}
        style={{ width: pct + "%" }}
      />
    </span>
  );
}

// progressText is what the tab's tooltip says of its progress.
export function progressText(t?: TabInfo): string {
  const p = t?.progress;
  if (!p) return "";
  const pct = p.percent >= 0 ? ` ${p.percent}%` : "";
  return p.state === "error" ? `failed${pct}` : p.state === "pause" ? `paused${pct}` : p.percent >= 0 ? `${p.percent}% done` : "working";
}

// where is where the port listens, for people.
function where(p: Port, iso: string, host: string): string {
  const sandbox = iso === "devcontainer" ? "its container" : iso === "gvisor" ? "its sandbox" : "its VM";
  if (p.sandbox) return host ? `in ${sandbox} on ${host}` : `in ${sandbox}`;
  return host ? `on ${host}` : "on this computer";
}

// PortsButton is the agent's listening ports, in its header: open one in
// the browser, forward it here, stop a forward, or add it to the agent's
// settings. It shows only while something listens.
export function PortsButton({ name }: { name: string }) {
  const a = useStore((s) => agent(name, s));
  const ts = useStore((s) => s.tabState[name]);
  const ports = ts?.ports ?? [];
  if (!a || !ts || !ts.running || ports.length === 0) return null;
  const host = ts.host ?? "";
  const forwarded = ports.filter((p) => p.forward && !p.forward.error).length;
  const failed = ports.some((p) => p.forward?.error);
  const forward = (p: Port) =>
    act(`Forwarding port ${p.port}`, async () => setTabState(name, await Svc.Forward(name, p.port)));
  const unforward = (p: Port) =>
    act(`Closing the forward of port ${p.port}`, async () => setTabState(name, await Svc.Unforward(name, p.port)));
  const open = (p: Port) => p.url && act(`Opening ${p.url}`, () => Svc.OpenPort(p.url!));
  const setAuto = (on: boolean) =>
    act(on ? "Forwarding ports by themselves" : "Asking before forwarding ports", async () => {
      await Svc.SetAutoForward(on);
      await refreshTabState(name);
    });
  return (
    <Popover>
      <Tooltip>
        <TooltipTrigger
          render={
            <PopoverTrigger
              render={
                <Button variant="ghost" size="sm" aria-label="Ports" className={cn("h-7 gap-1 px-2 text-xs text-muted-foreground", failed && "text-red-700 dark:text-red-400")} />
              }
            />
          }
        >
          <Network className="size-3.5" />
          {ports.length}
        </TooltipTrigger>
        <TooltipContent>
          {ports.length === 1 ? "1 port" : `${ports.length} ports`} its programs listen on
          {forwarded ? `, ${forwarded} forwarded here` : ""}
        </TooltipContent>
      </Tooltip>
      <PopoverContent align="end" className="w-96 gap-0 p-0">
        <div className="border-b px-3 py-2 text-xs font-medium">Ports {a.name}'s programs listen on</div>
        <ul className="max-h-80 divide-y overflow-y-auto">
          {ports.map((p) => (
            <PortRow key={p.port} p={p} iso={ts.isolation} host={host} onForward={forward} onUnforward={unforward} onOpen={open} onAdd={() => addPortToSettings(name, p.port)} />
          ))}
        </ul>
        <label className="flex items-start gap-2.5 border-t px-3 py-2.5 text-xs">
          <Switch checked={ts.auto_forward} onCheckedChange={setAuto} className="mt-0.5" />
          <span className="text-muted-foreground">
            <span className="font-medium text-foreground">Forward ports by themselves</span>
            <br />
            An agent on another machine: a port that machine can already reach comes to this computer's localhost when it opens. A port only inside a sandbox always waits for
            your click. For every agent (mesh.yaml defaults.forward_ports).
          </span>
        </label>
      </PopoverContent>
    </Popover>
  );
}

function PortRow({
  p,
  iso,
  host,
  onForward,
  onUnforward,
  onOpen,
  onAdd,
}: {
  p: Port;
  iso: string;
  host: string;
  onForward: (p: Port) => void;
  onUnforward: (p: Port) => void;
  onOpen: (p: Port) => void;
  onAdd: () => void;
}) {
  const f = p.forward;
  let status: string;
  if (f?.error) status = "forward failed: " + f.error;
  else if (f && !f.local) status = "forwarding…";
  else if (f) status = `forwarded to localhost:${f.local}${f.auto ? ", by itself" : ""}`;
  else if (p.reach === "local") status = p.url ? "on " + p.url.replace(/^https?:\/\//, "") : "on localhost";
  else if (p.reach === "forward") status = p.sandbox && !p.published ? "only inside: forward it, or add it to its ports" : "not forwarded here";
  else status = `bound to ${p.address}: a forward can't reach it`;
  return (
    <li className="flex items-center gap-2 px-3 py-2">
      <div className="min-w-0 flex-1">
        <div className="flex items-baseline gap-1.5">
          <span className="font-mono text-sm">{p.port}</span>
          {p.process && <span className="truncate text-xs text-muted-foreground">{p.process}</span>}
          <span className="truncate text-[11px] text-muted-foreground/70">{where(p, iso, host)}</span>
        </div>
        <div className={cn("truncate text-[11px]", f?.error ? "text-red-700 dark:text-red-400" : "text-muted-foreground")} title={status}>
          {status}
        </div>
      </div>
      {p.url && !f?.error && (
        <Button size="icon-sm" variant="ghost" aria-label={`Open ${p.url}`} title={`Open ${p.url} in your browser`} onClick={() => onOpen(p)}>
          <ExternalLink />
        </Button>
      )}
      {f && (
        <Button size="icon-sm" variant="ghost" aria-label="Stop forwarding" title="Stop forwarding it here" onClick={() => onUnforward(p)}>
          <Unplug />
        </Button>
      )}
      {(!f || f.error) && p.reach === "forward" && (
        <Button size="xs" variant="outline" onClick={() => onForward(p)} title={`Forward it to localhost here, now: no restart${p.sandbox && !p.published ? ", nothing in its settings changes" : ""}`}>
          {f?.error ? "Retry" : "Forward"}
        </Button>
      )}
      {p.sandbox && !p.published && (
        <Button size="icon-sm" variant="ghost" aria-label="Add to its ports" title="Add it to the agent's ports setting: published for good after a restart" onClick={onAdd}>
          <Plus />
        </Button>
      )}
    </li>
  );
}
