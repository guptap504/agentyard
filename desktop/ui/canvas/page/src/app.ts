// What the page has of the app: its answers to a few POST requests, and what
// it sends (../canvas.go is the other side). An agent writes the canvas, so
// the app believes nothing the page says: it can read and save this agent's
// canvas, and ask to open a link, which asks the user.

export type Theme = "dark" | "light";

export interface Scene {
  scene: SceneFile;
  version: number; // Excalidraw's getSceneVersion of it
}

export interface SceneFile {
  elements: unknown[];
  appState?: { viewBackgroundColor?: string };
  files?: Record<string, unknown>;
}

// An app shortcut: the key as it's typed, or where it is on the keyboard.
interface Key {
  meta: boolean;
  ctrl: boolean;
  shift: boolean;
  key: string; // "k", "ArrowUp"; "" for one that goes by its code
  code: string; // "Slash"
  text: boolean; // a text field keeps it
}

declare global {
  interface Window {
    // Set by the app before the page's scripts run.
    agentyard: { theme: Theme; keys: Key[] };
    EXCALIDRAW_ASSET_PATH: string;
    mygo: { on(event: string, fn: (m: Message) => void): void };
  }
}

type Message = { name: "theme"; value: Theme } | { name: "changed" | "flush" };

export const start = window.agentyard;

export function onApp(fn: (m: Message) => void) {
  window.mygo.on("app", fn);
}

async function post(what: string, body: unknown): Promise<Response> {
  const r = await fetch("/" + what, { method: "POST", body: JSON.stringify(body) });
  if (!r.ok) throw new Error(await r.text());
  return r;
}

export async function load(): Promise<Scene> {
  return (await post("load", null)).json();
}

// save sends Excalidraw's elements (deleted ones too) and its new image
// files; the answer has the agent's changes merged in.
export async function save(elements: readonly unknown[], files: Record<string, unknown>): Promise<Scene> {
  return (await post("save", { elements, files })).json();
}

export function openLink(url: string) {
  post("link", { url }).catch(() => {});
}

// flushed says that a flush is done: the app may close the page.
export function flushed() {
  post("flushed", null).catch(() => {});
}

function inText(t: EventTarget | null): boolean {
  if (t instanceof HTMLInputElement) return !["button", "checkbox", "color", "file", "image", "radio", "range", "reset", "submit"].includes(t.type);
  return t instanceof HTMLTextAreaElement || (t instanceof HTMLElement && t.isContentEditable);
}

export function isAppKey(e: KeyboardEvent): boolean {
  if (e.altKey || e.isComposing) return false;
  const typed = e.key.length === 1 ? e.key.toLowerCase() : e.key;
  return start.keys.some(
    (k) => k.meta === e.metaKey && k.ctrl === e.ctrlKey && k.shift === e.shiftKey && (k.key ? k.key === typed : k.code === e.code) && !(k.text && inText(e.target)),
  );
}
