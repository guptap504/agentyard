import { useEffect, useRef, useState } from "react";
import { Browser } from "@wailsio/runtime";
import { Svc, errText, on, type ProgressEvent } from "@/lib/api";
import { isFromFrame, type Theme, type ToFrame } from "@/canvas/protocol";
import { confirmAction } from "./Confirm";

// CanvasView is an agent's canvas: its scene file, which the agent changes
// with its canvas tools while you draw. Excalidraw runs in a sandboxed
// frame (canvas.html: an opaque origin, no Wails runtime), because the
// agent writes what it shows; this side loads and saves the scene through
// the daemon and passes it on. The frame merges element by element
// (Excalidraw's reconcileElements; the daemon does the same), so neither
// side undoes the other: the later change to an element wins.

interface View {
  frame: () => Window | null;
  ready: () => void;
  saved: (version: number, notes: string[]) => void;
  failed: (why: string) => void;
}

// The views on screen, by agent; and each frame's agent, kept after its
// view goes: a frame saves what's left as it's taken off screen, and that
// save is done even though no view is there to show it.
const views = new Map<string, View>();
const frameAgent = new WeakMap<object, string>();

function reply(to: MessageEventSource | null, m: ToFrame) {
  (to as Window | null)?.postMessage(m, "*");
}

// webURL is a link the system browser may open: http(s) or mailto.
function webURL(u: string): string | null {
  try {
    const p = new URL(u);
    return p.protocol === "http:" || p.protocol === "https:" || p.protocol === "mailto:" ? p.href : null;
  } catch {
    return null;
  }
}

// One listener for every frame. A message counts only if it comes from a
// canvas frame (opaque origin, a window we made) and has the protocol's
// shape.
window.addEventListener("message", (e: MessageEvent) => {
  if (e.origin !== "null" || !e.source) return;
  const name = frameAgent.get(e.source);
  if (!name || !isFromFrame(e.data)) return;
  const m = e.data;
  const view = views.get(name);
  const ours = view?.frame() === e.source;
  switch (m.type) {
    case "ready":
      if (ours) view!.ready();
      break;
    case "save":
      Svc.CanvasSave(name, m.elements, m.files).then(
        (sc) => {
          reply(e.source, { type: "saved", id: m.id, scene: sc.scene, version: sc.version });
          if (ours) view!.saved(sc.version, sc.notes ?? []);
        },
        (err) => {
          reply(e.source, { type: "saved", id: m.id, error: errText(err) });
          if (ours) view!.failed(errText(err));
        },
      );
      break;
    case "link": {
      // A shape's link: an agent may have written it, so it's shown in
      // full and opened only if you say so, in the browser.
      const url = webURL(m.url);
      if (url && ours) confirmAction({ title: "Open this link?", body: url, action: "Open in browser", run: () => void Browser.OpenURL(url) });
      break;
    }
    case "key":
      // An app shortcut pressed in the frame: the app's handlers listen
      // on window, as for keys pressed anywhere else.
      if (ours) {
        const { key, code, metaKey, ctrlKey, shiftKey, altKey } = m;
        window.dispatchEvent(new KeyboardEvent("keydown", { key, code, metaKey, ctrlKey, shiftKey, altKey, bubbles: true, cancelable: true }));
      }
      break;
  }
});

const PULL_AFTER_MS = 150; // an agent's writes come in bursts

function theme(): Theme {
  return document.documentElement.classList.contains("dark") ? "dark" : "light";
}

export default function CanvasView({ name }: { name: string }) {
  const ref = useRef<HTMLIFrameElement>(null);
  const [err, setErr] = useState("");
  const [notes, setNotes] = useState<string[]>([]);
  // The frame paints the theme from its first frame on (canvas.html): set
  // once, as a new src would load it again; init and theme messages after.
  const [src] = useState(() => `/canvas.html#${theme()}`);

  useEffect(() => {
    const frame = ref.current;
    if (!frame?.contentWindow) return;
    const win = frame.contentWindow;
    frameAgent.set(win, name);
    let live = true;
    let version = -1; // the file's version the frame was last given
    const send = (m: ToFrame) => win.postMessage(m, "*");
    let started = false;
    const pull = async () => {
      try {
        const sc = await Svc.CanvasLoad(name);
        if (!live) return;
        version = sc.version;
        setNotes(sc.notes ?? []);
        setErr("");
        send(started ? { type: "scene", scene: sc.scene, version: sc.version } : { type: "init", scene: sc.scene, version: sc.version, theme: theme() });
        started = true;
      } catch (e) {
        if (live) setErr(errText(e));
      }
    };
    const view: View = {
      frame: () => win,
      ready: () => void pull(),
      saved: (v, n) => {
        version = v;
        setNotes(n);
        setErr("");
      },
      failed: (why) => setErr(why),
    };
    views.set(name, view);
    // The agent's writes come as progress events (op canvas); from an
    // agent on another machine without the version.
    let t: number | undefined;
    const off = on<ProgressEvent>("progress", (e) => {
      if (e.agent !== name || e.op !== "canvas" || (typeof e.detail?.version === "number" && e.detail.version === version)) return;
      window.clearTimeout(t);
      t = window.setTimeout(() => started && void pull(), PULL_AFTER_MS);
    });
    // The canvas follows the app's theme.
    const mo = new MutationObserver(() => started && send({ type: "theme", theme: theme() }));
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    return () => {
      live = false;
      off();
      mo.disconnect();
      window.clearTimeout(t);
      if (views.get(name) === view) views.delete(name);
    };
  }, [name]);

  return (
    <div className="absolute inset-0 flex flex-col">
      {(err || notes.length > 0) && (
        <div className="shrink-0 border-b border-amber-500/30 bg-amber-500/10 px-3 py-1 text-xs text-amber-800 dark:text-amber-100">
          {err ? `The canvas: ${err}` : `Left out to keep the app safe: ${notes.join(", ")}.`}
        </div>
      )}
      <iframe
        ref={ref}
        src={src}
        title={`${name}'s canvas`}
        // Scripts, and nothing else: an opaque origin, so no way to the
        // app's page, its storage or the Wails runtime; no popups, forms,
        // top navigation or downloads. Copying a selection as an image
        // needs clipboard-write.
        sandbox="allow-scripts"
        allow="clipboard-write"
        referrerPolicy="no-referrer"
        className="min-h-0 w-full flex-1 border-0 bg-background"
      />
    </div>
  );
}
