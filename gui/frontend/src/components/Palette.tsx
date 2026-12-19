import {
  Pause,
  Play,
  RotateCw,
} from "lucide-react";
import { ActivityIcon, AddMachineIcon, AddProjectIcon, AgentWindowIcon, MachineIcon, MessagesIcon, PeersIcon, ShellIcon } from "@/components/icons";
import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandShortcut,
} from "@/components/ui/command";
import { cn } from "@/lib/utils";
import { dot, groups, status, tone } from "@/lib/agents";
import { Svc } from "@/lib/api";
import { act } from "@/lib/act";
import { label } from "@/lib/keys";
import { agents, selectWindow, set, show, useStore } from "@/lib/store";
import { agentActions } from "./AgentMenu";
import { focusTerminal } from "./TermArea";

// Palette is ⌘K: go to any agent or window, or do something.
export function Palette() {
  const open = useStore((s) => s.palette);
  const list = useStore((s) => agents(s));
  const windows = useStore((s) => s.windows);
  const view = useStore((s) => s.view);
  const paused = useStore((s) => !!s.snap?.paused?.all);
  const here =
    view.kind === "agent"
      ? list.find((a) => a.address === view.agent)
      : undefined;

  const close = () => {
    set({ palette: false });
    requestAnimationFrame(focusTerminal);
  };
  const run = (f: () => void) => () => {
    set({ palette: false });
    f();
  };

  return (
    <CommandDialog
      open={open}
      onOpenChange={(v) => (v ? set({ palette: true }) : close())}
      title="Go to"
      description="Agents, windows and actions"
    >
      <Command>
        <CommandInput placeholder="Go to an agent or window, or do something…" />
        <CommandList>
          <CommandEmpty>Nothing matches.</CommandEmpty>
          <CommandGroup heading="Agents">
            {groups(list).flatMap((g) =>
              g.agents.map((a) => (
                <CommandItem
                  key={a.address}
                  value={`agent ${a.name} ${g.host} ${a.state}`}
                  onSelect={run(() =>
                    show({ kind: "agent", agent: a.address }),
                  )}
                >
                  <span className={cn("size-2 rounded-full", dot[tone(a)])} />
                  {a.name}
                  {g.host && (
                    <span className="text-muted-foreground">on {g.host}</span>
                  )}
                  <CommandShortcut className="tracking-normal">
                    {a.attention || status(a)}
                  </CommandShortcut>
                </CommandItem>
              )),
            )}
          </CommandGroup>
          {Object.keys(windows).length > 0 && (
            <CommandGroup heading="Windows">
              {Object.entries(windows).flatMap(([name, ws]) =>
                ws.map((w) => (
                  <CommandItem
                    key={name + w.id}
                    value={`window ${name} ${w.label || "shell"}`}
                    onSelect={run(() => selectWindow(name, w.id))}
                  >
                    {w.agent ? <AgentWindowIcon /> : <ShellIcon />}
                    {name} <span className="text-muted-foreground">›</span>{" "}
                    {w.label || (w.agent ? "agent" : "shell")}
                  </CommandItem>
                )),
              )}
            </CommandGroup>
          )}
          {here && (
            <CommandGroup heading={here.name}>
              {agentActions(here)
                .filter((it) => it !== "-")
                .map((it: any) => (
                  <CommandItem
                    key={it.text}
                    value={`${here.name} ${it.text}`}
                    onSelect={run(it.run)}
                  >
                    {it.icon}
                    {it.text.replace(/…$/, "")} {here.name}
                    {it.keys && <CommandShortcut>{it.keys}</CommandShortcut>}
                  </CommandItem>
                ))}
            </CommandGroup>
          )}
          <CommandGroup heading="agentyard">
            <CommandItem
              value="messages tasks approvals"
              onSelect={run(() => show({ kind: "messages" }))}
            >
              <MessagesIcon /> Messages{" "}
              <CommandShortcut>{label("view-messages")}</CommandShortcut>
            </CommandItem>
            <CommandItem
              value="activity events log progress"
              onSelect={run(() => show({ kind: "activity" }))}
            >
              <ActivityIcon /> Activity{" "}
              <CommandShortcut>{label("view-activity")}</CommandShortcut>
            </CommandItem>
            <CommandItem
              value="peers who may message whom"
              onSelect={run(() => show({ kind: "peers" }))}
            >
              <PeersIcon /> Peers
            </CommandItem>
            <CommandItem value="machines hosts remotes ssh" onSelect={run(() => show({ kind: "machines" }))}>
              <MachineIcon /> Machines
            </CommandItem>
            <CommandItem value="add a machine host remote ssh devbox" onSelect={run(() => set({ machineAdd: {} }))}>
              <AddMachineIcon /> Add a machine…
            </CommandItem>
            <CommandItem
              value="add a project folder"
              onSelect={run(() => set({ addOpen: true, addHost: "" }))}
            >
              <AddProjectIcon /> Add a project…{" "}
              <CommandShortcut>{label("add-project")}</CommandShortcut>
            </CommandItem>
            <CommandItem
              value="start resident agents up"
              onSelect={run(() =>
                act(
                  "Starting the resident agents",
                  () => Svc.Start(null),
                  () => "started",
                ),
              )}
            >
              <Play /> Start the resident agents
            </CommandItem>
            {paused ? (
              <CommandItem
                value="resume delivery"
                onSelect={run(() =>
                  act(
                    "Resuming delivery",
                    () => Svc.Resume(""),
                    () => "delivery resumed",
                  ),
                )}
              >
                <Play /> Resume all delivery
              </CommandItem>
            ) : (
              <CommandItem
                value="pause delivery"
                onSelect={run(() =>
                  act(
                    "Pausing delivery",
                    () => Svc.Pause(""),
                    () => "delivery paused",
                  ),
                )}
              >
                <Pause /> Pause all delivery
              </CommandItem>
            )}
            <CommandItem
              value="restart daemon"
              onSelect={run(() =>
                act(
                  "Restarting the daemon",
                  () => Svc.RestartDaemon(),
                  (m) => m,
                ),
              )}
            >
              <RotateCw /> Restart the daemon
            </CommandItem>
          </CommandGroup>
        </CommandList>
      </Command>
    </CommandDialog>
  );
}
