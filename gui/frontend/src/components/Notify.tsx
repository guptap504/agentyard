import { useEffect } from "react";
import { toast } from "sonner";
import { Svc, on, type Task } from "@/lib/api";
import { act } from "@/lib/act";
import { actionOf, isTextEditKey, label, type Action } from "@/lib/keys";
import { isMac } from "@/lib/platform";
import { restartToUpdate, updateLine } from "./UpdateStatus";
import { findInTerminal } from "./TermArea";
import { editorCloseFile, editorFind } from "./EditorTab";
import { stopAgentyard } from "./StopAgentyard";
import {
  agents,
  attention,
  back,
  closeWindow,
  cycleAgent,
  cycleWindow,
  closePane,
  getState,
  newShell,
  paneShown,
  set,
  show,
  subscribe,
  windowAt,
} from "@/lib/store";

// useNotifications turns the service's events into toasts, only for what
// needs you: an agent that's blocked or failed, and tasks held for you.
// The rest (an agent finishing, a link made) is in Activity, and a
// finished agent is marked in the sidebar.
export function useNotifications() {
  useEffect(() => {
    const offs = [
      on<{ agent: string; why: string }>("agent-error", ({ agent, why }) =>
        toast.error(`${agent} failed`, {
          id: "error:" + agent,
          description: why || "Its page says why.",
          action: { label: "Show", onClick: () => show({ kind: "agent", agent }) },
          duration: Infinity,
        }),
      ),
      on<string>("agent-blocked", (name) => {
        const v = getState().view;
        if (v.kind === "agent" && v.agent === name) return; // you're looking at it
        toast.warning(`${name} needs you`, {
          description: "It's waiting at a prompt or dialog.",
          action: { label: "Show", onClick: () => show({ kind: "agent", agent: name }) },
          duration: 15000,
        });
      }),
      on<Task>("task-held", (t) => heldToast(t)),
      // A held task's toast goes once it's no longer held: accepted in
      // Messages or the CLI, delivered because you left its pane, or ended.
      subscribe(() => {
        if (!heldShown.size) return;
        const still = new Set((getState().snap?.tasks ?? []).filter((t) => t.held === "approval" || t.held === "accept").map((t) => t.task_id));
        for (const id of [...heldShown]) {
          if (!still.has(id)) {
            toast.dismiss("held:" + id);
            heldShown.delete(id);
          }
        }
      }),
    ];
    return () => offs.forEach((f) => f());
  }, []);
}

const heldShown = new Set<string>(); // task IDs with a toast up

function heldToast(t: Task) {
  const approval = t.held === "approval";
  const what = t.summary || t.message || "";
  heldShown.add(t.task_id);
  toast(`${t.from} → ${t.to}: ${approval ? "approve this task?" : "accept this task?"}`, {
    id: "held:" + t.task_id,
    onDismiss: () => heldShown.delete(t.task_id),
    onAutoClose: () => heldShown.delete(t.task_id),
    description: what.length > 160 ? what.slice(0, 160) + "…" : what,
    duration: 30000,
    action: {
      label: approval ? "Approve" : "Accept",
      onClick: () =>
        act(approval ? "Approving" : "Accepting", () => (approval ? Svc.Approve(t.task_id) : Svc.Accept(t.task_id)), () => (approval ? "approved" : "accepted")),
    },
    cancel: {
      label: approval ? "Deny" : "Later",
      onClick: () =>
        act(approval ? "Denying" : "Deferring", () => (approval ? Svc.Deny(t.task_id) : Svc.Defer(t.task_id)), () => (approval ? "denied" : "deferred")),
    },
  });
}

// checkUpdates is Check for Updates: restart into a downloaded update, or
// look for one now (it downloads in the background; Restart to update
// shows at the bottom of the sidebar, in ⌘K and in the menu bar).
export function checkUpdates() {
  const u = getState().snap?.update;
  if (u?.state === "ready") {
    restartToUpdate();
  } else if (!u || u.state === "off") {
    toast(updateLine(u) || "This agentyard doesn't update itself");
  } else if (u.state === "checking" || u.state === "downloading" || u.state === "installing") {
    toast(updateLine(u));
  } else {
    act("Checking for updates", () => Svc.CheckForUpdates());
    toast(`Checking for updates (agentyard ${u.current})`, { description: "A newer release downloads in the background; Restart to update shows at the bottom of the sidebar." });
  }
}

// runAction does one of the app's actions (a shortcut or a Go menu item).
export function runAction(a: Action) {
  const list = agents().filter((x) => x.kind !== "worker");
  switch (a) {
    case "palette":
      set((s) => ({ palette: !s.palette, switcher: false }));
      break;
    case "agents":
      set((s) => ({ switcher: !s.switcher, palette: false }));
      break;
    case "check-updates":
      checkUpdates();
      break;
    case "stop-agentyard":
      stopAgentyard();
      break;
    case "shortcuts":
      set((s) => ({ shortcuts: !s.shortcuts, palette: false, switcher: false }));
      break;
    case "attention":
      if (!attention(list)) toast("Nobody needs you right now");
      break;
    case "next-agent":
      cycleAgent(1, list);
      break;
    case "prev-agent":
      cycleAgent(-1, list);
      break;
    case "next-window":
      cycleWindow(1);
      break;
    case "prev-window":
      cycleWindow(-1);
      break;
    case "back":
      back();
      break;
    case "find": {
      const v = getState().view;
      if (v.kind === "agent" && paneShown(v.agent) === "editor") editorFind(v.agent);
      else findInTerminal();
      break;
    }
    case "new-shell": {
      const v = getState().view;
      const ag = v.kind === "agent" ? agents().find((x) => x.address === v.agent) : undefined;
      // On another machine too: the shell opens there, over the tunnel.
      if (ag && ag.running && ag.kind !== "worker" && getState().windows[ag.address]) act("Opening a shell in " + ag.address, () => newShell(ag.address));
      else if (ag && !ag.running && ag.kind !== "worker") toast(`${ag.address} isn't running`, { description: `Start it first (Enter, or Start on its page), then ${label("new-shell")} opens a shell.` });
      break;
    }
    case "close-window": {
      const v = getState().view;
      if (v.kind !== "agent") break;
      const pane = paneShown(v.agent);
      if (pane === "canvas") {
        closePane(v.agent, "canvas"); // the drawing stays; the window shows
        break;
      }
      if (pane === "editor") {
        editorCloseFile(v.agent); // its file on screen, else the editor
        break;
      }
      const id = getState().active[v.agent];
      const w = (getState().windows[v.agent] ?? []).find((x) => x.id === id);
      if (w?.agent) toast("That's the agent's own window", { description: "Closing it would stop the agent: use Stop in its menu." });
      else if (w) act("Closing " + (w.label || "the shell"), () => closeWindow(v.agent, w.id));
      break;
    }
    // Like the top bar's buttons: a view's key again goes back to Agents.
    case "view-home":
      show({ kind: "home" });
      break;
    case "view-messages":
    case "view-activity":
    case "view-peers":
    case "view-machines": {
      const kind = a.slice("view-".length) as "messages" | "activity" | "peers" | "machines";
      show(getState().view.kind === kind ? { kind: "home" } : { kind });
      break;
    }
    case "add-project":
      set({ addOpen: true, addHost: "" });
      break;
    default: {
      const m = /^window-(\d+)$/.exec(a);
      if (m) windowAt(Number(m[1]));
    }
  }
}

// useShortcuts handles the app's keys, before the terminal sees them.
export function useShortcuts() {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const a = actionOf(e);
      if (!a || isTextEditKey(e)) return; // a text field's ⌘← is the field's
      // In the editor, ⌘F is its own find and replace, and ⌘/ comments
      // the line (Ctrl+Shift elsewhere: the app's).
      if ((a === "find" || a === "shortcuts") && isMac && e.target instanceof Element && e.target.closest(".cm-editor")) return;
      e.preventDefault();
      e.stopPropagation();
      runAction(a);
    };
    window.addEventListener("keydown", onKey, true); // capture: before the terminal
    return () => window.removeEventListener("keydown", onKey, true);
  }, []);
}

// useMenu does the Go menu's items (they emit "nav" with an action name).
export function useMenu() {
  useEffect(() => on<string>("nav", (a) => runAction(a as Action)), []);
}
