import { useState } from "react";
import { defaultFilter } from "cmdk";
import { AgentWindowIcon, MachineIcon, ShellIcon } from "@/components/icons";
import { Command, CommandDialog, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList, CommandShortcut } from "@/components/ui/command";
import { cn } from "@/lib/utils";
import { dot, groups, status, tone } from "@/lib/agents";
import { label } from "@/lib/keys";
import type { Agent } from "@/lib/api";
import { agents, selectWindow, set, show, subtitle, useStore } from "@/lib/store";
import { focusTerminal } from "./TermArea";

// AgentSwitcher is ⌘L: go to an agent, the running ones first, or (once
// you type) to one of their windows. Commands are ⌘K's.
export function AgentSwitcher() {
  const open = useStore((s) => s.switcher);
  const list = useStore((s) => agents(s));
  const windows = useStore((s) => s.windows);
  const view = useStore((s) => s.view);
  const [q, setQ] = useState("");
  // However it closed (⌘L again, ⌘K, a choice), it opens empty next time.
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    if (!open) setQ("");
  }
  const current = view.kind === "agent" ? view.agent : "";
  // Running, then not: each in the sidebar's order (this computer's, then
  // each machine's). Typing ranks by the match, ties in that order, and the
  // group with the best match comes first: Enter goes to it.
  const search = q.trim();
  const all = groups(list).flatMap((g) => g.agents);
  const found = ranked([...all.filter((a) => a.running), ...all.filter((a) => !a.running)], search, agentValue);
  const by = [
    { heading: "Running", agents: found.filter((a) => a.running) },
    { heading: "Not running", agents: found.filter((a) => !a.running) },
  ].filter((g) => g.agents.length);
  if (found[0] && !found[0].running) by.reverse();
  const wins = search ? ranked(Object.entries(windows).flatMap(([name, ws]) => ws.map((w) => ({ name, w }))), search, ({ name, w }) => windowValue(name, w.label, w.id)) : [];

  const close = () => {
    set({ switcher: false });
    setQ("");
    requestAnimationFrame(focusTerminal);
  };
  const go = (f: () => void) => () => {
    set({ switcher: false });
    setQ("");
    f();
  };

  return (
    <CommandDialog open={open} onOpenChange={(v) => (v ? set({ switcher: true }) : close())} title="Agents" description="Go to an agent or one of its windows">
      <Command shouldFilter={false}>
        <CommandInput placeholder="Go to an agent…" value={q} onValueChange={setQ} />
        <CommandList>
          <CommandEmpty>No agent matches.</CommandEmpty>
          {by.map((g) => (
            <CommandGroup key={g.heading} heading={by.length > 1 ? g.heading : "Agents"}>
              {g.agents.map((a) => (
                <CommandItem key={a.address} value={agentValue(a)} onSelect={go(() => show({ kind: "agent", agent: a.address }))}>
                  <span className={cn("size-2 shrink-0 rounded-full", dot[tone(a)])} />
                  <span className={cn(a.address === current && "font-medium")}>{a.name}</span>
                  {a.address === current && <span className="text-xs text-muted-foreground">here</span>}
                  {a.host && (
                    <span className="flex shrink-0 items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground" title={`It runs on ${a.host}, over ssh`}>
                      <MachineIcon className="size-3" /> {a.host}
                    </span>
                  )}
                  {(a.description || a.kind === "orchestrator") && <span className="min-w-0 truncate text-xs text-muted-foreground">{subtitle(a)}</span>}
                  <CommandShortcut className="tracking-normal">{a.attention || status(a)}</CommandShortcut>
                </CommandItem>
              ))}
            </CommandGroup>
          ))}
          {wins.length > 0 && (
            <CommandGroup heading="Windows">
              {wins.map(({ name, w }) => (
                // The id too: cmdk picks by value, and two shells can
                // share a label.
                <CommandItem key={`${name}/${w.id}`} value={windowValue(name, w.label, w.id)} onSelect={go(() => selectWindow(name, w.id))}>
                  {w.agent ? <AgentWindowIcon /> : <ShellIcon />}
                  {name} <span className="text-muted-foreground">›</span> {w.label || (w.agent ? "agent" : "shell")}
                </CommandItem>
              ))}
            </CommandGroup>
          )}
        </CommandList>
        <div className="flex items-center gap-3 border-t border-border/60 px-3 py-2 text-[11px] text-muted-foreground">
          <span>↵ go to</span>
          <span>type to find a window too</span>
          <span className="ml-auto">{label("palette")} commands</span>
        </div>
      </Command>
    </CommandDialog>
  );
}

// agentValue and windowValue are what a search matches: cmdk picks by them
// too.
function agentValue(a: Agent): string {
  return `${a.name} ${a.host ?? ""} ${a.state} ${a.kind} ${a.description ?? ""}`;
}

function windowValue(agent: string, label: string, id: string): string {
  return `window ${agent} ${label || "shell"} ${id}`;
}

// ranked keeps what matches the search, best first (cmdk's own scoring;
// it only ranks within a group, and leaves its order behind when the
// search is cleared); ties keep their order. All of it, unsearched.
function ranked<T>(xs: T[], search: string, value: (x: T) => string): T[] {
  if (!search) return xs;
  return xs
    .map((x) => ({ x, score: defaultFilter(value(x), search) }))
    .filter((r) => r.score > 0)
    .sort((a, b) => b.score - a.score)
    .map((r) => r.x);
}
