import type { ReactElement } from "react";
import { AppWindow, Play, RotateCw, Settings2, Square, SquareTerminal, Trash2 } from "lucide-react";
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

// AgentMenu is an agent's right-click menu.
export function AgentMenu({ agent: a, children }: { agent: Agent; children: ReactElement }) {
  const local = (a.host ?? "") === "";
  return (
    <ContextMenu>
      <ContextMenuTrigger render={children} />
      <ContextMenuContent className="w-56">
        {agentActions(a).map((it, i) =>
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
        {!local && <p className="px-2 py-1 text-xs text-muted-foreground">Configured on {a.host}</p>}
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

// agentActions are what you can do with an agent, for its menus and the
// command palette.
export function agentActions(a: Agent): (ActionItem | "-")[] {
  const local = (a.host ?? "") === "";
  const name = a.address;
  const out: (ActionItem | "-")[] = [];
  if (a.running) {
    out.push({ text: "Show", icon: <AppWindow />, run: () => show({ kind: "agent", agent: name }) });
    if (local)
      out.push({
        text: "New shell",
        icon: <SquareTerminal />,
        keys: label("new-shell"),
        run: async () => {
          show({ kind: "agent", agent: name });
          if (!getState().windows[name]) await openAgent(name);
          act("Opening a shell in " + name, () => newShell(name));
        },
      });
    out.push("-");
    out.push({ text: "Restart", icon: <RotateCw />, run: () => act("Restarting " + name, () => restartAgent(name), () => name + " restarted") });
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
  if (local) {
    out.push("-");
    out.push({ text: "Settings…", icon: <Settings2 />, run: () => set({ settingsFor: name }) });
    if (isMac && a.running)
      out.push({ text: "Show in Rex", run: () => act("Showing " + name + " in Rex", () => Svc.ShowInRex(name), (note) => note || undefined) });
    out.push({
      text: "Remove from the mesh…",
      icon: <Trash2 />,
      danger: true,
      run: () =>
        confirmAction({
          title: `Remove ${name}?`,
          body: `Its agent stops and its entry leaves mesh.yaml. The project folder${a.path ? " (" + a.path + ")" : ""} stays, and so do the agent's VM and saved state (history, logins): adding the folder again picks them up, and smolmesh remove --purge deletes them.`,
          action: "Remove",
          danger: true,
          run: () => act("Removing " + name, () => Svc.Remove(name), () => name + " removed"),
        }),
    });
  }
  return out;
}
