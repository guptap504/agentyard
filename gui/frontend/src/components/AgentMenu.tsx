import type { ReactElement } from "react";
import { Play, RotateCw, Settings2, Square, Trash2 } from "lucide-react";
import { AgentWindowIcon, ShellIcon } from "@/components/icons";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuShortcut,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import { Svc, isMac, type Agent } from "@/lib/api";
import { act } from "@/lib/act";
import { label } from "@/lib/keys";
import { getState, newShell, openAgent, restartAgent, set, show } from "@/lib/store";
import { confirmAction } from "./Confirm";

// restartWhenStale restarts an agent once the daemon has seen its new
// spec (it reloads mesh.yaml within a second or two), so restartWithCare
// knows whether it needs a new VM.
export function restartWhenStale(name: string) {
  const until = Date.now() + 4000;
  const tick = () => {
    const a = getState().snap?.agents?.find((x) => x.address === name);
    if (a?.stale || Date.now() > until) restartWithCare(name);
    else setTimeout(tick, 250);
  };
  tick();
}

// restartWithCare restarts an agent. Usually only its harness restarts and
// the VM keeps running; when its spec now needs a new VM, it asks first,
// since that ends what runs in the VM.
export function restartWithCare(name: string) {
  const a = getState().snap?.agents?.find((x) => x.address === name);
  const go = () => act("Restarting " + name, () => restartAgent(name), () => name + " restarted");
  if (!a?.new_vm) return go();
  confirmAction({
    title: `Restart ${name} with a new VM?`,
    body:
      `Applying its changes needs a new VM, because ${a.new_vm}. ` +
      `Its shells close and everything running in the VM stops; anything installed in it outside /workspace is lost. ` +
      `The agent comes back with its conversation.`,
    action: "Restart with a new VM",
    danger: true,
    run: go,
  });
}

// AgentMenu is an agent's right-click menu.
export function AgentMenu({ agent: a, children }: { agent: Agent; children: ReactElement }) {
  const local = (a.host ?? "") === "";
  return (
    <ContextMenu>
      <ContextMenuTrigger render={children} />
      <ContextMenuContent className="w-56">
        {agentActions(a, true).map((it, i) =>
          it === "-" ? (
            <ContextMenuSeparator key={i} />
          ) : (
            <ContextMenuItem key={i} onClick={it.run} disabled={it.disabled} variant={it.danger ? "destructive" : "default"}>
              {it.icon}
              {it.text}
              {it.keys && <ContextMenuShortcut>{it.keys}</ContextMenuShortcut>}
            </ContextMenuItem>
          ),
        )}
        {!local && <p className="px-2 py-1 text-xs text-muted-foreground">Runs on {a.host}</p>}
      </ContextMenuContent>
    </ContextMenu>
  );
}

export interface ActionItem {
  text: string;
  icon?: ReactElement;
  keys?: string;
  disabled?: boolean;
  danger?: boolean;
  run: () => void;
}

// agentActions are what you can do with an agent, for the command
// palette; menu: for its menus, which keep to what acts on the agent
// itself (Restart or Start, Stop, Settings, Remove). Opening it is a
// click, and a new shell is the tab bar's +.
export function agentActions(a: Agent, menu = false): (ActionItem | "-")[] {
  const local = (a.host ?? "") === "";
  const name = a.address;
  const out: (ActionItem | "-")[] = [];
  if (a.running) {
    if (!menu) out.push({ text: "Show", icon: <AgentWindowIcon />, run: () => show({ kind: "agent", agent: name }) });
    if (!menu) out.push({
      text: "New shell",
      icon: <ShellIcon />,
      keys: label("new-shell"),
      run: async () => {
        show({ kind: "agent", agent: name });
        if (!getState().windows[name]) await openAgent(name);
        act("Opening a shell in " + name, () => newShell(name));
      },
    });
    if (!menu) out.push("-");
    out.push({ text: a.new_vm ? "Restart with a new VM…" : "Restart", icon: <RotateCw />, run: () => restartWithCare(name) });
    out.push({ text: "Stop", icon: <Square />, run: () => act("Stopping " + name, () => Svc.Stop(name), () => name + " stopped") });
  } else {
    out.push({
      text: "Start",
      icon: <Play />,
      run: () => {
        show({ kind: "agent", agent: name });
        openAgent(name);
      },
    });
  }
  out.push("-");
  out.push({ text: "Settings…", icon: <Settings2 />, run: () => set({ settingsFor: name }) });
  if (!menu && isMac && a.running && local)
    out.push({ text: "Show in Rex", run: () => act("Showing " + name + " in Rex", () => Svc.ShowInRex(name), (note) => note || undefined) });
  out.push({
    text: "Remove from the mesh…",
    icon: <Trash2 />,
    danger: true,
    run: () =>
      confirmAction({
        title: `Remove ${name}?`,
        body: `Its agent stops and its entry leaves ${local ? "mesh.yaml" : `${a.host}'s mesh.yaml (and this computer's list)`}. The project folder${a.path ? " (" + a.path + ")" : ""} stays, and so do the agent's VM and saved state (history, logins): adding the folder again picks them up, and agentyard remove --purge deletes them.`,
        action: "Remove",
        danger: true,
        run: () => act("Removing " + name, () => Svc.Remove(name), () => name + " removed"),
      }),
  });
  return out;
}
