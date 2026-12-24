import { Fragment, useEffect, useMemo, useRef } from "react";
import { FileCode, Loader2, MoreHorizontal, PenTool, Play, Plus, RotateCw, X } from "lucide-react";
import { AgentWindowIcon, ShellIcon } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Kbd } from "@/components/ui/kbd";
import { Progress } from "@/components/ui/progress";
import { isTick } from "@/lib/download";
import { Download } from "./Download";
import { cn } from "@/lib/utils";
import { dot, status, tone, toneText } from "@/lib/agents";
import { act } from "@/lib/act";
import { label, type Action } from "@/lib/keys";
import { agent, canEdit, closePane, closeWindow, newShell, openAgent, openPane, paneOpen, paneShown, selectWindow, subtitle, unnamed, useStore, type Pane } from "@/lib/store";
import type { Agent, ProgressEvent } from "@/lib/api";
import { agentActions, restartWithCare } from "./AgentMenu";
import { TopNav } from "@/components/TopNav";
import resting from "@/assets/illustrations/resting.webp";
import { PaneTabs } from "./CanvasTab";
import { closeEditor } from "./EditorTab";
import { PortsButton, TabProgress, progressText } from "./Ports";

// AgentHeader is the bar above the terminal: the agent, its windows as
// tabs, a new shell, and its actions.
export function AgentHeader({ name }: { name: string }) {
  const a = useStore((s) => agent(name, s));
  const wins = useStore((s) => s.windows[name]);
  const active = useStore((s) => (paneShown(name, s) ? "" : s.active[name]));
  const canvasOpen = useStore((s) => paneOpen(name, "canvas", s));
  const editorOpen = useStore((s) => paneOpen(name, "editor", s));
  const tabs = useStore((s) => s.tabState[name]?.tabs);
  const seen = useStore((s) => s.bellsSeen[name]);
  if (!a) return null;
  const t = tone(a);
  // A shell's tab is named after what runs in front of it (vim, vite),
  // unless you or an agent named it; the agent's own keeps its name.
  const info = (id: string) => (tabs ?? []).find((x) => x.window === id);
  const title = (w: { id: string; label: string; agent: boolean }) =>
    w.agent ? w.label || a.harness : (unnamed(w.label) && info(w.id)?.program) || w.label || "shell";
  return (
    <div data-view-header className="flex h-11 shrink-0 items-center gap-1 border-b border-border/60 pr-2 pl-3 [--wails-draggable:drag]">
      <div className="mr-2 flex min-w-0 items-center gap-2">
        <span className={cn("size-2 shrink-0 rounded-full", dot[t])} />
        <span className="truncate text-sm font-medium">{a.name}</span>
        <span className={cn("text-xs", toneText[t])}>{status(a)}</span>
      </div>
      <div className="flex min-w-0 items-center gap-0.5 overflow-x-auto [--wails-draggable:no-drag]">
        {/* The canvas and editor, when open, sit beside the agent's own
            tab, before the shells; first when the agent has no window (it
            isn't running). */}
        {!(wins ?? []).some((w) => w.agent) && <PaneTabs name={name} />}
        {(wins ?? []).map((w, i) => {
          const ti = info(w.id);
          const bell = !!ti && ti.bells > (seen?.[w.id] ?? ti.bells) && w.id !== active;
          const prog = progressText(ti);
          const tabPorts = ti?.ports ?? [];
          return (
            <Fragment key={w.id}>
              <div
                className={cn(
                  "group/tab relative flex h-7 shrink-0 items-center rounded-md text-xs transition-colors",
                  w.id === active ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:bg-accent/50 hover:text-foreground",
                )}
              >
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <button
                        onClick={() => selectWindow(name, w.id)}
                        onAuxClick={(e) => e.button === 1 && !w.agent && act("Closing " + title(w), () => closeWindow(name, w.id))}
                        className={cn("flex h-full items-center gap-1.5 pl-2.5", w.agent ? "pr-2.5" : "pr-1")}
                      />
                    }
                  >
                    {w.agent ? <AgentWindowIcon className="size-3.5" /> : <ShellIcon className="size-3.5" />}
                    {title(w)}
                    {bell && <span aria-label="rang its bell" className="size-1.5 rounded-full bg-sky-600 dark:bg-sky-400" />}
                    {tabPorts.length > 0 && <span className="font-mono text-[10px] text-muted-foreground/80">:{tabPorts[0]}{tabPorts.length > 1 ? "+" : ""}</span>}
                    {i < 9 && <span className="text-[10px] text-muted-foreground/70">{label(`window-${i}` as Action)}</span>}
                  </TooltipTrigger>
                  <TooltipContent>
                    {w.agent ? `${a.harness}, the agent itself` : `a shell where ${a.name} runs`}
                    {ti?.program && !w.agent ? `, running ${ti.program}` : ""}
                    {prog ? ` · ${prog}` : ""}
                    {tabPorts.length ? ` · listening on ${tabPorts.join(", ")}` : ""}
                    {bell ? " · rang its bell" : ""}
                  </TooltipContent>
                </Tooltip>
                {!w.agent && (
                  <button
                    aria-label={"Close " + (w.label || "shell")}
                    title={`Close (${label("close-window")}): ends what runs in it`}
                    onClick={() => act("Closing " + (w.label || "the shell"), () => closeWindow(name, w.id))}
                    className={cn(
                      "mr-1 flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:bg-foreground/15 hover:text-foreground",
                      w.id === active ? "opacity-100" : "opacity-0 group-hover/tab:opacity-100",
                    )}
                  >
                    <X className="size-3" />
                  </button>
                )}
                <TabProgress t={ti} />
              </div>
              {w.agent && <PaneTabs name={name} />}
            </Fragment>
          );
        })}
        {a.running && wins && (
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label="New shell"
                  className="text-muted-foreground"
                  onClick={() => act("Opening a shell in " + name, () => newShell(name))}
                />
              }
            >
              <Plus />
            </TooltipTrigger>
            <TooltipContent>
              New shell, where {a.name} runs{a.host ? ` (on ${a.host})` : ""} <Kbd>{label("new-shell")}</Kbd>
            </TooltipContent>
          </Tooltip>
        )}
      </div>
      <div className="ml-auto flex items-center gap-1 [--wails-draggable:no-drag]">
        <PortsButton name={name} />
        <DropdownMenu>
          <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" title="Agent actions" />}>
            <MoreHorizontal />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-56">
            {a.kind !== "worker" && (
              <>
                <DropdownMenuItem onClick={() => togglePaneTab(name, "canvas")}>
                  <PenTool />
                  {canvasOpen ? "Close canvas" : "Open canvas"}
                </DropdownMenuItem>
                {canEdit(a) && (
                  <DropdownMenuItem onClick={() => togglePaneTab(name, "editor")}>
                    <FileCode />
                    {editorOpen ? "Close editor" : "Open editor"}
                  </DropdownMenuItem>
                )}
                <DropdownMenuSeparator />
              </>
            )}
            {agentActions(a, true).map((it, i) =>
              it === "-" ? (
                <DropdownMenuSeparator key={i} />
              ) : (
                <DropdownMenuItem key={i} onClick={it.run} disabled={it.disabled} variant={it.danger ? "destructive" : "default"}>
                  {it.icon}
                  {it.text}
                </DropdownMenuItem>
              ),
            )}
          </DropdownMenuContent>
        </DropdownMenu>
        <TopNav className="ml-1 border-l border-border/60 pl-2" />
      </div>
    </div>
  );
}

// togglePaneTab is the ⋯ menu's and ⌘K's Open and Close for the canvas
// and the editor: closing the editor asks first if a file isn't saved.
export function togglePaneTab(name: string, p: Pane) {
  if (!paneOpen(name, p)) openPane(name, p);
  else if (p === "editor") closeEditor(name);
  else closePane(name, p);
}

// PendingChanges is the bar under the header while the agent runs an
// older spec: what changed, and what applying it takes. Usually that's a
// harness restart in the same VM; a new VM only when its template or VM
// settings changed, which ends what runs in the VM, so that's spelt out.
export function PendingChanges({ name }: { name: string }) {
  const a = useStore((s) => agent(name, s));
  if (!a?.stale || !a.running) return null;
  const what = a.changes?.length ? a.changes.join(", ") : "its spec";
  const vm = a.new_vm;
  return (
    <div
      className={cn(
        "flex shrink-0 items-center gap-3 border-b px-3 py-1.5 text-xs",
        vm ? "border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-100" : "border-sky-500/20 bg-sky-500/10 text-sky-800 dark:text-sky-100",
      )}
    >
      <span className="min-w-0 flex-1">
        <span className="font-medium">Changed since it started:</span> <span className="font-mono">{what}</span>.{" "}
        <span className="opacity-80">
          {vm
            ? `Applying it needs a new VM, because ${vm}: its shells close and anything installed outside /workspace is lost.`
            : `A restart applies it: ${a.harness} restarts with its conversation, and the VM keeps running with its shells.`}
        </span>
      </span>
      <Button size="xs" variant="outline" className="shrink-0" onClick={() => restartWithCare(name)}>
        <RotateCw /> {vm ? "Restart with a new VM…" : `Restart ${a.harness}`}
      </Button>
    </div>
  );
}

// NotRunning is what shows in place of the terminal when the agent has
// no session: what it is, why it stopped, and a start button; while it
// starts, the daemon's steps as they happen.
export function NotRunning({ name }: { name: string }) {
  const a = useStore((s) => agent(name, s));
  const opening = useStore((s) => !!s.opening[name]);
  const err = useStore((s) => s.openError[name]);
  const progress = useStore((s) => s.progress);
  const steps = useMemo(() => recentSteps(progress, name), [progress, name]);
  const start = useRef<HTMLButtonElement>(null);
  const starting = !!a && (opening || a.state === "starting" || a.state === "building");
  // Coming here (⌘↑/⌘↓, a click, the palette) puts the keyboard on Start,
  // so Enter starts it; and off the terminal of the agent before, which
  // stays mounted, hidden, and would otherwise take the keys.
  useEffect(() => {
    if (!starting) start.current?.focus({ preventScroll: true });
  }, [name, starting]);
  if (!a) return null;
  return (
    <div className="flex h-full justify-center overflow-y-auto p-10">
      <div className="my-auto w-full max-w-xl text-center">
        {!starting && a.state !== "error" && <img src={resting} alt="" width={96} height={96} className="illustration mx-auto mb-6" />}
        <div className="mb-1 flex items-center justify-center gap-2">
          <span className={cn("size-2.5 rounded-full", dot[tone(a)])} />
          <h2 className="text-lg font-semibold">{a.name}</h2>
        </div>
        <p className="mb-6 text-sm text-muted-foreground">
          {subtitle(a, undefined, "the harness's default model")}
          {a.path && <span className="block font-mono text-xs">{a.path}</span>}
        </p>

        {a.state === "error" && (a.start_error || a.state_reason) && !starting && (
          <div className="mb-4 rounded-md border border-red-500/40 bg-red-500/10 p-3 text-left text-sm whitespace-pre-wrap text-red-800 dark:text-red-200 select-text">
            {a.start_error || a.state_reason}
          </div>
        )}
        {err && !starting && (
          <div className="mb-4 rounded-md border border-red-500/40 bg-red-500/10 p-3 text-left text-sm whitespace-pre-wrap text-red-800 dark:text-red-200">{err}</div>
        )}

        {!starting && (
          <Button ref={start} onClick={() => openAgent(name)}>
            <Play /> Start {a.name}
            <Kbd className="ml-1 bg-primary-foreground/15 text-primary-foreground">↵</Kbd>
          </Button>
        )}
        {(a.host ?? "") !== "" && !starting && (
          <p className="mt-3 text-xs text-muted-foreground">
            {a.name} runs on {a.host}: it starts there, and its terminal comes here over ssh.
            {a.state === "unknown" && a.state_reason === "link_down" && <> {a.host} isn't connected right now, so its state isn't known; starting it connects.</>}
          </p>
        )}

        {(starting || steps.length > 0) && (
          <div className="mt-6 text-left">
            <div className="mb-2 flex items-center gap-2 text-sm font-medium">
              {starting && <Loader2 className="size-4 animate-spin" />}
              {starting ? "Starting…" : steps[0]?.step === "spec" ? "Since it last started" : "Recently"}
            </div>
            <Steps steps={steps} live={starting} />
            {starting && (
              <p className="mt-3 text-xs text-muted-foreground">
                A first start sets the agent up once (in a sandbox, its template and tool layers: about a minute); later starts take about a second.
              </p>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

// recentSteps is the agent's progress since its last start began.
function recentSteps(all: ProgressEvent[], name: string): ProgressEvent[] {
  const mine = all.filter((e) => e.agent === name && !e.step.startsWith("task.") && e.step !== "state" && e.step !== "template.output");
  let from = 0;
  for (let i = mine.length - 1; i >= 0; i--) {
    if (mine[i].step === "spec") {
      from = i;
      break;
    }
  }
  return mine.slice(from).slice(-40);
}

// Steps lists a start's steps. A download shows as a bar with its bytes
// until its step ends; with live (it's under way), the step in progress
// that counts no bytes gets an indeterminate bar.
export function Steps({ steps, live = false }: { steps: ProgressEvent[]; live?: boolean }) {
  const shown = steps.filter((e, i) => !isTick(e) || !steps.slice(i + 1).some((l) => l.step === e.step && !isTick(l)));
  const last = shown.at(-1);
  return (
    <ol className="space-y-1 font-mono text-xs">
      {shown.map((e, i) =>
        isTick(e) ? (
          <li key={i} className="py-0.5 pl-5 font-sans">
            <Download e={e} />
          </li>
        ) : (
          <li key={i}>
            <div className="flex gap-2">
              <span
                className={cn(
                  "w-3 shrink-0 text-center",
                  e.status === "ok" ? "text-emerald-700 dark:text-emerald-400" : e.status === "fail" ? "text-red-700 dark:text-red-400" : e.status === "start" ? "text-sky-700 dark:text-sky-400" : "text-muted-foreground",
                )}
              >
                {e.status === "ok" ? "✓" : e.status === "fail" ? "✗" : e.status === "start" ? "›" : "·"}
              </span>
              <span className={cn("min-w-0 break-words", e.status === "fail" && "text-red-700 dark:text-red-300")}>{e.msg}</span>
              {e.elapsed_ms > 0 && <span className="ml-auto shrink-0 text-muted-foreground">{fmtMs(e.elapsed_ms)}</span>}
            </div>
            {live && e === last && e.status === "start" && <Progress value={null} aria-label={e.msg} className="mt-1 pl-5" />}
          </li>
        ),
      )}
    </ol>
  );
}

function fmtMs(ms: number) {
  return ms < 1000 ? ms + " ms" : ms < 60000 ? (ms / 1000).toFixed(1) + " s" : Math.floor(ms / 60000) + "m" + Math.round((ms % 60000) / 1000) + "s";
}

// useOpenWhenRunning opens a running agent's session when it's shown.
export function useOpenWhenRunning(a: Agent | undefined) {
  const opened = useStore((s) => (a ? !!s.windows[a.address] || !!s.opening[a.address] : true));
  useEffect(() => {
    if (a && a.running && !opened && (a.host ?? "") === "") openAgent(a.address);
  }, [a?.address, a?.running, opened]);
}

