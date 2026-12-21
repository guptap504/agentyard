// The messages between the app and the canvas's sandboxed frame (canvas/
// main.tsx, loaded from canvas.html). The frame runs Excalidraw on a scene
// an agent wrote, so it gets an opaque origin (sandbox="allow-scripts",
// no allow-same-origin) and no Wails runtime: this is all it can say, and
// the app checks every message (isFromFrame) before acting on it.

export type Theme = "dark" | "light";

// The app to the frame.
export type ToFrame =
  // The canvas to show first, and how.
  | { type: "init"; scene: string; version: number; theme: Theme }
  // The canvas as the file has it now (an agent's change, or a pull):
  // the frame merges it into what's on screen.
  | { type: "scene"; scene: string; version: number }
  // The answer to a save: the merged canvas, or why it wasn't saved.
  | { type: "saved"; id: number; scene?: string; version?: number; error?: string }
  | { type: "theme"; theme: Theme };

// The frame to the app.
export type FromFrame =
  | { type: "ready" } // loaded: send init
  // Save what's on screen: Excalidraw's elements (deleted ones too) and
  // its new image files, as JSON.
  | { type: "save"; id: number; elements: string; files: string }
  | { type: "link"; url: string } // the user opened a shape's link
  | { type: "key"; key: string; code: string; metaKey: boolean; ctrlKey: boolean; shiftKey: boolean; altKey: boolean }; // an app shortcut, pressed in the frame

// MAX_SAVE bounds a save's elements and files: the daemon refuses a
// canvas past 8 MB anyway.
export const MAX_SAVE = 16 << 20;

// isFromFrame checks a message's shape: anything else is dropped.
export function isFromFrame(d: unknown): d is FromFrame {
  if (!d || typeof d !== "object") return false;
  const m = d as Record<string, unknown>;
  const str = (k: string, max = 4096) => typeof m[k] === "string" && (m[k] as string).length <= max;
  const bool = (k: string) => typeof m[k] === "boolean";
  switch (m.type) {
    case "ready":
      return true;
    case "save":
      return Number.isSafeInteger(m.id) && str("elements", MAX_SAVE) && str("files", MAX_SAVE);
    case "link":
      return str("url", 2048);
    case "key":
      return str("key", 32) && str("code", 32) && bool("metaKey") && bool("ctrlKey") && bool("shiftKey") && bool("altKey");
  }
  return false;
}
