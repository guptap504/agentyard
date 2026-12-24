// The canvas's page: Excalidraw, on a drawing the agent changes with its
// canvas tools while the user draws. Both sides' changes are merged element
// by element (Excalidraw's reconcileElements; the daemon does the same), so
// neither undoes the other: the later change to an element wins.
import { useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { CaptureUpdateAction, Excalidraw, FONT_FAMILY, MainMenu, getSceneVersion, reconcileElements, restoreElements } from "@excalidraw/excalidraw";
import type { BinaryFileData, BinaryFiles, ExcalidrawImperativeAPI } from "@excalidraw/excalidraw/types";
import type { RemoteExcalidrawElement } from "@excalidraw/excalidraw/data/reconcile";
import "@excalidraw/excalidraw/index.css";
import "./canvas.css";
import * as app from "./app";

window.EXCALIDRAW_ASSET_PATH = "/"; // its fonts are the app's (build.mjs)

const SAVE_AFTER_MS = 400;

function paint(t: app.Theme) {
  document.documentElement.classList.toggle("light", t === "light");
}
paint(app.start.theme);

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

// drawing says whether the user is in the middle of something: a shape, a
// drag, a text.
function drawing(a: ExcalidrawImperativeAPI): boolean {
  const s = a.getAppState();
  return s.cursorButton === "down" || !!s.newElement || !!s.multiElement || !!s.editingTextElement || !!s.editingLinearElement;
}

// restore makes elements Excalidraw's own. An agent may have written one it
// can't read: that one is left out, and the file keeps it, as a save says
// nothing of it.
function restore(elements: readonly unknown[]) {
  const all = (els: readonly unknown[]) => restoreElements(els as any, null, { refreshDimensions: true, repairBindings: true });
  // The daemon makes rectangles of embedded pages: should one come all the
  // same, it isn't shown.
  elements = elements.filter((e) => !["iframe", "embeddable"].includes((e as any)?.type));
  try {
    return all(elements);
  } catch {
    return all(
      elements.filter((e) => {
        try {
          all([e]);
          return true;
        } catch (err) {
          console.error("canvas: an element can't be read", (e as any)?.id, err);
          return false;
        }
      }),
    );
  }
}

function Canvas() {
  const api = useRef<ExcalidrawImperativeAPI | null>(null);
  const [initial, setInitial] = useState<{ elements: ReturnType<typeof restoreElements>; files?: BinaryFiles; bg?: string } | null>(null);
  const [theme, setTheme] = useState(app.start.theme);
  useEffect(() => paint(theme), [theme]);
  // The scene's version when it last matched the file: a change past it is
  // saved.
  const synced = useRef(-1);
  // The version last saved. Saving it again changes nothing, even where the
  // daemon and Excalidraw count a scene's version differently: without this
  // the two would save for ever.
  const sent = useRef(-1);
  const sentFiles = useRef(new Set<string>());
  const timer = useRef<number | undefined>(undefined);
  const saving = useRef<Promise<void> | null>(null);
  const again = useRef(false);
  const started = useRef(false);
  // A scene that came before Excalidraw was ready for it.
  const pending = useRef<app.Scene | null>(null);

  // show puts the file's scene on screen: the first one as the canvas, later
  // ones merged into it.
  function show(s: app.Scene) {
    if (started.current) return merge(s);
    started.current = true;
    const elements = restore(s.scene.elements);
    synced.current = getSceneVersion(elements) === s.version ? s.version : -1;
    for (const id of Object.keys(s.scene.files ?? {})) sentFiles.current.add(id);
    setInitial({ elements, files: s.scene.files as BinaryFiles | undefined, bg: s.scene.appState?.viewBackgroundColor });
  }

  // merge folds the file's scene into what's on screen.
  function merge(s: app.Scene) {
    const a = api.current;
    if (!a) {
      pending.current = s;
      return;
    }
    const local = a.getSceneElementsIncludingDeleted();
    const empty = !a.getSceneElements().length; // a first diagram: show all of it
    const merged = reconcileElements(local, restore(s.scene.elements) as RemoteExcalidrawElement[], a.getAppState());
    const files = Object.values(s.scene.files ?? {}) as BinaryFileData[];
    if (files.length) a.addFiles(files);
    for (const f of files) sentFiles.current.add(f.id);
    a.updateScene({ elements: merged, captureUpdate: CaptureUpdateAction.NEVER });
    void settle(empty);
    if (getSceneVersion(merged) === s.version) synced.current = s.version;
    else schedule(); // what's on screen has changes the file doesn't
  }

  // save saves what the file doesn't have yet, once more if something changed
  // meanwhile. The app shows why one failed; the next change tries again.
  function save(): Promise<void> {
    window.clearTimeout(timer.current);
    if (saving.current) {
      again.current = true;
      return saving.current;
    }
    const a = api.current;
    const els = a?.getSceneElementsIncludingDeleted();
    if (!a || !els) return Promise.resolve();
    const version = getSceneVersion(els);
    if (version === synced.current || version === sent.current) return Promise.resolve();
    const fresh: BinaryFiles = {};
    for (const [id, f] of Object.entries(a.getFiles())) if (!sentFiles.current.has(id)) fresh[id] = f;
    const run = async () => {
      try {
        const s = await app.save(els, fresh);
        sent.current = version;
        for (const id of Object.keys(fresh)) sentFiles.current.add(id);
        saving.current = null;
        show(s);
      } catch {
        saving.current = null;
      }
      if (again.current) {
        again.current = false;
        await save();
      }
    };
    return (saving.current = run());
  }

  function schedule() {
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(save, SAVE_AFTER_MS);
  }

  // pull shows the file as it is now. One at a time, so that an older answer
  // never comes last.
  const pulls = useRef<Promise<void>>(Promise.resolve());
  function pull() {
    pulls.current = pulls.current.then(() => app.load().then(show)).catch(() => {}); // the app says why
  }

  useEffect(() => {
    app.onApp((m) => {
      if (m.name === "theme") setTheme(m.value === "light" ? "light" : "dark");
      if (m.name === "changed") pull();
      if (m.name === "flush") void save().then(app.flushed);
    });
    // The app's shortcuts are the app's here too, as in a terminal:
    // Excalidraw never sees them, and as nothing here handles them (no
    // preventDefault) the web view gives them back to the window. What's
    // unsaved is saved first, since the app may take the canvas off screen.
    const onKey = (e: KeyboardEvent) => {
      if (!app.isAppKey(e)) return;
      e.stopImmediatePropagation();
      void save();
    };
    const onBlur = () => void save(); // a click in the app
    window.addEventListener("keydown", onKey, true);
    window.addEventListener("blur", onBlur);
    pull();
  }, []);

  // Text is measured when it's restored, before its font may have loaded
  // (Excalidraw loads fonts for the scene it starts with, not for what a
  // merge brings, and then redraws text without measuring it again): load the
  // fonts the scene's text uses, then measure it again. That changes no
  // version, so it isn't a change to save.
  const settling = useRef<Promise<void>>(Promise.resolve());
  const unsettled = useRef<{ fit: boolean } | null>(null);
  function settle(fit: boolean) {
    // One at a time, in order: a merge's text is measured after the last.
    settling.current = settling.current.then(async () => {
      const a = api.current;
      if (!a) return;
      await loadFonts(a.getSceneElements());
      // Not under the user's hand: restoring makes every element anew, and
      // the one being drawn would be lost. It's done once they let go.
      if (drawing(a)) {
        unsettled.current = { fit: fit || !!unsettled.current?.fit };
        return;
      }
      a.updateScene({ elements: restore(a.getSceneElementsIncludingDeleted()), captureUpdate: CaptureUpdateAction.NEVER });
      if (fit) fitView(a);
    });
    return settling.current;
  }

  useEffect(() => {
    const measure = () => void settle(false);
    document.fonts.addEventListener("loadingdone", measure);
    return () => document.fonts.removeEventListener("loadingdone", measure);
  }, []);

  if (!initial) return null;
  return (
    <Excalidraw
      autoFocus
      theme={theme}
      initialData={{ elements: initial.elements, files: initial.files, appState: { viewBackgroundColor: initial.bg ?? "#ffffff" }, scrollToContent: true }}
      excalidrawAPI={(a) => {
        api.current = a;
        const p = pending.current;
        pending.current = null;
        if (p) merge(p);
        requestAnimationFrame(() => void settle(true));
      }}
      onChange={() => {
        schedule();
        const u = unsettled.current;
        if (!u || !api.current || drawing(api.current)) return;
        unsettled.current = null;
        void settle(u.fit);
      }}
      // Never load a page into the canvas, and open links through the app,
      // which asks first.
      validateEmbeddable={() => false}
      onLinkOpen={(el, ev) => {
        ev.preventDefault();
        if (el.link) app.openLink(el.link);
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

createRoot(document.getElementById("root") as HTMLElement).render(<Canvas />);
