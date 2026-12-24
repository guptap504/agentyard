import {
  FileCode,
  Keyboard,
  Monitor,
  Moon,
  PenTool,
  Pause,
  Play,
  Power,
  RotateCw,
  SquareTerminal,
  Sun,
} from "lucide-react";
import { ActivityIcon, AddMachineIcon, AddProjectIcon, AgentIcon, LeadIcon, MachineIcon, MessagesIcon, PeersIcon, UpdateIcon } from "@/components/icons";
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
import { Svc } from "@/lib/api";
import { act } from "@/lib/act";
import { choices, setTermDark, setTheme, useTheme } from "@/lib/theme";
import { label } from "@/lib/keys";
import { agents, canEdit, getState, paneOpen, set, setSidebar, show, useStore } from "@/lib/store";
import { PanelLeft } from "lucide-react";
import { agentActions } from "./AgentMenu";
import { togglePaneTab } from "./AgentView";
import { checkUpdates } from "./Notify";
import { restartToUpdate } from "./UpdateStatus";
import { focusTerminal } from "./TermArea";
import { stopAgentyard } from "./StopAgentyard";

// Palette is ⌘K: do something, to the agent in view or to agentyard.
// Going to an agent or a window is ⌘L's (AgentSwitcher).
export function Palette() {
  const open = useStore((s) => s.palette);
  const sidebarShown = useStore((s) => s.sidebar);
  const residentDown = useStore((s) => agents(s).some((a) => a.lifecycle === "resident" && !a.running && !a.host));
  const list = useStore((s) => agents(s));
  const view = useStore((s) => s.view);
  const paused = useStore((s) => !!s.snap?.paused?.all);
  const updateReady = useStore((s) => (s.snap?.update?.state === "ready" ? s.snap.update.latest : ""));
  const here =
    view.kind === "agent"
      ? list.find((a) => a.address === view.agent)
      : undefined;
  const canvasOpen = useStore((s) => !!here && paneOpen(here.address, "canvas", s));
  const editorOpen = useStore((s) => !!here && paneOpen(here.address, "editor", s));
  const look = useTheme();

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
      title="Commands"
      description="Actions for this agent and for agentyard"
    >
      <Command>
        <CommandInput placeholder={here ? `Do something to ${here.name}, or anything else…` : "Do something…"} />
        <CommandList>
          <CommandEmpty>Nothing matches.</CommandEmpty>
          {here && (
            <CommandGroup heading={here.name}>
              {agentActions(here)
                .filter((it) => it !== "-" && it.text !== "Show") // it's on screen already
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
              {here.kind !== "worker" && (
                <CommandItem value={`${here.name} canvas show hide toggle open close whiteboard excalidraw draw`} onSelect={run(() => togglePaneTab(here.address, "canvas"))}>
                  <PenTool /> Canvas: {canvasOpen ? "hide" : "show"}
                </CommandItem>
              )}
              {canEdit(here) && (
                <CommandItem value={`${here.name} editor show hide toggle open close code files edit`} onSelect={run(() => togglePaneTab(here.address, "editor"))}>
                  <FileCode /> Editor: {editorOpen ? "hide" : "show"}
                </CommandItem>
              )}
            </CommandGroup>
          )}
          <CommandGroup heading="agentyard">
            {updateReady ? (
              <CommandItem value={`restart to update to ${updateReady} install upgrade version new release`} onSelect={run(restartToUpdate)}>
                <UpdateIcon /> Restart to update to {updateReady}
              </CommandItem>
            ) : (
              <CommandItem value="check for updates update upgrade version new release" onSelect={run(checkUpdates)}>
                <UpdateIcon /> Check for updates
              </CommandItem>
            )}
            <CommandItem value="keyboard shortcuts keys help" onSelect={run(() => set({ shortcuts: true }))}>
              <Keyboard /> Keyboard shortcuts
              <CommandShortcut>{label("shortcuts")}</CommandShortcut>
            </CommandItem>
            <CommandItem value="go to an agent switch agents list" onSelect={run(() => set({ switcher: true }))}>
              <AgentIcon /> Go to an agent…
              <CommandShortcut>{label("agents")}</CommandShortcut>
            </CommandItem>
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
              <PeersIcon /> Peers <CommandShortcut>{label("view-peers")}</CommandShortcut>
            </CommandItem>
            <CommandItem value="machines hosts remotes ssh" onSelect={run(() => show({ kind: "machines" }))}>
              <MachineIcon /> Machines <CommandShortcut>{label("view-machines")}</CommandShortcut>
            </CommandItem>
            <CommandItem value="hide show toggle sidebar agents list panel" onSelect={run(() => setSidebar(!getState().sidebar))}>
              <PanelLeft /> {sidebarShown ? "Hide the sidebar" : "Show the sidebar"} <CommandShortcut>{label("toggle-sidebar")}</CommandShortcut>
            </CommandItem>
            {choices.map((c) => (
              <CommandItem key={c.value} value={`theme ${c.value} appearance mode colors colours ${c.value === "system" ? "auto os" : ""}`} onSelect={run(() => setTheme(c.value))}>
                {c.value === "system" ? <Monitor /> : c.value === "light" ? <Sun /> : <Moon />} Theme: {c.label.toLowerCase()}
                {look.choice === c.value && <CommandShortcut>current</CommandShortcut>}
              </CommandItem>
            ))}
            <CommandItem value="terminal dark light theme appearance colors colours keep follow" onSelect={run(() => setTermDark(!look.termDark))}>
              <SquareTerminal /> {look.termDark ? "Terminal: follow the theme" : "Terminal: keep dark in light mode"}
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
            <CommandItem value="add an orchestrator lead coordinator manager master" onSelect={run(() => set({ orchOpen: true }))}>
              <LeadIcon /> Add an orchestrator…
            </CommandItem>
            {residentDown && <CommandItem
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
            </CommandItem>}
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
            <CommandItem value="stop agentyard down daemon rex vms everything shut down quit" onSelect={run(stopAgentyard)}>
              <Power /> Stop agentyard…
            </CommandItem>
          </CommandGroup>
        </CommandList>
      </Command>
    </CommandDialog>
  );
}
