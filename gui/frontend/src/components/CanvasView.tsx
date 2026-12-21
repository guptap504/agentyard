import { useEffect, useRef, useState } from "react";
import { Browser } from "@wailsio/runtime";
import { CaptureUpdateAction, Excalidraw, MainMenu, getSceneVersion, reconcileElements, restoreElements } from "@excalidraw/excalidraw";
import type { BinaryFileData, BinaryFiles, ExcalidrawImperativeAPI } from "@excalidraw/excalidraw/types";
import type { RemoteExcalidrawElement } from "@excalidraw/excalidraw/data/reconcile";
import "@excalidraw/excalidraw/index.css";
import { Svc, errText, on } from "@/lib/api";

// Excalidraw's fonts come from the app, never a CDN: the build copies them
// to /excalidraw/fonts (vite.config.ts); the dev server serves them from
// node_modules. (A font missing there still falls back to esm.sh.)
(window as any).EXCALIDRAW_ASSET_PATH = import.meta.env.DEV ? "/node_modules/@excalidraw/excalidraw/dist/prod/" : "/excalidraw/";

interface SceneFile {
  elements: unknown[];
  appState?: { viewBackgroundColor?: string };
  files?: BinaryFiles;
}

interface CanvasEvent {
  agent: string;
  version: number;
}

const SAVE_AFTER_MS = 400;

// CanvasView is an agent's canvas: its scene file, which the agent changes
// with its canvas tools while you draw. Both sides merge element by element
// (Excalidraw's reconcileElements; the Go side does the same), so neither
// undoes the other: the later change to an element wins.
export default function CanvasView({ name }: { name: string }) {
  const api = useRef<ExcalidrawImperativeAPI | null>(null);
  const [initial, setInitial] = useState<{ elements: ReturnType<typeof restoreElements>; files?: BinaryFiles; bg?: string } | null>(null);
  const [err, setErr] = useState("");
  const [notes, setNotes] = useState<string[]>([]);
  // The local scene's version when it last matched the file: a change
  // past it is saved.
  const synced = useRef(-1);
  const sentFiles = useRef(new Set<string>());
  const timer = useRef<number | undefined>(undefined);
  const saving = useRef<Promise<void> | null>(null);
  const again = useRef(false);

  // merge folds the file's scene into what's on screen.
  function merge(file: SceneFile, version: number) {
    const a = api.current;
    if (!a) return;
    const remote = restoreElements(file.elements as any, null, { refreshDimensions: true, repairBindings: true });
    const local = a.getSceneElementsIncludingDeleted();
    const merged = reconcileElements(local, remote as RemoteExcalidrawElement[], a.getAppState());
    const files = Object.values(file.files ?? {}) as BinaryFileData[];
    if (files.length) a.addFiles(files);
    for (const f of files) sentFiles.current.add(f.id);
    a.updateScene({ elements: merged, captureUpdate: CaptureUpdateAction.NEVER });
    if (getSceneVersion(merged) === version) synced.current = version;
    else schedule(); // what's on screen has changes the file doesn't
  }

  async function pull() {
    try {
      const sc = await Svc.CanvasLoad(name);
      merge(JSON.parse(sc.scene), sc.version);
      setNotes(sc.notes ?? []);
    } catch (e) {
      setErr(errText(e));
    }
  }

  async function save() {
    const a = api.current;
    if (!a) return;
    if (saving.current) {
      again.current = true;
      return;
    }
    const els = a.getSceneElementsIncludingDeleted();
    if (getSceneVersion(els) === synced.current) return;
    const all = a.getFiles();
    const fresh: BinaryFiles = {};
    for (const [id, f] of Object.entries(all)) if (!sentFiles.current.has(id)) fresh[id] = f;
    saving.current = (async () => {
      try {
        const sc = await Svc.CanvasSave(name, JSON.stringify(els), Object.keys(fresh).length ? JSON.stringify(fresh) : "");
        for (const id of Object.keys(fresh)) sentFiles.current.add(id);
        merge(JSON.parse(sc.scene), sc.version);
        setErr("");
      } catch (e) {
        setErr(errText(e));
      }
    })();
    await saving.current;
    saving.current = null;
    if (again.current) {
      again.current = false;
      save();
    }
  }

  function schedule() {
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(save, SAVE_AFTER_MS);
  }

  // Text is measured when it's restored, which may be before Excalidraw's
  // fonts have loaded: measure it again once they have (that changes no
  // version, so it isn't a change to save).
  useEffect(() => {
    let t: number | undefined;
    const remeasure = () => {
      window.clearTimeout(t);
      t = window.setTimeout(() => {
        const a = api.current;
        if (!a) return;
        const els = restoreElements(a.getSceneElementsIncludingDeleted() as any, null, { refreshDimensions: true, repairBindings: true });
        a.updateScene({ elements: els, captureUpdate: CaptureUpdateAction.NEVER });
      }, 100);
    };
    document.fonts.addEventListener("loadingdone", remeasure);
    return () => {
      document.fonts.removeEventListener("loadingdone", remeasure);
      window.clearTimeout(t);
    };
  }, []);

  useEffect(() => {
    let live = true;
    Svc.CanvasLoad(name)
      .then((sc) => {
        if (!live) return;
        const file: SceneFile = JSON.parse(sc.scene);
        const elements = restoreElements(file.elements as any, null, { refreshDimensions: true, repairBindings: true });
        synced.current = getSceneVersion(elements) === sc.version ? sc.version : -1;
        for (const id of Object.keys(file.files ?? {})) sentFiles.current.add(id);
        setNotes(sc.notes ?? []);
        setInitial({ elements, files: file.files, bg: file.appState?.viewBackgroundColor });
      })
      .catch((e) => live && setErr(errText(e)));
    Svc.CanvasWatch(name, true).catch(() => {});
    const off = on<CanvasEvent>("canvas", (e) => {
      if (e.agent === name && e.version !== synced.current) pull();
    });
    return () => {
      live = false;
      off();
      Svc.CanvasWatch(name, false).catch(() => {});
      window.clearTimeout(timer.current);
      save(); // what's left unsaved
    };
  }, [name]);

  if (err && !initial) return <div className="p-6 text-sm text-red-300">Can't open the canvas: {err}</div>;
  if (!initial) return null;
  return (
    <div className="absolute inset-0 flex flex-col">
      {(err || notes.length > 0) && (
        <div className="shrink-0 border-b border-amber-500/30 bg-amber-500/10 px-3 py-1 text-xs text-amber-100">
          {err ? `Not saved: ${err}` : `Left out to keep the app safe: ${notes.join(", ")}.`}
        </div>
      )}
      <div className="relative min-h-0 flex-1">
        <Excalidraw
          theme="dark"
          initialData={{ elements: initial.elements, files: initial.files, appState: { viewBackgroundColor: initial.bg ?? "#ffffff" }, scrollToContent: true }}
          excalidrawAPI={(a) => (api.current = a)}
          onChange={() => schedule()}
          // Agents write this scene: never load a page into it, and open
          // links in the browser, not in the app.
          validateEmbeddable={() => false}
          onLinkOpen={(el, ev) => {
            ev.preventDefault();
            if (el.link && /^https?:\/\//i.test(el.link)) Browser.OpenURL(el.link);
          }}
          UIOptions={{ canvasActions: { loadScene: false, saveToActiveFile: false, toggleTheme: false } }}
        >
          <MainMenu>
            <MainMenu.DefaultItems.SaveAsImage />
            <MainMenu.DefaultItems.Export />
            <MainMenu.DefaultItems.SearchMenu />
            <MainMenu.DefaultItems.ChangeCanvasBackground />
            <MainMenu.DefaultItems.ClearCanvas />
            <MainMenu.DefaultItems.Help />
          </MainMenu>
        </Excalidraw>
      </div>
    </div>
  );
}
