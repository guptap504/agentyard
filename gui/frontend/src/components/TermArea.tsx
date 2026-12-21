import { useEffect, useRef } from "react";
import { TermHost } from "@/term/host";
import { isAppKey } from "@/lib/keys";
import { getState, useStore } from "@/lib/store";

let host: TermHost | null = null;

// describeTerminals is every pane's state (for the test hook).
export function describeTerminals() {
  return host?.describe() ?? [];
}

// termHost is the terminal host itself (for the test hook).
export function termHost() {
  return host;
}

// findInTerminal opens the find bar on the terminal on screen.
export function findInTerminal() {
  host?.find();
}

// focusTerminal puts the keyboard back in the terminal on screen.
export function focusTerminal() {
  host?.focus();
}

// TermArea is where terminals live. It's mounted once and only hidden, so
// terminals survive switching views.
export function TermArea({ visible }: { visible: boolean }) {
  const root = useRef<HTMLDivElement>(null);
  const view = useStore((s) => s.view);
  const agentName = view.kind === "agent" ? view.agent : "";
  const win = useStore((s) => (agentName ? s.active[agentName] : ""));
  const running = useStore((s) => !!s.snap?.agents?.find((a) => a.address === agentName)?.running);
  // Every open agent's window IDs: a change prunes panes.
  const known = useStore((s) =>
    Object.entries(s.windows)
      .map(([a, ws]) => a + ":" + ws.map((w) => w.id).join(","))
      .join("\u0000"),
  );

  useEffect(() => {
    if (!root.current) return;
    host = new TermHost(root.current, isAppKey);
    return () => {
      host?.dispose();
      host = null;
    };
  }, []);

  // Agents whose sessions went away (stopped, or removed from the mesh),
  // and windows that closed: drop their panes. (A terminal whose attach
  // merely dropped keeps its pane, and reattaches the next time it's
  // shown.) Not while the mesh can't be read, when no agent is listed.
  useEffect(() => {
    const st = getState();
    if (st.snap?.error) return;
    host?.prune(st.windows);
  }, [known]);

  useEffect(() => {
    if (!host) return;
    if (visible && agentName && win && running) host.show(agentName, win);
    else host.hide();
  }, [visible, agentName, win, running]);

  return <div ref={root} className="term-root" style={{ display: visible && running && win ? "block" : "none" }} />;
}
