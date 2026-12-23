// The app's shortcuts. On macOS they are ⌘ chords, which programs in a
// terminal never get anyway; on Linux and Windows, Ctrl+Shift chords (plain
// Ctrl+letters belong to the program, and Ctrl+[ is Esc). One table says
// both what the app does and what the terminal must not see.
import { isMac } from "./platform";

export type Action =
  | "palette"
  | "agents"
  | "shortcuts"
  | "check-updates" // the menus' Check for Updates (no key)
  | "stop-agentyard" // the app menu's Stop agentyard… (no key)
  | "attention"
  | "next-agent"
  | "prev-agent"
  | "next-window"
  | "prev-window"
  | "new-shell"
  | "close-window"
  | "find"
  | "back"
  | "view-home"
  | "toggle-sidebar" // ⌘B: the sidebar's own handler (ui/sidebar.tsx)
  | "view-messages"
  | "view-activity"
  | "view-peers"
  | "view-machines"
  | "add-project"
  | `window-${number}`;

// mod is whether the app's modifier is held: ⌘ on macOS, Ctrl+Shift
// elsewhere.
function mod(e: KeyboardEvent): boolean {
  return isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && e.shiftKey && !e.metaKey;
}

// actionOf is the app action a key press asks for, or null (the key is the
// program's).
export function actionOf(e: KeyboardEvent): Action | null {
  if (!mod(e) || e.altKey) return null;
  const k = e.key.length === 1 ? e.key.toLowerCase() : e.key;
  switch (true) {
    case k === "k" && (!isMac || !e.shiftKey):
      return "palette";
    case k === "l" && (!isMac || !e.shiftKey):
      return "agents";
    case e.code === "Slash" && (!isMac || !e.shiftKey):
      return "shortcuts";
    case k === "j":
      return "attention";
    case k === "ArrowDown":
      return "next-agent";
    case k === "ArrowUp":
      return "prev-agent";
    case k === "ArrowRight":
      return "next-window";
    case k === "ArrowLeft":
      return "prev-window";
    case k === "t":
      return "new-shell";
    case k === "w" && (!isMac || !e.shiftKey):
      return "close-window";
    case k === "f" && (!isMac || !e.shiftKey):
      return "find";
    case k === "Backspace" || (e.code === "Backquote" && !isMac):
      return "back";
    // The top bar's views, ⌘⇧ and a letter (Ctrl+Shift elsewhere).
    case k === "a" && (!isMac || e.shiftKey):
      return "view-home";
    case k === "m" && (!isMac || e.shiftKey):
      return "view-messages";
    case k === "e" && (!isMac || e.shiftKey):
      return "view-activity";
    case k === "p" && (!isMac || e.shiftKey):
      return "view-peers";
    case k === "h" && (!isMac || e.shiftKey):
      return "view-machines";
    case k === "n" && (!isMac || !e.shiftKey):
      return "add-project";
  }
  const d = /^Digit([1-9])$/.exec(e.code);
  if (d && (!isMac || !e.shiftKey)) return `window-${Number(d[1]) - 1}`;
  return null;
}

// TEXT_INPUTS are the input types you type text in.
const TEXT_INPUTS = new Set(["", "text", "search", "url", "email", "password", "number", "tel"]);

// isTextEditKey says whether a key press is a text field's own: in one,
// ⌘← and ⌘→ go to the line's start and end, ⌘↑ and ⌘↓ to the text's
// (with Shift, select to there), and ⌘⌫ deletes to the line's start; on
// Linux and Windows Ctrl+Shift+arrows select by word. The app's actions on
// those keys (windows, agents, back) wait until you're out of the field.
// The terminal's own textarea isn't a text field here: in the terminal,
// the app's keys stay the app's, and never reach the program.
export function isTextEditKey(e: KeyboardEvent): boolean {
  if (!e.key.startsWith("Arrow") && e.key !== "Backspace") return false;
  const t = e.target;
  if (!(t instanceof HTMLElement) || t.closest(".term-pane")) return false;
  if (t instanceof HTMLInputElement) return TEXT_INPUTS.has(t.type);
  return t instanceof HTMLTextAreaElement || t.isContentEditable;
}

// editorKeeps says whether the editor keeps an app key while it has the
// keyboard: on macOS ⌘F is its own find and replace, and ⌘/ comments the
// line. Elsewhere those are Ctrl+Shift+F and Ctrl+Shift+/, the app's, and
// the editor's own Ctrl+F and Ctrl+/ aren't the app's anyway.
export function editorKeeps(a: Action): boolean {
  return isMac && (a === "find" || a === "shortcuts");
}

// isSidebarKey is ⌘B (Ctrl+Shift+B elsewhere): the sidebar's own handler
// (ui/sidebar.tsx) takes it.
export function isSidebarKey(e: KeyboardEvent): boolean {
  return e.key.toLowerCase() === "b" && (isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && e.shiftKey);
}

// isAppKey: the terminal ignores keys that are the app's, and the ⌘ ones
// macOS uses itself (copy, paste, quit, hide, minimise, zoom).
export function isAppKey(e: KeyboardEvent): boolean {
  if (actionOf(e)) return true;
  if (!isMac && e.ctrlKey && e.shiftKey && e.key.toLowerCase() === "b") return true; // the sidebar
  if (isMac && e.metaKey) return true; // ⌘C/⌘V go to the Edit menu, not the program
  return false;
}

// label is how a shortcut reads in menus and hints.
export function label(a: Action): string {
  const m = isMac ? "⌘" : "Ctrl+Shift+";
  const sm = isMac ? "⌘⇧" : "Ctrl+Shift+";
  switch (a) {
    case "palette":
      return m + "K";
    case "toggle-sidebar":
      return m + "B";
    case "agents":
      return m + "L";
    case "shortcuts":
      return m + "/";
    case "attention":
      return m + "J";
    case "next-agent":
      return m + "↓";
    case "prev-agent":
      return m + "↑";
    case "next-window":
      return m + "→";
    case "prev-window":
      return m + "←";
    case "new-shell":
      return m + "T";
    case "close-window":
      return m + "W";
    case "find":
      return m + "F";
    case "back":
      return isMac ? "⌘⌫" : "Ctrl+Shift+`";
    case "view-home":
      return sm + "A";
    case "view-messages":
      return sm + "M";
    case "view-activity":
      return sm + "E";
    case "view-peers":
      return sm + "P";
    case "view-machines":
      return sm + "H";
    case "add-project":
      return m + "N";
    default: {
      const n = /^window-(\d+)$/.exec(a);
      return n ? m + (Number(n[1]) + 1) : "";
    }
  }
}

// shortcuts is every key the app has, as the Keyboard shortcuts sheet
// lists them: actions by their label() (so the sheet can't drift from
// what the keys do), and the few keys handled elsewhere spelled out.
export function shortcuts(): { title: string; items: { keys: string[]; text: string }[] }[] {
  const k = (...a: Action[]) => a.map(label);
  return [
    {
      title: "Go to",
      items: [
        { keys: k("agents"), text: "An agent (type to find one of its windows too)" },
        { keys: k("palette"), text: "Commands: this agent's actions, views, add a project or machine" },
        { keys: k("attention"), text: "The next agent that needs you" },
        { keys: k("next-agent", "prev-agent"), text: "Next, previous agent" },
        { keys: k("back"), text: "Back to the agent or page you were on before (not between an agent's tabs)" },
        { keys: k("toggle-sidebar"), text: "Show or hide the sidebar" },
      ],
    },
    {
      title: "Views",
      items: [
        { keys: k("view-home"), text: "Agents" },
        { keys: k("view-messages"), text: "Messages" },
        { keys: k("view-activity"), text: "Activity" },
        { keys: k("view-peers"), text: "Peers" },
        { keys: k("view-machines"), text: "Machines" },
        { keys: [], text: "A view's key again goes back to Agents" },
      ],
    },
    {
      title: "Windows",
      items: [
        { keys: [label("window-0") + "–9"], text: "A window of this agent, by its place" },
        { keys: k("next-window", "prev-window"), text: "Next, previous tab: the agent, its canvas and editor (once opened), its shells" },
        { keys: k("new-shell"), text: "A new shell where the agent runs" },
        { keys: k("close-window"), text: "Close the shell, the canvas (its drawing stays), or the editor's file (the agent's own window stays)" },
        { keys: k("find"), text: "Find in the window, its history too (Enter, Shift+Enter: next, previous); in the editor, find and replace" },
        { keys: [isMac ? "⌘-click" : "Ctrl-click"], text: "Open a link in the browser" },
      ],
    },
    {
      title: "Canvas and editor",
      items: [
        { keys: [], text: "Open or close them from the agent's ⋯ menu, or " + label("palette") + " (Canvas: show/hide, Editor: show/hide)" },
        { keys: [], text: "The canvas opens by itself when the agent draws on it" },
        { keys: [], text: "The editor's own keys are below, and in its ⋯ menu" },
      ],
    },
    {
      title: "Agents",
      items: [
        { keys: ["Enter"], text: "Start a stopped agent, on its page" },
        { keys: k("add-project"), text: "Add a project" },
        { keys: ["Shift+Enter"], text: "A new line in Claude Code's prompt" },
        { keys: k("shortcuts"), text: "This list" },
      ],
    },
  ];
}
