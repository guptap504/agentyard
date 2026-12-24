// The editor tab's own chunk: a file tree of the project's folder (or its
// git changes, Changes.tsx), its open files as tabs, CodeMirror on the one
// on screen, a merge view when a file you changed changed on disk too, and
// a file's git diff. Every read and write goes
// through the daemon (Svc.File*), which keeps paths inside the folder; the
// agent needn't run.
//
// Open files live here, by agent, while the app runs: switching tabs or
// agents keeps them (their text, undo history and selection: CodeMirror's
// EditorState); closing the editor's tab forgets them.
//
// Watching: while the editor is on screen, each open file's size and mtime
// are polled every POLL_MS. A file you haven't changed is reloaded; one
// you have shows theirs (on disk) beside yours, to keep either or to save
// what you merge.
import { Fragment, useEffect, useRef, useState, useSyncExternalStore } from "react";
import { EditorView, keymap, lineNumbers } from "@codemirror/view";
import { EditorState, Transaction, type ChangeSpec, type Extension } from "@codemirror/state";
import { basicSetup } from "codemirror";
import { indentWithTab } from "@codemirror/commands";
import { gotoLine, openSearchPanel } from "@codemirror/search";
import { ChevronDown, ChevronRight, File, Files, Folder, FolderOpen, GitBranch, Keyboard, Link, Loader2, MoreHorizontal, RefreshCw, Save, TriangleExclamationPoint, X } from "lucide-react";
import { toast } from "sonner";
import { Svc, errText, type FileEntry, type FileStat } from "@/lib/api";
import { agent as agentOf, set as setStore, useStore } from "@/lib/store";
import { label as appLabel } from "@/lib/keys";
import { setEditorHooks } from "@/components/EditorTab";
import { confirmAction } from "@/components/Confirm";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuShortcut, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";
import { isMac } from "@/lib/platform";
import { editorTheme } from "./theme";
import { languageOf } from "./languages";
import { ChangesPanel, DiffView, changeCount, forgetGit, refreshGit, useGit, usePollGit, type DiffSel } from "./Changes";
import { groups, keyOf, label as keyLabel } from "./commands";
import { toggleComment } from "@codemirror/commands";

const POLL_MS = 1500;

interface Doc {
  path: string;
  lang: string;
  langExt: Extension;
  state: EditorState;
  disk: EditorState["doc"]; // the file as last read or saved
  base: FileStat; // its stat then
  dirty: boolean;
  saving?: boolean;
  // Changed on disk while you had changes: theirs (on disk now, with its
  // stat) and yours as they were then.
  conflict?: { theirs: string; stat: FileStat; mine: string };
  gone?: boolean; // deleted on disk (saving writes it again)
  problem?: string; // on disk it can't be read any more (too large, binary)
}

interface Dir {
  entries?: FileEntry[];
  truncated?: boolean;
  error?: string;
}

interface Session {
  agent: string;
  docs: Doc[];
  active: string; // the path on screen ("" = none)
  refused?: { path: string; why: string }; // a file that wasn't opened, and why
  dirs: Map<string, Dir>; // listed folders ("" = the project's)
  open: Set<string>; // expanded folders
  side: "files" | "changes"; // what the left side shows
  diff?: DiffSel; // a git diff on screen, in place of the open file
  v: number;
}

const sessions = new Map<string, Session>();

// Where the cursor is in each agent's file on screen, for the status bar:
// its own little store, so a cursor move redraws only the status bar.
interface Cursor {
  line: number;
  col: number;
  selected: number; // characters in the main selection
  ranges: number; // selections (cursors)
}
const cursors = new Map<string, Cursor>();
const cursorSubs = new Set<() => void>();

function noteCursor(agent: string, st: EditorState) {
  const r = st.selection.main;
  const line = st.doc.lineAt(r.head);
  const c: Cursor = { line: line.number, col: r.head - line.from + 1, selected: r.to - r.from, ranges: st.selection.ranges.length };
  const was = cursors.get(agent);
  if (was && was.line === c.line && was.col === c.col && was.selected === c.selected && was.ranges === c.ranges) return;
  cursors.set(agent, c);
  cursorSubs.forEach((f) => f());
}

function useCursor(agent: string): Cursor | undefined {
  return useSyncExternalStore(
    (f) => (cursorSubs.add(f), () => cursorSubs.delete(f)),
    () => cursors.get(agent),
  );
}
const views = new Map<string, EditorView>(); // the view on screen, by agent
const subs = new Set<() => void>();

function session(agent: string): Session {
  let s = sessions.get(agent);
  if (!s) {
    s = { agent, docs: [], active: "", dirs: new Map(), open: new Set(), side: "files", v: 0 };
    sessions.set(agent, s);
  }
  return s;
}

function bump(s: Session) {
  s.v++;
  subs.forEach((f) => f());
  const n = s.docs.filter((d) => d.dirty).length;
  setStore((st) => (st.editorDirty[s.agent] === n ? {} : { editorDirty: { ...st.editorDirty, [s.agent]: n } }));
}

function useSession(agent: string): Session {
  useSyncExternalStore(
    (f) => (subs.add(f), () => subs.delete(f)),
    () => session(agent).v,
  );
  return session(agent);
}

const doc = (s: Session, path: string) => s.docs.find((d) => d.path === path);
const statOf = (f: FileStat): FileStat => ({ path: f.path, exists: f.exists, size: f.size, mtime: f.mtime });
const baseName = (p: string) => p.slice(p.lastIndexOf("/") + 1);
const join = (dir: string, name: string) => (dir ? dir + "/" + name : name);
const dirName = (p: string) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "");

// tabName is a file's name on its tab, with its folder when another open
// file has the same name.
function tabName(s: Session, path: string): string {
  const name = baseName(path);
  if (s.docs.filter((d) => baseName(d.path) === name).length < 2) return name;
  return name + " · " + (dirName(path) || "./");
}

// ---- the files

async function loadDir(s: Session, path: string) {
  try {
    const l = await Svc.FileList(s.agent, path);
    s.dirs.set(path, { entries: l.entries ?? [], truncated: !!l.truncated });
  } catch (e) {
    s.dirs.set(path, { error: errText(e) });
  }
  bump(s);
}

function toggleDir(s: Session, path: string) {
  if (s.open.has(path)) s.open.delete(path);
  else {
    s.open.add(path);
    if (!s.dirs.has(path)) void loadDir(s, path);
  }
  bump(s);
}

// refresh lists every folder on screen again.
function refresh(s: Session) {
  for (const p of ["", ...s.open]) if (s.dirs.has(p)) void loadDir(s, p);
}

function extensions(agent: string, path: string, lang: Extension, crlf: boolean): Extension[] {
  return [
    // Before basicSetup's keymaps: ⌘S (Ctrl+S elsewhere) is ours.
    keymap.of([{ key: "Mod-s", preventDefault: true, run: () => (void save(agent, path), true) }, indentWithTab]),
    basicSetup,
    editorTheme(),
    lang,
    crlf ? EditorState.lineSeparator.of("\r\n") : [],
  ];
}

async function openFile(s: Session, path: string) {
  s.diff = undefined;
  if (doc(s, path)) {
    s.active = path;
    s.refused = undefined;
    bump(s);
    return;
  }
  let f;
  try {
    f = await Svc.FileRead(s.agent, path);
  } catch (e) {
    s.refused = { path, why: errText(e) };
    s.active = "";
    bump(s);
    return;
  }
  const L = languageOf(path);
  let langExt: Extension = [];
  if (L.load) {
    try {
      langExt = await L.load();
    } catch {
      // plain text, then
    }
  }
  if (doc(s, path)) return; // opened twice at once
  const state = EditorState.create({ doc: f.content, extensions: extensions(s.agent, path, langExt, f.content.includes("\r\n")) });
  s.docs.push({ path, lang: L.name, langExt, state, disk: state.doc, base: statOf(f), dirty: false });
  s.active = path;
  s.refused = undefined;
  bump(s);
}

// setContent changes a doc to text, as little as it can (so the cursor
// stays where the text around it didn't change). Undo skips it unless
// history: a reload isn't yours to undo.
function setContent(s: Session, d: Doc, text: string, history = false) {
  const cur = d.state.doc.toString();
  if (cur === text) return;
  let from = 0;
  while (from < cur.length && from < text.length && cur.charCodeAt(from) === text.charCodeAt(from)) from++;
  let endA = cur.length,
    endB = text.length;
  while (endA > from && endB > from && cur.charCodeAt(endA - 1) === text.charCodeAt(endB - 1)) endA--, endB--;
  const changes: ChangeSpec = { from, to: endA, insert: text.slice(from, endB) };
  const spec = { changes, annotations: Transaction.addToHistory.of(history) };
  const v = views.get(s.agent);
  if (v && s.active === d.path && v.state === d.state) v.dispatch(spec);
  else d.state = d.state.update(spec).state;
  d.dirty = !d.state.doc.eq(d.disk);
}

// markSaved says the doc is on disk as text, with stat st.
function markSaved(d: Doc, st: FileStat, text: string) {
  d.disk = d.state.toText(text);
  d.base = statOf(st);
  d.dirty = !d.state.doc.eq(d.disk);
  d.gone = false;
  d.problem = undefined;
}

async function save(agent: string, path: string) {
  const s = session(agent);
  const d = doc(s, path);
  if (!d || d.saving || d.conflict) return;
  const text = d.state.doc.toString();
  d.saving = true;
  bump(s);
  try {
    const w = await Svc.FileWrite(agent, path, text, d.gone ? null : d.base);
    if (w.conflict) await checkDisk(s, d, true);
    else markSaved(d, w, text);
  } catch (e) {
    toast.error(`${path} wasn't saved`, { description: errText(e) });
  } finally {
    d.saving = false;
    bump(s);
  }
}

// checkDisk compares an open file with the file on disk: a change you
// haven't made is reloaded, one beside yours is a conflict.
async function checkDisk(s: Session, d: Doc, force = false) {
  let st: FileStat;
  try {
    st = await Svc.FileStat(s.agent, d.path);
  } catch {
    return; // the daemon or the link is away: the next poll tries again
  }
  if (!st.exists) {
    if (!d.gone) {
      d.gone = true;
      bump(s);
    }
    return;
  }
  if (!force && !d.gone && st.size === d.base.size && st.mtime === d.base.mtime) return;
  let f;
  try {
    f = await Svc.FileRead(s.agent, d.path);
  } catch (e) {
    d.problem = errText(e);
    bump(s);
    return;
  }
  if (!s.docs.includes(d)) return; // closed meanwhile
  const theirs = f.content;
  d.gone = false;
  d.problem = undefined;
  if (d.disk.toString() === theirs) {
    d.base = statOf(f); // touched, not changed
  } else if (!d.dirty) {
    setContent(s, d, theirs);
    markSaved(d, f, theirs);
  } else if (d.state.doc.toString() === theirs) {
    markSaved(d, f, theirs); // the same change as yours
  } else {
    d.conflict = { theirs, stat: statOf(f), mine: d.state.doc.toString() };
  }
  bump(s);
}

// resolve ends a conflict with text: theirs is on disk already; yours or
// a merge is saved over it (if it hasn't changed again since).
async function resolve(s: Session, d: Doc, text: string) {
  const c = d.conflict;
  if (!c) return;
  if (text === c.theirs) {
    d.conflict = undefined;
    setContent(s, d, text, true);
    markSaved(d, c.stat, text);
    bump(s);
    return;
  }
  d.saving = true;
  bump(s);
  try {
    const w = await Svc.FileWrite(s.agent, d.path, text, c.stat);
    if (w.conflict) {
      toast.warning(`${d.path} changed on disk again`, { description: "Here's what it is now." });
      d.conflict = undefined;
      d.saving = false;
      await checkDisk(s, d, true);
      return;
    }
    d.conflict = undefined;
    setContent(s, d, text, true);
    markSaved(d, w, text);
  } catch (e) {
    toast.error(`${d.path} wasn't saved`, { description: errText(e) });
  } finally {
    d.saving = false;
    bump(s);
  }
}

function closeDoc(s: Session, path: string, force = false) {
  const d = doc(s, path);
  if (!d) return;
  if (d.dirty && !force) {
    confirmAction({
      title: `Close ${baseName(path)} without saving?`,
      body: `Your changes to ${path} aren't saved, and closing it forgets them.`,
      action: "Discard changes",
      danger: true,
      run: () => closeDoc(s, path, true),
    });
    return;
  }
  const i = s.docs.indexOf(d);
  s.docs.splice(i, 1);
  if (s.active === path) s.active = s.docs[Math.min(i, s.docs.length - 1)]?.path ?? "";
  bump(s);
}

setEditorHooks({
  dirty: (agent) => (sessions.get(agent)?.docs ?? []).filter((d) => d.dirty).map((d) => d.path),
  closeFile: (agent) => {
    const s = sessions.get(agent);
    if (!s?.active) return false;
    closeDoc(s, s.active);
    return true;
  },
  find: (agent) => {
    const v = views.get(agent);
    if (v) openSearchPanel(v);
  },
  drop: (agent) => {
    const s = sessions.get(agent);
    if (!s) return;
    sessions.delete(agent);
    forgetGit(agent);
    s.docs = [];
    bump(s);
  },
});

// ---- the view

export default function Editor({ agent }: { agent: string }) {
  const s = useSession(agent);
  const a = useStore((st) => agentOf(agent, st));
  const host = useRef<HTMLDivElement>(null);
  const d = doc(s, s.active);
  const g = useGit(agent);
  usePollGit(agent);
  const showDiff = !!s.diff;

  // The project's folder, listed when the editor first shows.
  useEffect(() => {
    if (!s.dirs.has("")) void loadDir(s, "");
    else refresh(s);
  }, [agent]);

  // One CodeMirror view while the editor's on screen, showing the open
  // file's state; each change is kept in the file's doc.
  useEffect(() => {
    const parent = host.current;
    if (!parent) return;
    const view = new EditorView({
      parent,
      state: EditorState.create({ doc: "" }),
      dispatchTransactions: (trs, v) => {
        v.update(trs);
        noteCursor(agent, v.state);
        const cur = doc(s, s.active);
        if (!cur || trs[0].startState !== cur.state) return;
        const was = cur.dirty;
        cur.state = v.state;
        if (trs.some((t) => t.docChanged)) cur.dirty = !v.state.doc.eq(cur.disk);
        if (cur.dirty !== was) bump(s);
      },
    });
    views.set(agent, view);
    return () => {
      if (views.get(agent) === view) views.delete(agent);
      view.destroy();
    };
  }, [agent]);

  // The file on screen, as its doc has it (a reload of a file off screen
  // changes only its doc); the keyboard goes to it when it comes on screen.
  useEffect(() => {
    const view = views.get(agent);
    if (view && d && view.state !== d.state) view.setState(d.state);
    if (view && d) noteCursor(agent, view.state);
  }, [agent, s.v]);
  useEffect(() => {
    const view = views.get(agent);
    if (view && d && !d.conflict && !s.diff) requestAnimationFrame(() => view.focus());
  }, [agent, s.active, !d?.conflict, !s.diff]);

  // Watch the open files while the editor's on screen.
  useEffect(() => {
    let busy = false;
    const tick = async () => {
      if (busy) return;
      busy = true;
      try {
        for (const x of [...s.docs]) if (!x.conflict && !x.saving) await checkDisk(s, x);
      } finally {
        busy = false;
      }
    };
    void tick();
    const t = window.setInterval(tick, POLL_MS);
    return () => window.clearInterval(t);
  }, [agent]);

  const folder = a?.path ?? "";
  return (
    <div className="absolute inset-0 flex min-h-0 bg-background">
      <aside className="flex w-64 shrink-0 flex-col border-r border-border/60">
        <div className="flex h-8 shrink-0 items-center gap-0.5 border-b border-border/60 px-1">
          <SideTab on={s.side === "files"} title={folder || agent} onClick={() => ((s.side = "files"), bump(s))}>
            <Files className="size-3.5 shrink-0" />
            <span className="truncate">{folder ? folder.replace(/[\\/]+$/, "").split(/[\\/]/).pop() : agent}</span>
          </SideTab>
          <SideTab on={s.side === "changes"} title="The folder's git changes" onClick={() => ((s.side = "changes"), bump(s), void refreshGit(agent))} data-side-changes>
            <GitBranch className="size-3.5 shrink-0" />
            Changes
            {g.st?.repo && changeCount(g.st) > 0 && <span className="rounded bg-muted px-1 text-[10px] tabular-nums">{changeCount(g.st)}</span>}
          </SideTab>
          <span className="flex-1" />
          {s.side === "files" && (
            <Button variant="ghost" size="icon-xs" title="List the folders again" onClick={() => refresh(s)}>
              <RefreshCw />
            </Button>
          )}
        </div>
        {s.side === "files" ? (
          <div className="min-h-0 flex-1 overflow-auto py-1 text-xs" data-editor-tree>
            <Tree s={s} path="" depth={0} />
          </div>
        ) : (
          <ChangesPanel
            agent={agent}
            diff={s.diff}
            onDiff={(x) => ((s.diff = x), bump(s))}
            onOpen={(p) => void openFile(s, p)}
          />
        )}
      </aside>
      <main className="flex min-w-0 flex-1 flex-col">
        <div className="flex h-8 shrink-0 items-stretch border-b border-border/60">
          <FileTabs s={s} />
          <EditorMenu s={s} d={showDiff || d?.conflict ? undefined : d} />
        </div>
        {d && !showDiff && <Banner s={s} d={d} />}
        <div className="relative min-h-0 flex-1">
          <div ref={host} className={cn("absolute inset-0", (!d || d.conflict || showDiff) && "invisible")} data-editor-view />
          {d?.conflict && !showDiff && <Merge key={d.path + d.conflict.stat.mtime} s={s} d={d} />}
          {s.diff && <DiffView agent={agent} sel={s.diff} onClose={() => ((s.diff = undefined), bump(s))} onOpen={(p) => void openFile(s, p)} />}
          {!d && !showDiff && <Empty s={s} />}
        </div>
        <StatusBar agent={agent} d={showDiff ? undefined : d} />
      </main>
    </div>
  );
}

function SideTab({ on, children, ...p }: { on: boolean; children: React.ReactNode } & React.ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button
      {...p}
      className={cn(
        "flex h-6 min-w-0 items-center gap-1.5 rounded px-1.5 text-xs",
        on ? "bg-accent/70 font-medium text-foreground" : "text-muted-foreground hover:bg-accent/40 hover:text-foreground",
      )}
    >
      {children}
    </button>
  );
}

function Tree({ s, path, depth }: { s: Session; path: string; depth: number }) {
  const dir = s.dirs.get(path);
  const pad = { paddingLeft: 8 + depth * 12 };
  if (!dir) {
    return (
      <div className="flex h-6 items-center gap-1.5 text-muted-foreground" style={pad}>
        <Loader2 className="size-3 animate-spin" /> listing…
      </div>
    );
  }
  if (dir.error) {
    return (
      <div className="py-1 pr-2 text-red-700 dark:text-red-300" style={pad}>
        {dir.error}
      </div>
    );
  }
  const entries = dir.entries ?? [];
  if (!entries.length && depth === 0) return <div className="px-3 py-1 text-muted-foreground">This folder is empty.</div>;
  return (
    <>
      {entries.map((e) => {
        const p = join(path, e.name);
        const open = s.open.has(p);
        const d = doc(s, p);
        const row = cn(
          "flex h-6 w-full items-center gap-1.5 truncate pr-2 text-left hover:bg-accent/50",
          s.active === p && "bg-accent text-accent-foreground",
          e.outside && "text-muted-foreground/70 italic",
          e.name.startsWith(".") && !e.outside && "text-muted-foreground",
        );
        if (e.dir) {
          return (
            <Fragment key={e.name}>
              <button className={row} style={{ paddingLeft: 4 + depth * 12 }} onClick={() => toggleDir(s, p)} title={p}>
                {open ? <ChevronDown className="size-3 shrink-0" /> : <ChevronRight className="size-3 shrink-0" />}
                {open ? <FolderOpen className="size-3.5 shrink-0 text-sky-700/80 dark:text-sky-300/80" /> : <Folder className="size-3.5 shrink-0 text-sky-700/80 dark:text-sky-300/80" />}
                <span className="truncate">{e.name}</span>
                {e.link && <Link className="size-3 shrink-0 opacity-60" />}
              </button>
              {open && <Tree s={s} path={p} depth={depth + 1} />}
            </Fragment>
          );
        }
        return (
          <button
            key={e.name}
            className={row}
            style={{ paddingLeft: 20 + depth * 12 }}
            title={e.outside ? `${p}: a symlink that leads out of the project's folder, or nowhere` : p}
            onClick={() =>
              e.outside ? ((s.refused = { path: p, why: `${p} is a symlink that leads out of the project's folder (or nowhere), so the editor doesn't open it.` }), (s.active = ""), bump(s)) : void openFile(s, p)
            }
          >
            <File className="size-3.5 shrink-0 opacity-70" />
            <span className="truncate">{e.name}</span>
            {e.link && <Link className="size-3 shrink-0 opacity-60" />}
            {d?.dirty && <span aria-label="unsaved" className="ml-auto size-1.5 shrink-0 rounded-full bg-amber-600 dark:bg-amber-300" />}
          </button>
        );
      })}
      {dir.truncated && (
        <div className="py-1 text-muted-foreground" style={pad}>
          … and more, not listed
        </div>
      )}
    </>
  );
}

function FileTabs({ s }: { s: Session }) {
  return (
    <div className="flex min-w-0 flex-1 items-stretch overflow-x-auto text-xs" data-editor-tabs>
      {s.docs.map((d) => (
        <div
          key={d.path}
          className={cn(
            "group/ftab flex shrink-0 items-center gap-1 border-r border-border/60 pr-1 pl-3",
            s.active === d.path && !s.diff ? "bg-accent/60 text-foreground" : "text-muted-foreground hover:bg-accent/30 hover:text-foreground",
          )}
        >
          <button className="flex h-full items-center gap-1.5" title={d.path} onClick={() => ((s.active = d.path), (s.refused = undefined), (s.diff = undefined), bump(s))} onAuxClick={(e) => e.button === 1 && closeDoc(s, d.path)}>
            {tabName(s, d.path)}
            {d.conflict && <TriangleExclamationPoint className="size-3 text-amber-700 dark:text-amber-300" />}
          </button>
          <button
            aria-label={`Close ${d.path}`}
            onClick={() => closeDoc(s, d.path)}
            className="relative flex size-4 items-center justify-center rounded-sm hover:bg-foreground/15"
            data-dirty={d.dirty || undefined}
          >
            {d.dirty ? (
              <>
                <span aria-label="unsaved" className="size-2 rounded-full bg-amber-600 dark:bg-amber-300 group-hover/ftab:hidden" />
                <X className="hidden size-3 group-hover/ftab:block" />
              </>
            ) : (
              <X className={cn("size-3", s.active === d.path ? "opacity-100" : "opacity-0 group-hover/ftab:opacity-100")} />
            )}
          </button>
        </div>
      ))}
    </div>
  );
}

function Banner({ s, d }: { s: Session; d: Doc }) {
  const line = (tone: "amber" | "red" | "sky", body: React.ReactNode) => (
    <div
      className={cn(
        "flex shrink-0 items-center gap-3 border-b px-3 py-1.5 text-xs",
        tone === "amber" && "border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-100",
        tone === "red" && "border-red-500/30 bg-red-500/10 text-red-800 dark:text-red-100",
        tone === "sky" && "border-sky-500/20 bg-sky-500/10 text-sky-800 dark:text-sky-100",
      )}
      data-editor-banner={tone}
    >
      {body}
    </div>
  );
  if (d.conflict) {
    const c = d.conflict;
    return line(
      "amber",
      <>
        <span className="min-w-0 flex-1">
          <span className="font-medium">{d.path} changed on disk while you were editing it.</span> Theirs (on disk) is on the left, yours on the right: take their
          changes with the arrows, edit yours, then save.
        </span>
        <Button size="xs" variant="outline" disabled={d.saving} onClick={() => void resolve(s, d, c.theirs)}>
          Keep theirs
        </Button>
        <Button size="xs" variant="outline" disabled={d.saving} onClick={() => void resolve(s, d, c.mine)}>
          Keep yours
        </Button>
        <Button size="xs" disabled={d.saving} onClick={() => void resolve(s, d, merged.get(d) ?? c.mine)} data-merge-save>
          Save the merge
        </Button>
      </>,
    );
  }
  if (d.problem) return line("red", <span>On disk, {d.problem}. What's here is how it was.</span>);
  if (d.gone) return line("sky", <span>{d.path} was deleted on disk. Saving writes it again.</span>);
  return null;
}

// The merge view's right side (yours, edited), by doc.
const merged = new WeakMap<Doc, string>();

function Merge({ s, d }: { s: Session; d: Doc }) {
  const ref = useRef<HTMLDivElement>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    const c = d.conflict;
    const parent = ref.current;
    if (!c || !parent) return;
    let mv: { destroy(): void } | null = null;
    let live = true;
    import("@codemirror/merge").then(
      ({ MergeView }) => {
        if (!live) return;
        merged.set(d, c.mine);
        const m = new MergeView({
          parent,
          revertControls: "a-to-b",
          collapseUnchanged: { margin: 3, minSize: 6 },
          a: { doc: c.theirs, extensions: [lineNumbers(), editorTheme(), d.langExt, EditorState.readOnly.of(true), EditorView.editable.of(false)] },
          b: {
            doc: c.mine,
            extensions: [
              keymap.of([{ key: "Mod-s", preventDefault: true, run: () => (void resolve(s, d, merged.get(d) ?? c.mine), true) }]),
              basicSetup,
              editorTheme(),
              d.langExt,
              EditorView.updateListener.of((u) => u.docChanged && merged.set(d, u.state.doc.toString())),
            ],
          },
        });
        mv = m;
      },
      (e) => live && setErr(errText(e)),
    );
    return () => {
      live = false;
      mv?.destroy();
    };
  }, [d]);
  return (
    <div className="absolute inset-0 flex flex-col">
      <div className="flex shrink-0 text-[11px] text-muted-foreground">
        <div className="flex-1 border-r border-border/60 px-3 py-1">theirs: on disk now</div>
        <div className="flex-1 px-3 py-1">yours: what you'll save</div>
      </div>
      {err && <div className="p-3 text-xs text-red-700 dark:text-red-300">{err}</div>}
      <div ref={ref} className="editor-merge min-h-0 flex-1 overflow-auto" data-editor-merge />
    </div>
  );
}

function Empty({ s }: { s: Session }) {
  if (s.refused) {
    return (
      <div className="flex h-full items-center justify-center p-10" data-editor-refused>
        <div className="max-w-md rounded-md border border-amber-500/30 bg-amber-500/10 p-4 text-sm text-amber-800 dark:text-amber-100 select-text">
          <div className="mb-1 flex items-center gap-2 font-medium">
            <TriangleExclamationPoint className="size-4" /> Not opened
          </div>
          {s.refused.why}
        </div>
      </div>
    );
  }
  return (
    <div className="flex h-full items-center justify-center p-10 text-center text-sm text-muted-foreground">
      <div>
        <p>Open a file from the folder on the left.</p>
        <p className="mt-2 text-xs">A file the agent changes reloads if you haven't changed it too.</p>
        <dl className="mx-auto mt-5 grid w-max grid-cols-[auto_auto] gap-x-4 gap-y-1.5 text-left text-xs">
          {[
            [keyLabel("Mod-s"), "Save"],
            [keyOf(openSearchPanel), "Find and replace"],
            [keyOf(gotoLine), "Go to line"],
            [keyOf(toggleComment), "Comment the line"],
          ]
            .filter(([k]) => k)
            .map(([k, t]) => (
              <Fragment key={t}>
                <dt className="text-right">
                  <Kbd>{k}</Kbd>
                </dt>
                <dd>{t}</dd>
              </Fragment>
            ))}
        </dl>
        <p className="mt-4 text-xs">
          Every command and its key is in the <MoreHorizontal className="inline size-3.5 align-[-2px]" /> menu above.
        </p>
      </div>
    </div>
  );
}

function StatusBar({ agent, d }: { agent: string; d: Doc | undefined }) {
  const c = useCursor(agent);
  return (
    <div className="flex h-6 shrink-0 items-center gap-3 border-t border-border/60 px-3 text-[11px] text-muted-foreground">
      {d ? (
        <>
          <span className="truncate font-mono">{d.path}</span>
          <span>{d.lang}</span>
          {c && !d.conflict && (
            <button
              className="ml-auto tabular-nums hover:text-foreground"
              title={`Go to line${keyOf(gotoLine) ? " (" + keyOf(gotoLine) + ")" : ""}`}
              onClick={() => runCommand(agent, gotoLine)}
              data-editor-cursor
            >
              Ln {c.line}, Col {c.col}
              {c.ranges > 1 ? ` · ${c.ranges} cursors` : c.selected > 0 ? ` · ${c.selected} selected` : ""}
            </button>
          )}
          <span className={c && !d.conflict ? "" : "ml-auto"}>{d.saving ? "saving…" : d.conflict ? "changed on disk too" : d.dirty ? "unsaved" : "saved"}</span>
        </>
      ) : (
        <span>No file open</span>
      )}
    </div>
  );
}

// runCommand runs a CodeMirror command on the agent's file on screen, with
// the keyboard back in it (a menu had it).
function runCommand(agent: string, run: (v: EditorView) => boolean) {
  const v = views.get(agent);
  if (!v) return;
  requestAnimationFrame(() => {
    v.focus();
    run(v);
  });
}

// EditorMenu is the editor's ⋯ menu: every command, with its key on this
// platform (read from CodeMirror's keymaps: commands.ts), and none where
// the app takes that key first.
function EditorMenu({ s, d }: { s: Session; d: Doc | undefined }) {
  const off = !d;
  // A chosen item puts the keyboard where it goes (the file, or a box the
  // command opens), so the menu mustn't put it back on its button.
  const chose = useRef(false);
  const pick = (f: () => void) => () => {
    chose.current = true;
    f();
  };
  const close = appLabel("close-window");
  const sheet = appLabel("shortcuts");
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={<button className="flex w-8 shrink-0 items-center justify-center border-l border-border/60 text-muted-foreground hover:bg-accent/40 hover:text-foreground" title="Editor commands and their keys" data-editor-menu />}
      >
        <MoreHorizontal className="size-4" />
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        className="max-h-[70vh] min-w-72 overflow-y-auto"
        finalFocus={() => {
          const c = chose.current;
          chose.current = false;
          return !c;
        }}
      >
        <DropdownMenuGroup>
          <DropdownMenuLabel>File</DropdownMenuLabel>
          <DropdownMenuItem disabled={off || !d?.dirty} onClick={pick(() => d && (void save(s.agent, d.path), runCommand(s.agent, () => true)))}>
            <Save className="size-3.5" /> Save
            <DropdownMenuShortcut>{keyLabel("Mod-s")}</DropdownMenuShortcut>
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={off}
            onClick={pick(() => {
              if (!d) return;
              const asks = d.dirty; // then its dialog has the keyboard
              closeDoc(s, d.path);
              if (!asks) runCommand(s.agent, () => true);
            })}
          >
            <X className="size-3.5" /> Close the file
            <DropdownMenuShortcut>{close}</DropdownMenuShortcut>
          </DropdownMenuItem>
        </DropdownMenuGroup>
        {groups.map((g) => (
          <Fragment key={g.title}>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              <DropdownMenuLabel>{g.title}</DropdownMenuLabel>
              {g.items.map((it) => (
                <DropdownMenuItem key={it.text} disabled={off} onClick={pick(() => runCommand(s.agent, it.run))}>
                  <span className="pl-5">{it.text}</span>
                  <DropdownMenuShortcut>{keyOf(it.run)}</DropdownMenuShortcut>
                </DropdownMenuItem>
              ))}
            </DropdownMenuGroup>
          </Fragment>
        ))}
        <DropdownMenuSeparator />
        <DropdownMenuItem onClick={pick(() => setStore({ shortcuts: true }))}>
          <Keyboard className="size-3.5" /> All keyboard shortcuts
          {/* On macOS ⌘/ comments the line while you're in the text. */}
          <DropdownMenuShortcut>{isMac ? "" : sheet}</DropdownMenuShortcut>
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
