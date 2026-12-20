import { useState } from "react";
import { AgentWindowIcon, MachineIcon, ShellIcon } from "@/components/icons";
import { Command, CommandDialog, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList, CommandShortcut } from "@/components/ui/command";
import { cn } from "@/lib/utils";
import { dot, groups, status, tone } from "@/lib/agents";
import { label } from "@/lib/keys";
import { agents, selectWindow, set, show, subtitle, useStore } from "@/lib/store";
import { focusTerminal } from "./TermArea";

// AgentSwitcher is ⌘L: go to an agent, by machine, or (once you type) to
// one of their windows. Commands are ⌘K's.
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
  const by = groups(list);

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
      <Command>
        <CommandInput placeholder="Go to an agent…" value={q} onValueChange={setQ} />
        <CommandList>
          <CommandEmpty>No agent matches.</CommandEmpty>
          {by.map((g) => (
            <CommandGroup key={g.host} heading={by.length > 1 ? g.host || "This computer" : "Agents"}>
              {g.agents.map((a) => (
                <CommandItem key={a.address} value={`${a.name} ${g.host} ${a.state} ${a.kind} ${a.description ?? ""}`} onSelect={go(() => show({ kind: "agent", agent: a.address }))}>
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
          {q.trim() !== "" && Object.keys(windows).length > 0 && (
            <CommandGroup heading="Windows">
              {Object.entries(windows).flatMap(([name, ws]) =>
                ws.map((w) => (
                  // The id too: cmdk picks by value, and two shells can
                  // share a label.
                  <CommandItem key={`${name}/${w.id}`} value={`window ${name} ${w.label || "shell"} ${w.id}`} onSelect={go(() => selectWindow(name, w.id))}>
                    {w.agent ? <AgentWindowIcon /> : <ShellIcon />}
                    {name} <span className="text-muted-foreground">›</span> {w.label || (w.agent ? "agent" : "shell")}
                  </CommandItem>
                )),
              )}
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
