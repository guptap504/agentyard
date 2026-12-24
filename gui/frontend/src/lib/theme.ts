// The app's theme: System (the default: the OS's light or dark, followed
// as it changes), Light or Dark. It's per machine, in localStorage.
// index.html applies it before the first paint (it reads the same keys);
// this keeps it applied, and tells what draws with colours of its own:
// the terminals (term/host.ts), the editor (editor/theme.ts), the canvas
// (CanvasView), the toasts and the window itself (gui/appearance.go).
//
// The terminal follows the theme unless "dark terminal" is on: a program
// that draws dark bars whatever the terminal says (as some coding agents
// do, until set to a light theme) looks patchy on a light terminal.
import { useSyncExternalStore } from "react";
import { Svc } from "./api";
import darkPalette from "@/term/theme.json";
import lightPalette from "@/term/theme-light.json";

export type ThemeChoice = "system" | "light" | "dark";
export type Palette = Record<string, string>;

// The keys index.html reads too.
const THEME_KEY = "agentyard.theme";
const TERM_DARK_KEY = "agentyard.terminal-dark";

export const choices: { value: ThemeChoice; label: string }[] = [
  { value: "system", label: "System" },
  { value: "light", label: "Light" },
  { value: "dark", label: "Dark" },
];

const os = window.matchMedia("(prefers-color-scheme: dark)");

function stored(): ThemeChoice {
  const v = localStorage.getItem(THEME_KEY);
  return v === "light" || v === "dark" ? v : "system";
}

interface Theme {
  choice: ThemeChoice;
  dark: boolean; // the app is dark
  termDark: boolean; // the terminal stays dark in light mode
}

let cur: Theme = resolve(stored(), localStorage.getItem(TERM_DARK_KEY) === "on");
const subs = new Set<() => void>();

function resolve(choice: ThemeChoice, termDark: boolean): Theme {
  return { choice, dark: choice === "dark" || (choice === "system" && os.matches), termDark };
}

export function theme(): Theme {
  return cur;
}

// isDark says whether the app is dark now.
export function isDark(): boolean {
  return cur.dark;
}

// termIsDark says whether the terminals are dark now.
export function termIsDark(): boolean {
  return cur.dark || cur.termDark;
}

// termPalette is the terminals' colours now; appPalette the same colours
// for the app's own background (the editor's syntax uses them).
export function termPalette(): Palette {
  return termIsDark() ? darkPalette : lightPalette;
}

export function appPalette(): Palette {
  return cur.dark ? darkPalette : lightPalette;
}

// onTheme calls f after each change; it returns the unsubscribe.
export function onTheme(f: () => void): () => void {
  subs.add(f);
  return () => subs.delete(f);
}

export function useTheme(): Theme {
  return useSyncExternalStore(onTheme, theme);
}

export function setTheme(choice: ThemeChoice) {
  if (choice === "system") localStorage.removeItem(THEME_KEY);
  else localStorage.setItem(THEME_KEY, choice);
  update(resolve(choice, cur.termDark));
}

export function setTermDark(on: boolean) {
  if (on) localStorage.setItem(TERM_DARK_KEY, "on");
  else localStorage.removeItem(TERM_DARK_KEY);
  update(resolve(cur.choice, on));
}

function update(t: Theme) {
  const was = cur;
  cur = t;
  apply();
  if (t.choice !== was.choice || t.dark !== was.dark || t.termDark !== was.termDark) for (const f of [...subs]) f();
}

// apply puts the theme on the page: the dark class (Tailwind's dark:
// variant and the .dark tokens), the native controls' colour scheme, and
// the palette as --ansi-* for the editor. The window gets its background
// for the moments the page isn't painted (opening, resizing), and macOS
// its appearance.
function apply() {
  const root = document.documentElement;
  root.classList.toggle("dark", cur.dark);
  root.style.colorScheme = cur.dark ? "dark" : "light";
  for (const [k, v] of Object.entries(appPalette())) root.style.setProperty("--ansi-" + k, v);
  void Svc.SetTheme(cur.choice, cur.dark).catch(() => {});
  // Open terminals' Rex answers programs' color queries from the colors
  // they're drawn in now (a new terminal gets them as it opens).
  const light = !termIsDark();
  if (light !== termsLight) {
    termsLight = light;
    void Svc.ThemeTerms(light).catch(() => {});
  }
}
let termsLight: boolean | undefined;

// The OS switching light and dark, under System.
os.addEventListener("change", () => update(resolve(cur.choice, cur.termDark)));
// Another window of the app changing it.
window.addEventListener("storage", (e) => {
  if (e.key === THEME_KEY || e.key === TERM_DARK_KEY) update(resolve(stored(), localStorage.getItem(TERM_DARK_KEY) === "on"));
});
apply();
