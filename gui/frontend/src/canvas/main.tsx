// The canvas's frame: Excalidraw, in an iframe with an opaque origin and
// no Wails runtime, talking to the app only by the messages in
// protocol.ts. An agent writes the scene it shows, so nothing it draws can
// reach the app's backend: not even a bug in Excalidraw would give it more
// than this frame has.
import { StrictMode, useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { CaptureUpdateAction, Excalidraw, FONT_FAMILY, MainMenu, getSceneVersion, reconcileElements, restoreElements } from "@excalidraw/excalidraw";
import type { BinaryFileData, BinaryFiles, ExcalidrawImperativeAPI } from "@excalidraw/excalidraw/types";
import type { RemoteExcalidrawElement } from "@excalidraw/excalidraw/data/reconcile";
import "@excalidraw/excalidraw/index.css";
import { actionOf, isSidebarKey, isTextEditKey } from "@/lib/keys";
import type { FromFrame, Theme, ToFrame } from "./protocol";

// Excalidraw's fonts come from the app, never a CDN (vite.config.ts copies
// them, and takes out its CDN fallback). An absolute URL: this frame's
// origin is opaque, so a path would resolve against "null".
(window as any).EXCALIDRAW_ASSET_PATH = new URL(import.meta.env.DEV ? "/node_modules/@excalidraw/excalidraw/dist/prod/" : "/excalidraw/", location.href).href;

const SAVE_AFTER_MS = 400;

function post(m: FromFrame) {
  // The app's origin isn't this frame's to know (it's opaque): "*", and
  // the app checks that the message is from this frame.
  window.parent.postMessage(m, "*");
}

// The names of Excalidraw's font families, by the number elements use.
const FONT_NAMES = new Map<number, string>(Object.entries(FONT_FAMILY).map(([name, n]) => [n as number, name]));

// loadFonts loads the fonts the elements' text uses, for its characters.
async function loadFonts(els: readonly any[]) {
  const chars = new Map<string, Set<string>>();
  for (const e of els) {
    const name = e.type === "text" ? FONT_NAMES.get(e.fontFamily) : undefined;
    if (!name) continue;
    const font = `${e.fontSize}px "${name}"`;
    const set = chars.get(font) ?? new Set<string>();
    for (const c of e.originalText ?? e.text ?? "") set.add(c);
    chars.set(font, set);
  }
  await Promise.all([...chars].map(([font, set]) => document.fonts.load(font, [...set].join("")).catch(() => [])));
}

// fitView shows the whole scene: smaller if it doesn't fit, never bigger
// than life.
function fitView(a: ExcalidrawImperativeAPI) {
  if (!a.getSceneElements().length) return;
  a.scrollToContent(undefined, { fitToContent: true });
  if (a.getAppState().zoom.value > 1) {
    a.updateScene({ appState: { zoom: { value: 1 as any } }, captureUpdate: CaptureUpdateAction.NEVER });
    a.scrollToContent();
  }
}

interface SceneFile {
  elements: unknown[];
  appState?: { viewBackgroundColor?: string };
  files?: BinaryFiles;
}

function Canvas() {
  const api = useRef<ExcalidrawImperativeAPI | null>(null);
  const [initial, setInitial] = useState<{ elements: ReturnType<typeof restoreElements>; files?: BinaryFiles; bg?: string } | null>(null);
  const [theme, setTheme] = useState<Theme>(location.hash === "#light" ? "light" : "dark");
  // The page under Excalidraw, in its theme too (canvas.html).
  useEffect(() => void document.documentElement.classList.toggle("light", theme === "light"), [theme]);
  // The scene's version when it last matched the file: a change past it
  // is saved.
  const synced = useRef(-1);
  const sentFiles = useRef(new Set<string>());
  const timer = useRef<number | undefined>(undefined);
  const saving = useRef<number>(0); // the save in flight's id, 0 if none
  const again = useRef(false);
  const seq = useRef(0);
  const started = useRef(false);
  // A scene that came before Excalidraw was ready for it.
  const pending = useRef<{ file: SceneFile; version: number } | null>(null);

  // show puts the file's scene on screen: the first one as the canvas,
  // later ones merged into it.
  function show(scene: string, version: number) {
    const file: SceneFile = JSON.parse(scene);
    if (started.current) return merge(file, version);
    started.current = true;
    const elements = restoreElements(file.elements as any, null, { refreshDimensions: true, repairBindings: true });
    synced.current = getSceneVersion(elements) === version ? version : -1;
    for (const id of Object.keys(file.files ?? {})) sentFiles.current.add(id);
    setInitial({ elements, files: file.files, bg: file.appState?.viewBackgroundColor });
  }

  // merge folds the file's scene into what's on screen.
  function merge(file: SceneFile, version: number) {
    const a = api.current;
    if (!a) {
      pending.current = { file, version };
      return;
    }
    const remote = restoreElements(file.elements as any, null, { refreshDimensions: true, repairBindings: true });
    const local = a.getSceneElementsIncludingDeleted();
    const empty = !a.getSceneElements().length; // a first diagram: show all of it
    const merged = reconcileElements(local, remote as RemoteExcalidrawElement[], a.getAppState());
    const files = Object.values(file.files ?? {}) as BinaryFileData[];
    if (files.length) a.addFiles(files);
    for (const f of files) sentFiles.current.add(f.id);
    a.updateScene({ elements: merged, captureUpdate: CaptureUpdateAction.NEVER });
    void settle(empty);
    if (getSceneVersion(merged) === version) synced.current = version;
    else schedule(); // what's on screen has changes the file doesn't
  }

  function save() {
    window.clearTimeout(timer.current);
    const a = api.current;
    if (!a) return;
    if (saving.current) {
      again.current = true;
      return;
    }
    const els = a.getSceneElementsIncludingDeleted();
    if (getSceneVersion(els) === synced.current) return;
    const fresh: BinaryFiles = {};
    for (const [id, f] of Object.entries(a.getFiles())) if (!sentFiles.current.has(id)) fresh[id] = f;
    const id = ++seq.current;
    saving.current = id;
    for (const fid of Object.keys(fresh)) sentFiles.current.add(fid);
    post({ type: "save", id, elements: JSON.stringify(els), files: Object.keys(fresh).length ? JSON.stringify(fresh) : "" });
  }

  function saved(m: Extract<ToFrame, { type: "saved" }>) {
    if (m.id !== saving.current) return;
    saving.current = 0;
    if (m.scene !== undefined && m.version !== undefined) show(m.scene, m.version);
    if (again.current) {
      again.current = false;
      save();
    }
  }

  function schedule() {
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(save, SAVE_AFTER_MS);
  }

  useEffect(() => {
    const onMessage = (e: MessageEvent) => {
      if (e.source !== window.parent) return;
      const m = e.data as ToFrame;
      switch (m?.type) {
        case "init":
          setTheme(m.theme === "light" ? "light" : "dark");
          show(m.scene, m.version);
          break;
        case "scene":
          show(m.scene, m.version);
          break;
        case "saved":
          saved(m);
          break;
        case "theme":
          setTheme(m.theme === "light" ? "light" : "dark");
          break;
      }
    };
    // The app's shortcuts are the app's here too (⌘K, ⌘L, ⌘B, ⌘1…), as in
    // the terminal: they go to the app, and Excalidraw never sees them.
    // ⌘F stays: it's Excalidraw's search, and the app's find is the
    // terminal's. What's unsaved is saved first, since the app may take
    // the canvas off screen.
    const onKey = (e: KeyboardEvent) => {
      const a = actionOf(e);
      if (!((a && a !== "find") || isSidebarKey(e)) || isTextEditKey(e)) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      save();
      post({ type: "key", key: e.key, code: e.code, metaKey: e.metaKey, ctrlKey: e.ctrlKey, shiftKey: e.shiftKey, altKey: e.altKey });
    };
    // Leaving the frame (a click in the app) saves too.
    const onBlur = () => save();
    window.addEventListener("message", onMessage);
    window.addEventListener("keydown", onKey, true);
    window.addEventListener("blur", onBlur);
    window.addEventListener("pagehide", onBlur);
    post({ type: "ready" });
    return () => {
      window.removeEventListener("message", onMessage);
      window.removeEventListener("keydown", onKey, true);
      window.removeEventListener("blur", onBlur);
      window.removeEventListener("pagehide", onBlur);
    };
  }, []);

  // Text is measured when it's restored, before its font may have
  // loaded (Excalidraw loads fonts for the scene it starts with, not for
  // what a merge brings, and then redraws text without measuring it
  // again): load the fonts the scene's text uses, then measure it again.
  // That changes no version, so it isn't a change to save.
  const settling = useRef<Promise<void>>(Promise.resolve());
  function settle(fit: boolean) {
    // One at a time, in order: a merge's text is measured after the last.
    settling.current = settling.current.then(async () => {
      const a = api.current;
      if (!a) return;
      await loadFonts(a.getSceneElements());
      const els = restoreElements(a.getSceneElementsIncludingDeleted() as any, null, { refreshDimensions: true, repairBindings: true });
      a.updateScene({ elements: els, captureUpdate: CaptureUpdateAction.NEVER });
      if (fit) fitView(a);
    });
    return settling.current;
  }

  useEffect(() => {
    const again = () => void settle(false);
    document.fonts.addEventListener("loadingdone", again);
    return () => document.fonts.removeEventListener("loadingdone", again);
  }, []);

  if (!initial) return null;
  return (
    <Excalidraw
      theme={theme}
      initialData={{ elements: initial.elements, files: initial.files, appState: { viewBackgroundColor: initial.bg ?? "#ffffff" }, scrollToContent: true }}
      excalidrawAPI={(a) => {
        api.current = a;
        const p = pending.current;
        pending.current = null;
        if (p) merge(p.file, p.version);
        requestAnimationFrame(() => void settle(true));
      }}
      onChange={() => schedule()}
      // Never load a page into the canvas, and open links through the app,
      // which asks first: never in this frame.
      validateEmbeddable={() => false}
      onLinkOpen={(el, ev) => {
        ev.preventDefault();
        if (el.link) post({ type: "link", url: el.link });
      }}
      UIOptions={{ canvasActions: { loadScene: false, saveToActiveFile: false, export: false, saveAsImage: false, toggleTheme: false } }}
    >
      <MainMenu>
        <MainMenu.DefaultItems.SearchMenu />
        <MainMenu.DefaultItems.ChangeCanvasBackground />
        <MainMenu.DefaultItems.ClearCanvas />
        <MainMenu.DefaultItems.Help />
      </MainMenu>
    </Excalidraw>
  );
}

createRoot(document.getElementById("root") as HTMLElement).render(
  <StrictMode>
    <Canvas />
  </StrictMode>,
);
