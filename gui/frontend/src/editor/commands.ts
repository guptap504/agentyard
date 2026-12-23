// The editor's commands as its ⋯ menu and the Keyboard shortcuts sheet
// list them. Each one's key is read from CodeMirror's own keymaps (the
// ones basicSetup installs) for this platform, so neither can drift from
// what the keys do; a key the app takes first (lib/keys.ts) is shown as
// none, since pressing it does the app's action.
import type { Command, KeyBinding } from "@codemirror/view";
import {
  addCursorAbove,
  addCursorBelow,
  copyLineDown,
  copyLineUp,
  cursorMatchingBracket,
  defaultKeymap,
  deleteLine,
  historyKeymap,
  indentLess,
  indentMore,
  moveLineDown,
  moveLineUp,
  redo,
  selectLine,
  toggleBlockComment,
  toggleComment,
  undo,
} from "@codemirror/commands";
import { findNext, findPrevious, gotoLine, openSearchPanel, searchKeymap, selectNextOccurrence, selectSelectionMatches } from "@codemirror/search";
import { foldAll, foldCode, foldKeymap, unfoldAll, unfoldCode } from "@codemirror/language";
import { actionOf, editorKeeps, isSidebarKey, label as appLabel } from "@/lib/keys";
import { isMac } from "@/lib/platform";

const isWindows = navigator.userAgent.includes("Windows");

// The keymaps basicSetup installs, in its order (the first binding of a
// key wins there too).
const bindings: readonly KeyBinding[] = [...defaultKeymap, ...searchKeymap, ...historyKeymap, ...foldKeymap];

export interface EditorCommand {
  text: string;
  run: Command;
}

export interface CommandGroup {
  title: string;
  items: EditorCommand[];
}

export const groups: CommandGroup[] = [
  {
    title: "Edit",
    items: [
      { text: "Undo", run: undo },
      { text: "Redo", run: redo },
      { text: "Comment the line", run: toggleComment },
      { text: "Block comment", run: toggleBlockComment },
      { text: "Indent more", run: indentMore },
      { text: "Indent less", run: indentLess },
    ],
  },
  {
    title: "Find",
    items: [
      { text: "Find and replace", run: openSearchPanel },
      { text: "Next match", run: findNext },
      { text: "Previous match", run: findPrevious },
      { text: "Add the next match to the selection", run: selectNextOccurrence },
      { text: "Select every match", run: selectSelectionMatches },
      { text: "Go to line", run: gotoLine },
      { text: "Go to the matching bracket", run: cursorMatchingBracket },
    ],
  },
  {
    title: "Lines",
    items: [
      { text: "Move the line up", run: moveLineUp },
      { text: "Move the line down", run: moveLineDown },
      { text: "Copy the line up", run: copyLineUp },
      { text: "Copy the line down", run: copyLineDown },
      { text: "Delete the line", run: deleteLine },
      { text: "Select the line", run: selectLine },
      { text: "Add a cursor above", run: addCursorAbove },
      { text: "Add a cursor below", run: addCursorBelow },
    ],
  },
  {
    title: "Folding",
    items: [
      { text: "Fold", run: foldCode },
      { text: "Unfold", run: unfoldCode },
      { text: "Fold everything", run: foldAll },
      { text: "Unfold everything", run: unfoldAll },
    ],
  },
];

// specOf is the binding's key on this platform, as CodeMirror resolves it.
function specOf(b: KeyBinding): string | undefined {
  if (isMac) return b.mac ?? b.key;
  if (isWindows) return b.win ?? b.key;
  return b.linux ?? b.key;
}

// keySpec is the command's key in CodeMirror's notation ("Mod-Shift-z"),
// or undefined when it has none here. Of several, one with ⌘, Ctrl or Alt
// (⌘G over F3 for the next match), else the first.
export function keySpec(run: Command): string | undefined {
  const found: string[] = [];
  for (const b of bindings) {
    const spec = specOf(b);
    if (!spec) continue;
    if (b.run === run) found.push(spec);
    if (b.shift === run) found.push("Shift-" + spec);
  }
  return found.find((k) => /(^|-)(Mod|Cmd|Meta|Ctrl|Alt)-/.test(k)) ?? found[0];
}

interface Chord {
  cmd: boolean;
  ctrl: boolean;
  alt: boolean;
  shift: boolean;
  key: string;
}

function parse(spec: string): Chord {
  const parts = spec.split(/-(?!$)/);
  const c: Chord = { cmd: false, ctrl: false, alt: false, shift: false, key: parts.pop() ?? "" };
  for (const m of parts) {
    switch (m) {
      case "Mod":
        if (isMac) c.cmd = true;
        else c.ctrl = true;
        break;
      case "Cmd":
      case "Meta":
      case "m":
        c.cmd = true;
        break;
      case "Ctrl":
      case "Control":
      case "c":
        c.ctrl = true;
        break;
      case "Alt":
      case "a":
        c.alt = true;
        break;
      case "Shift":
      case "s":
        c.shift = true;
        break;
    }
  }
  // An upper-case letter is the letter with Shift (Alt-A: Alt+Shift+A).
  if (/^[A-Z]$/.test(c.key)) c.shift = true;
  return c;
}

const keyNames: Record<string, [mac: string, other: string]> = {
  ArrowUp: ["↑", "↑"],
  ArrowDown: ["↓", "↓"],
  ArrowLeft: ["←", "←"],
  ArrowRight: ["→", "→"],
  Enter: ["↩", "Enter"],
  Backspace: ["⌫", "Backspace"],
  Delete: ["⌦", "Delete"],
  Escape: ["Esc", "Esc"],
  Space: ["Space", "Space"],
  Tab: ["⇥", "Tab"],
};

// label is a key in CodeMirror's notation as people write it here: ⌥⇧A on
// macOS, Alt+Shift+A elsewhere.
export function label(spec: string): string {
  const c = parse(spec);
  const named = keyNames[c.key];
  const key = named ? named[isMac ? 0 : 1] : c.key.length === 1 ? c.key.toUpperCase() : c.key;
  if (isMac) return (c.ctrl ? "⌃" : "") + (c.alt ? "⌥" : "") + (c.shift ? "⇧" : "") + (c.cmd ? "⌘" : "") + key;
  return [c.ctrl && "Ctrl", c.alt && "Alt", c.shift && "Shift", key].filter(Boolean).join("+");
}

// appTakes says whether the app takes the key before the editor does
// (Notify's useShortcuts): pressing it does the app's action instead.
export function appTakes(spec: string): boolean {
  const c = parse(spec);
  const k = c.key.length === 1 ? (c.shift ? c.key.toUpperCase() : c.key.toLowerCase()) : c.key;
  const code = /^[a-z]$/i.test(c.key) ? "Key" + c.key.toUpperCase() : /^\d$/.test(c.key) ? "Digit" + c.key : c.key === "/" ? "Slash" : c.key === "`" ? "Backquote" : c.key;
  const e = { metaKey: c.cmd, ctrlKey: c.ctrl, altKey: c.alt, shiftKey: c.shift, key: k, code } as KeyboardEvent;
  if (isSidebarKey(e)) return true;
  // A text field's own keys (arrows, ⌫) stay the editor's: isTextEditKey.
  if (c.key.startsWith("Arrow") || c.key === "Backspace") return false;
  const a = actionOf(e);
  return a !== null && !editorKeeps(a);
}

// keyOf is the command's key as the menu shows it, or "" when it has none
// that reaches the editor here.
export function keyOf(run: Command): string {
  const spec = keySpec(run);
  return spec && !appTakes(spec) ? label(spec) : "";
}

// sheetGroups are the editor's sections of the Keyboard shortcuts sheet:
// its own keys, then every command group, as the ⋯ menu has them.
export function sheetGroups(): { title: string; items: { keys: string[]; text: string }[] }[] {
  return [
    {
      title: "Editor",
      items: [
        { keys: [label("Mod-s")], text: "Save the file" },
        { keys: [appLabel("close-window")], text: "Close the file (asks first if it isn't saved)" },
        { keys: [label("Tab"), label("Shift-Tab")], text: "Indent, outdent" },
        { keys: [isMac ? "⌘-click" : "Ctrl-click"], text: "Another cursor" },
        { keys: [], text: "Every command below is in the editor's ⋯ menu too" },
      ],
    },
    ...groups.map((g) => ({
      title: "Editor: " + g.title.toLowerCase(),
      items: g.items.map((it) => {
        const k = keyOf(it.run);
        return k ? { keys: [k], text: it.text } : { keys: [], text: it.text + ": from the ⋯ menu (its key is the app's here)" };
      }),
    })),
  ];
}
