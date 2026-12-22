// The app's state: the mesh (pushed by the service), the daemon's progress,
// what's on screen, and each open agent's windows. One store, read with
// useStore(selector); actions are plain functions.
import { useRef, useSyncExternalStore } from "react";
import { Svc, on, errText, type Agent, type Info, type ProgressEvent, type Snapshot, type TabState, type TermEnd, type Win } from "./api";
import { isTick, withRate } from "./download";

export type View =
  | { kind: "agent"; agent: string }
  | { kind: "messages" }
  | { kind: "activity" }
  | { kind: "peers" }
  | { kind: "machines" }
  | { kind: "home" };

export interface Spot {
  agent: string;
  window: string; // window ID
}

export interface State {
  info: Info | null;
  snap: Snapshot | null;
  progress: ProgressEvent[]; // the latest, oldest first
  view: View;
  windows: Record<string, Win[]>; // open agents' windows
  active: Record<string, string>; // each open agent's window on screen
  canvas: Record<string, boolean>; // agents whose canvas tab is on screen (in place of the window)
  opening: Record<string, boolean>; // Open in flight (may be starting it)
  openError: Record<string, string>;
  last: Spot | null; // the window you were on before (⌘⌫: back)
  lastView: View | null; // the page you were on before, window or not
  palette: boolean; // ⌘K: commands
  switcher: boolean; // ⌘L: agents and their windows
  shortcuts: boolean; // ⌘/: the keyboard shortcuts sheet
  stopOpen: boolean; // the Stop agentyard… dialog
  addOpen: boolean;
  addHost: string; // the machine the add dialog starts on ("" = this one)
  orchOpen: boolean; // the Add an orchestrator dialog
  sidebar: boolean; // the sidebar is shown (⌘B); remembered across launches
  settingsFor: string; // agent whose settings sheet is open ("" = none)
  settingsPort: string; // a port the settings sheet opens with, added to its ports (unsaved)
  tabState: Record<string, TabState>; // open agents' tabs' state and ports
  bellsSeen: Record<string, Record<string, number>>; // per agent, per window: the bells you've seen
  hostFor: string; // linked machine whose sheet is open ("" = none)
  // The add-a-machine dialog: open with what to fill in (update: run it
  // again for a machine that's there); null = closed.
  machineAdd: { name?: string; target?: string; sshArgs?: string[]; update?: boolean } | null;
}

const MAX_PROGRESS = 600;

let state: State = {
  info: null,
  snap: null,
  progress: [],
  view: { kind: "home" },
  windows: {},
  active: {},
  canvas: {},
  opening: {},
  openError: {},
  last: null,
  lastView: null,
  palette: false,
  switcher: false,
  shortcuts: false,
  stopOpen: false,
  addOpen: false,
  addHost: "",
  orchOpen: false,
  sidebar: localStorage.getItem("agentyard.sidebar") !== "hidden",
  settingsFor: "",
  settingsPort: "",
  tabState: {},
  bellsSeen: {},
  hostFor: "",
  machineAdd: null,
};

const subs = new Set<() => void>();

export function getState(): State {
  return state;
}

export function set(patch: Partial<State> | ((s: State) => Partial<State>)) {
  const p = typeof patch === "function" ? patch(state) : patch;
  state = { ...state, ...p };
  for (const f of subs) f();
}

// subscribe calls f after every change; it returns the unsubscribe.
export function subscribe(f: () => void) {
  subs.add(f);
  return () => {
    subs.delete(f);
  };
}

// useStore reads a slice of the state. Selectors may build new arrays or
// objects: the result keeps its identity while it's shallowly equal, so
// React neither loops nor re-renders for nothing. It's computed again for
// a new state or a new selector (one closing over props is new each
// render, and may read another slice).
export function useStore<T>(sel: (s: State) => T): T {
  const cache = useRef<{ state: State | null; sel: unknown; value: T }>({ state: null, sel: null, value: undefined as T });
  const get = () => {
    const c = cache.current;
    if (c.state === state && c.sel === sel) return c.value;
    const v = sel(state);
    c.state = state;
    c.sel = sel;
    if (!shallowEqual(c.value, v)) c.value = v;
    return c.value;
  };
  return useSyncExternalStore(subscribe, get);
}

function shallowEqual(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== "object" || typeof b !== "object" || !a || !b) return false;
  if (Array.isArray(a) !== Array.isArray(b)) return false;
  const ka = Object.keys(a);
  const kb = Object.keys(b);
  if (ka.length !== kb.length) return false;
  for (const k of ka) if (!Object.is((a as any)[k], (b as any)[k])) return false;
  return true;
}

// ---- reading

export function agents(s: State = state): Agent[] {
  return s.snap?.agents ?? [];
}

export function agent(name: string, s: State = state): Agent | undefined {
  return agents(s).find((a) => a.address === name);
}

export function current(s: State = state): Spot | null {
  if (s.view.kind !== "agent") return null;
  const w = s.active[s.view.agent];
  return w ? { agent: s.view.agent, window: w } : null;
}

// ---- starting up

let started = false;

export function start() {
  if (started) return;
  started = true;
  Svc.Info().then((info) => set({ info }));
  Svc.Snapshot().then((snap) => set({ snap }));
  on<Snapshot>("snapshot", (snap) => {
    set({ snap });
    pruneStopped(snap);
    // The agent on screen was removed: back home. (Not while the mesh
    // can't be read, when no agent is listed.)
    const v = state.view;
    if (v.kind === "agent" && !snap.error && !(snap.agents ?? []).some((a) => a.address === v.agent)) set({ view: { kind: "home" } });
  });
  on<ProgressEvent>("progress", (raw) => set((s) => ({ progress: addProgress(s.progress, withRate(raw)) })));
  on<TermEnd>("term-end", (e) => windowEnded(e.agent, e.window));
  on<string>("windows-changed", (name) => windowsChanged(name));
  on<string>("tabstate-changed", (name) => tabStateChanged(name));
}

// addProgress keeps e: a download's tick replaces the tick before it of the
// same agent and step (several a second would push the steps out).
export function addProgress(list: ProgressEvent[], e: ProgressEvent): ProgressEvent[] {
  if (isTick(e)) {
    for (let i = list.length - 1; i >= 0; i--) {
      const p = list[i];
      if (p.agent !== e.agent) continue;
      if (p.step === e.step && isTick(p)) {
        const next = list.slice();
        next[i] = e;
        return next;
      }
      break;
    }
  }
  return [...list.slice(-(MAX_PROGRESS - 1)), e];
}

// pruneStopped forgets the windows of agents that stopped.
function pruneStopped(snap: Snapshot) {
  const running = new Set((snap.agents ?? []).filter((a) => a.running).map((a) => a.address));
  forgetWindows(Object.keys(state.windows).filter((a) => !running.has(a)));
}

// restartAgent restarts an agent and, if its session was open, opens it
// again: the service let go of it, and a restart is often too quick for a
// snapshot to see it stopped, so nothing else would.
export async function restartAgent(name: string) {
  const wasOpen = !!state.windows[name];
  forgetWindows([name]);
  // "opening" until it's back: the view shows it coming, and doesn't open
  // the session while the restart replaces it.
  set((s) => ({ opening: { ...s.opening, [name]: true } }));
  try {
    await Svc.Restart(name);
  } finally {
    set((s) => ({ opening: { ...s.opening, [name]: false } }));
    const v = state.view;
    if (wasOpen && v.kind === "agent" && v.agent === name && agent(name)?.running !== false) await openAgent(name);
  }
}

function forgetWindows(gone: string[]) {
  if (!gone.length) return;
  set((s) => {
    const windows = { ...s.windows };
    const active = { ...s.active };
    const tabState = { ...s.tabState };
    for (const a of gone) {
      delete windows[a];
      delete active[a];
      delete tabState[a];
    }
    return { windows, active, tabState };
  });
}

// ---- navigation

function remember() {
  const c = current();
  if (c) set({ last: c });
  set({ lastView: state.view });
}

export function show(view: View) {
  remember();
  set({ view });
  Svc.Viewing(view.kind === "agent" ? view.agent : "");
  if (view.kind === "agent") {
    const a = agent(view.agent);
    if (a?.running && !state.windows[view.agent] && !state.opening[view.agent]) openAgent(view.agent);
  }
}

// openAgent opens an agent's session (starting it if it's stopped) and
// shows its own window.
export async function openAgent(name: string, window?: string) {
  set((s) => ({ opening: { ...s.opening, [name]: true }, openError: { ...s.openError, [name]: "" } }));
  try {
    const t = await Svc.Open(name);
    const wins = t.windows ?? [];
    set((s) => ({
      windows: { ...s.windows, [name]: wins },
      active: { ...s.active, [name]: window ?? s.active[name] ?? t.agent ?? wins[0]?.id ?? "" },
    }));
    void refreshTabState(name);
  } catch (e) {
    set((s) => ({ openError: { ...s.openError, [name]: errText(e) } }));
  } finally {
    set((s) => ({ opening: { ...s.opening, [name]: false } }));
  }
}

export function selectWindow(name: string, window: string) {
  remember();
  set((s) => ({ view: { kind: "agent", agent: name }, active: { ...s.active, [name]: window }, canvas: { ...s.canvas, [name]: false } }));
  Svc.Viewing(name);
  seeBells(name);
}

// listSeq numbers each agent's window lists: only the latest one asked
// for is kept, so a slow one can't undo a newer one (a shell just opened).
const listSeq = new Map<string, number>();

function nextList(name: string) {
  const seq = (listSeq.get(name) ?? 0) + 1;
  listSeq.set(name, seq);
  return seq;
}

export async function refreshWindows(name: string) {
  const seq = nextList(name);
  try {
    const wins = (await Svc.Windows(name)) ?? [];
    if (listSeq.get(name) === seq) set((s) => ({ windows: { ...s.windows, [name]: wins } }));
    return wins;
  } catch {
    return state.windows[name] ?? [];
  }
}

export async function newShell(name: string) {
  const w = await Svc.NewShell(name);
  await refreshWindows(name);
  selectWindow(name, w.id);
}

// closeWindow closes one of an agent's windows (a shell's tab; never the
// agent's own), and shows the one before it.
export async function closeWindow(name: string, window: string) {
  const wins = state.windows[name] ?? [];
  const w = wins.find((x) => x.id === window);
  if (!w || w.agent) return;
  const i = wins.indexOf(w);
  await Svc.CloseWindow(name, window);
  const left = await refreshWindows(name);
  if (state.active[name] === window || !left.some((x) => x.id === state.active[name])) {
    const next = left[Math.max(0, i - 1)] ?? left.find((x) => x.agent);
    set((s) => ({ active: { ...s.active, [name]: next?.id ?? "" } }));
  }
}

// windowEnded drops a window whose program exited or that closed, and
// shows the agent's own window instead.
async function windowEnded(name: string, window: string) {
  const wins = await refreshWindows(name);
  const still = wins.some((w) => w.id === window);
  if (still) return; // the terminal ended, the window didn't (it reattaches on show)
  keepActive(name, wins);
}

// keepActive leaves the agent's window on screen as it is, unless it's
// gone: then its own window.
function keepActive(name: string, wins: Win[]) {
  const at = state.active[name];
  if (!at || !state.windows[name] || wins.some((w) => w.id === at)) return;
  const own = wins.find((w) => w.agent) ?? wins[0];
  set((s) => ({ active: { ...s.active, [name]: own?.id ?? "" } }));
}

// RELIST_AFTER_MS is how long windowsChanged waits for more of a burst.
const RELIST_AFTER_MS = 80;
const relistTimers = new Map<string, number>();

// windowsChanged lists an open agent's windows again: its session gained
// or lost one outside the app (the agent's agentyard_open_tab, a person
// in Rex, rex in a terminal, another machine). A burst makes one call. A
// new tab isn't shown, so what you're at stays on screen; a closed one on
// screen gives way to the agent's own, as in windowEnded.
function windowsChanged(name: string) {
  if (!state.windows[name]) return; // not open here
  window.clearTimeout(relistTimers.get(name));
  const t = window.setTimeout(() => {
    relistTimers.delete(name);
    void relist(name);
  }, RELIST_AFTER_MS);
  relistTimers.set(name, t);
}

async function relist(name: string) {
  const seq = nextList(name);
  let wins: Win[];
  try {
    wins = (await Svc.Windows(name)) ?? [];
  } catch {
    return; // closed meanwhile; the next change or open lists them
  }
  // A later list is on its way, or the session closed here (stopped,
  // restarting) while this one was read.
  if (listSeq.get(name) !== seq || !state.windows[name]) return;
  set((s) => ({ windows: { ...s.windows, [name]: wins } }));
  keepActive(name, wins);
  void refreshTabState(name);
}

// back goes to where you were before.
// back goes to where you were before: its window if it had one open,
// else the page (a stopped agent's, or a view).
export function back() {
  const v = state.lastView;
  if (!v || sameView(v, state.view)) {
    const l = state.last; // only windows changed (⌘1, ⌘⇧])
    if (l) selectWindow(l.agent, l.window);
    return;
  }
  const w = v.kind === "agent" && state.last?.agent === v.agent ? state.last : null;
  if (w && (state.windows[w.agent] ?? []).some((x) => x.id === w.window)) selectWindow(w.agent, w.window);
  else show(v);
}

function sameView(a: View, b: View): boolean {
  return a.kind === b.kind && (a.kind !== "agent" || a.agent === (b as { agent: string }).agent);
}

// cycleWindow moves to the next (+1) or previous (-1) tab of the agent on
// screen, in the header's order: its canvas comes right after the agent's
// own window (first, if it has none), then the shells.
export function cycleWindow(dir: 1 | -1) {
  const v = state.view;
  if (v.kind !== "agent") return;
  const wins = state.windows[v.agent] ?? [];
  const tabs = wins.map((w) => w.id);
  tabs.splice(wins.findIndex((w) => w.agent) + 1, 0, ""); // "": the canvas
  const at = tabs.indexOf(state.canvas[v.agent] ? "" : state.active[v.agent]);
  if (at < 0 || tabs.length < 2) return;
  const next = tabs[(at + dir + tabs.length) % tabs.length];
  if (next === "") showCanvas(v.agent);
  else selectWindow(v.agent, next);
}

// showCanvas puts the agent's canvas on screen, in place of its window.
export function showCanvas(name: string) {
  remember();
  set((s) => ({ view: { kind: "agent", agent: name }, canvas: { ...s.canvas, [name]: true } }));
  Svc.Viewing(name);
}

// hideCanvas goes back from the agent's canvas to its window.
export function hideCanvas(name: string) {
  set((s) => ({ canvas: { ...s.canvas, [name]: false } }));
}

export function windowAt(n: number) {
  const c = current();
  if (!c) return;
  const w = (state.windows[c.agent] ?? [])[n];
  if (w) selectWindow(c.agent, w.id);
}

// cycleAgent moves to the next (+1) or previous (-1) agent in the sidebar.
export function cycleAgent(dir: 1 | -1, list: Agent[]) {
  if (!list.length) return;
  const at = state.view.kind === "agent" ? list.findIndex((a) => a.address === (state.view as any).agent) : -1;
  const next = list[(at + dir + list.length) % list.length];
  show({ kind: "agent", agent: next.address });
}

// attention goes to the next agent that needs you, after the one on screen.
export function attention(list: Agent[]) {
  const want = list.filter((a) => a.attention !== "");
  if (!want.length) return false;
  const at = state.view.kind === "agent" ? want.findIndex((a) => a.address === (state.view as any).agent) : -1;
  show({ kind: "agent", agent: want[(at + 1) % want.length].address });
  return true;
}

// setSidebar shows or hides the sidebar, and remembers it.
export function setSidebar(on: boolean) {
  localStorage.setItem("agentyard.sidebar", on ? "shown" : "hidden");
  set({ sidebar: on });
}

// subtitle is the line under an agent's name: its description, else for
// an orchestrator what it coordinates, else how it runs.
export function subtitle(a: Agent, s: State = state, model = ""): string {
  if (a.description) return a.description;
  if (a.kind === "orchestrator") {
    const of = s.snap?.peers?.[a.address] ?? [];
    return "orchestrator · " + (of.length ? "coordinates " + of.join(", ") : "coordinates no projects yet");
  }
  return [a.harness, a.model || model, a.lifecycle].filter(Boolean).join(" · ");
}

// ---- tabs' state and ports

// TABSTATE_AFTER_MS is how long tabStateChanged waits for more of a burst
// (a progress bar moving).
const TABSTATE_AFTER_MS = 80;
const tabStateTimers = new Map<string, number>();
const tabStateSeq = new Map<string, number>();

// tabStateChanged reads an open agent's tabs' state again: what runs in
// front, progress, bells, ports and their forwards. A burst makes one call.
function tabStateChanged(name: string) {
  if (!state.windows[name]) return; // not open here
  window.clearTimeout(tabStateTimers.get(name));
  const t = window.setTimeout(() => {
    tabStateTimers.delete(name);
    void refreshTabState(name);
  }, TABSTATE_AFTER_MS);
  tabStateTimers.set(name, t);
}

export async function refreshTabState(name: string) {
  const seq = (tabStateSeq.get(name) ?? 0) + 1;
  tabStateSeq.set(name, seq);
  let ts: TabState;
  try {
    ts = await Svc.TabState(name);
  } catch {
    return; // an older daemon, or it went away: the tabs show as they are
  }
  if (tabStateSeq.get(name) !== seq || !state.windows[name]) return;
  setTabState(name, ts);
}

// setTabState keeps an agent's tab state; bells rung before the app first
// saw a tab count as seen, and so do the ones in the tab you're looking at.
export function setTabState(name: string, ts: TabState) {
  set((s) => {
    const seen = { ...(s.bellsSeen[name] ?? {}) };
    for (const t of ts.tabs ?? []) if (!(t.window in seen)) seen[t.window] = t.bells;
    return { tabState: { ...s.tabState, [name]: ts }, bellsSeen: { ...s.bellsSeen, [name]: seen } };
  });
  const v = state.view;
  if (v.kind === "agent" && v.agent === name && !state.canvas[name]) seeBells(name);
}

// seeBells marks the bells of the agent's tab on screen as seen.
function seeBells(name: string) {
  const w = state.active[name];
  const t = (state.tabState[name]?.tabs ?? []).find((x) => x.window === w);
  if (!t || (state.bellsSeen[name]?.[w] ?? 0) >= t.bells) return;
  set((s) => ({ bellsSeen: { ...s.bellsSeen, [name]: { ...(s.bellsSeen[name] ?? {}), [w]: t.bells } } }));
}

// unnamed says a tab's label is no name anyone gave it: Rex's default, or
// what agentyard calls a plain shell.
export function unnamed(label: string): boolean {
  return label === "" || label === "shell" || label === "mac" || /^Window [0-9a-f]{8}$/.test(label);
}

// addPortToSettings opens the agent's settings on Access with the port
// added to its ports, for you to save (or not): nothing changes until you do.
export function addPortToSettings(name: string, port: number) {
  set({ settingsFor: name, settingsPort: String(port) });
}
