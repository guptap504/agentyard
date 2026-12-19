import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Events, Window as WailsWindow } from "@wailsio/runtime";
import { toast } from "sonner";
import {
  Bell, BellOff, Command as CommandIcon, Cpu, Monitor, Moon, Plus, Server, Settings2, Sun, SquareTerminal, Bot, Zap,
} from "lucide-react";
import * as Mesh from "../bindings/github.com/guptap504/agentyard/spikes/wailsgui/mesh";
import type { Agent, Config } from "../bindings/github.com/guptap504/agentyard/spikes/wailsgui/models";
import { TermHost, type SwitchMode } from "@/term/host";
import { themes, type WidgetKind } from "@/term/widget";
import type { Transport } from "@/term/conn";
import { runBench } from "@/bench";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider, Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Kbd } from "@/components/ui/kbd";
import {
  Sidebar, SidebarContent, SidebarFooter, SidebarGroup, SidebarGroupLabel, SidebarHeader, SidebarMenu,
  SidebarMenuButton, SidebarMenuItem, SidebarProvider,
} from "@/components/ui/sidebar";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import {
  Command, CommandDialog, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList, CommandSeparator, CommandShortcut,
} from "@/components/ui/command";
import {
  ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuSeparator, ContextMenuTrigger,
} from "@/components/ui/context-menu";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem,
  DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

const isMac = navigator.platform.toLowerCase().includes("mac") || navigator.userAgent.includes("Mac");
const MOD = isMac ? "⌘" : "Ctrl+Shift+";

// The app's shortcuts. On macOS ⌘ chords (no program in a terminal sees ⌘).
// Elsewhere Ctrl+Shift chords: plain Ctrl+[ is Esc and Ctrl+letters are the
// program's, so Ctrl alone can't be the app's.
type Action =
  | "palette" | "attention" | "next-agent" | "prev-agent" | "next-window" | "prev-window" | "new-shell"
  | `window-${number}`;

export function appAction(e: KeyboardEvent): Action | null {
  if (e.type !== "keydown") return null;
  const mod = isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && e.shiftKey && !e.metaKey;
  if (!mod || e.altKey) return null;
  const k = e.key.toLowerCase();
  const code = e.code;
  if (k === "k") return "palette";
  if (k === "j") return "attention";
  if (k === "t") return "new-shell";
  if (code === "ArrowDown") return "next-agent";
  if (code === "ArrowUp") return "prev-agent";
  if (code === "BracketRight") return "next-window";
  if (code === "BracketLeft") return "prev-window";
  const d = /^Digit([1-9])$/.exec(code);
  if (d) return `window-${Number(d[1])}`;
  return null;
}

declare global {
  interface Window { __p15: any }
}
window.__p15 = { keys: [] as string[], actions: [] as string[] };
(window as any).__p15reply = (id: string, v: string) => Mesh.DebugReply(id, v);

const stateStyle: Record<string, { dot: string; label: string }> = {
  blocked: { dot: "bg-amber-500 shadow-[0_0_0_3px] shadow-amber-500/25 animate-pulse", label: "blocked" },
  working: { dot: "bg-emerald-500 shadow-[0_0_0_3px] shadow-emerald-500/20", label: "working" },
  waiting: { dot: "bg-emerald-500/60", label: "waiting" },
  idle: { dot: "bg-zinc-400 dark:bg-zinc-500", label: "idle" },
  starting: { dot: "bg-sky-500 animate-pulse", label: "starting" },
  building: { dot: "bg-sky-500 animate-pulse", label: "building" },
  error: { dot: "bg-red-500", label: "error" },
  stopped: { dot: "border border-zinc-400 bg-transparent", label: "stopped" },
  unknown: { dot: "bg-zinc-300 dark:bg-zinc-600", label: "unknown" },
};

function StateDot({ state }: { state: string }) {
  const s = stateStyle[state] ?? stateStyle.unknown;
  return <span className={`inline-block size-2 shrink-0 rounded-full ${s.dot}`} />;
}

type Notify = "inapp" | "system" | "off";

export default function App() {
  const [cfg, setCfg] = useState<Config | null>(null);
  const [agents, setAgents] = useState<Agent[]>([]);
  const [sel, setSel] = useState<string>("");
  const [winBy, setWinBy] = useState<Record<string, string>>({});
  const [widget, setWidget] = useState<WidgetKind>("ghostty");
  const [transport, setTransport] = useState<Transport>("stream");
  const [mode, setMode] = useState<SwitchMode>("keep");
  const [theme, setTheme] = useState<"dark" | "light">("dark");
  const [notify, setNotify] = useState<Notify>("inapp");
  const [palette, setPalette] = useState(false);
  const [status, setStatus] = useState({ size: "", switchMs: 0, note: "" });
  const [ended, setEnded] = useState<Record<string, string>>({});
  const hostEl = useRef<HTMLDivElement>(null);
  const host = useRef<TermHost | null>(null);
  const live = useRef({ agents, sel, winBy, notify });
  live.current = { agents, sel, winBy, notify };

  // config from the Go side (env), once
  useEffect(() => {
    Mesh.Settings().then((c) => {
      setCfg(c);
      setWidget((c.widget as WidgetKind) || "ghostty");
      setTransport((c.transport as Transport) || "stream");
      setMode((c.switch as SwitchMode) || "keep");
      setTheme(c.theme === "light" ? "light" : "dark");
    });
  }, []);

  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
    host.current?.setTheme(themes[theme]);
  }, [theme]);

  // poll agents (the production app would follow the daemon's events)
  const refresh = useCallback(async () => {
    try {
      const a = (await Mesh.Agents()) ?? [];
      setAgents(a);
      return a;
    } catch (e) {
      setStatus((s) => ({ ...s, note: String(e) }));
      return [];
    }
  }, []);
  useEffect(() => {
    if (!cfg) return;
    refresh().then((a) => { if (!live.current.sel && a.length && !cfg.bench) setSel(a.find((x) => x.attachable)?.id ?? ""); });
    const t = setInterval(refresh, 1000);
    return () => clearInterval(t);
  }, [cfg, refresh]);

  const local = agents.filter((a) => !a.host);
  const remote = useMemo(() => {
    const m = new Map<string, Agent[]>();
    for (const a of agents.filter((a) => a.host)) m.set(a.host, [...(m.get(a.host) ?? []), a]);
    return m;
  }, [agents]);
  const agent = agents.find((a) => a.id === sel);
  const windows = agent?.windows ?? [];
  const curWin = winBy[sel] || windows.find((w) => w.active)?.id || windows[0]?.id || "";
  const attention = agents.filter((a) => a.attention || a.state === "blocked");

  // the terminal host: rebuilt when the widget, transport or model changes
  useEffect(() => {
    if (!cfg || !hostEl.current) return;
    const h = new TermHost(hostEl.current, {
      kind: widget, transport, mode, theme: themes[theme],
      isAppKey: (e) => appAction(e) !== null,
      onEnd: (sid, win, reason) => setEnded((x) => ({ ...x, [sid + "|" + win]: reason })),
    });
    host.current = h;
    window.__p15.host = h;
    Object.assign(window.__p15, { win: WailsWindow, setWidget, setTransport, setMode, setTheme, setSel });
    if (cfg.bench) {
      runBench(cfg, h, { setWidget, setTransport, setMode }).catch((e) => Mesh.Report(JSON.stringify({ error: String(e) })));
    }
    return () => { h.dispose(); host.current = null; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cfg, widget, transport, mode]);

  // show the selected window
  useEffect(() => {
    const h = host.current;
    if (!h || !agent?.attachable || !curWin || cfg?.bench) return;
    let stale = false;
    h.show(sel, curWin).then((r) => {
      window.__p15.firstPaintAt ??= Date.now();
      if (stale) return;
      const sz = h.size();
      setStatus((s) => ({ ...s, switchMs: r.ms, size: sz ? `${sz.cols}×${sz.rows}` : "" }));
    });
    Mesh.Seen(sel);
    return () => { stale = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sel, curWin, agent?.attachable, widget, transport, mode]);

  // keep the unseen marker off the agent on screen
  useEffect(() => { if (agent?.unseen) Mesh.Seen(sel); }, [agent?.unseen, sel]);

  // toasts: an agent finished while you weren't looking, or needs you
  useEffect(() => {
    const say = (title: string, desc: string, sid?: string) => {
      const n = live.current.notify;
      if (n === "off") return;
      // "system" would use Wails v3's notifications service; the spike
      // shows the in-app toast either way.
      toast(title, { description: desc, action: sid ? { label: "Show", onClick: () => setSel(sid) } : undefined });
    };
    const off1 = Events.On("agent-done", (ev: any) => {
      const sid = ev.data as string;
      if (sid === live.current.sel) return;
      const a = live.current.agents.find((x) => x.id === sid);
      if (a) say(`${a.label} is done`, "It went quiet while you were elsewhere.", sid);
    });
    const off2 = Events.On("agent-state", (ev: any) => {
      const d = ev.data as { label: string; to: string };
      const a = live.current.agents.find((x) => x.label === d.label);
      if (d.to === "blocked") say(`${d.label} needs you`, "A permission prompt or question is waiting.", a?.id);
    });
    const off3 = Events.On("nav", (ev: any) => act(ev.data as Action));
    return () => { off1(); off2(); off3(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const pickWindow = (sid: string, wid: string) => {
    setSel(sid);
    setWinBy((x) => ({ ...x, [sid]: wid }));
  };

  const newShell = async (sid: string) => {
    try {
      const w = await Mesh.NewShell(sid);
      await refresh();
      pickWindow(sid, w.id);
    } catch (e) {
      toast.error("Couldn't open a shell", { description: String(e) });
    }
  };

  const act = (a: Action) => {
    const { agents, sel, winBy } = live.current;
    window.__p15.actions.push(a);
    const list = agents.filter((x) => x.attachable);
    const i = list.findIndex((x) => x.id === sel);
    const cur = agents.find((x) => x.id === sel);
    const wins = cur?.windows ?? [];
    const wi = Math.max(0, wins.findIndex((w) => w.id === (winBy[sel] || wins.find((w) => w.active)?.id)));
    switch (a) {
      case "palette": setPalette((p) => !p); return;
      case "next-agent": if (list.length) setSel(list[(i + 1) % list.length].id); return;
      case "prev-agent": if (list.length) setSel(list[(i - 1 + list.length) % list.length].id); return;
      case "next-window": if (wins.length) pickWindow(sel, wins[(wi + 1) % wins.length].id); return;
      case "prev-window": if (wins.length) pickWindow(sel, wins[(wi - 1 + wins.length) % wins.length].id); return;
      case "new-shell": if (sel) newShell(sel); return;
      case "attention": {
        const need = agents.filter((x) => x.attention || x.state === "blocked" || x.unseen);
        const nxt = need.find((x) => x.id !== sel) ?? need[0];
        if (nxt) setSel(nxt.id);
        else toast("Nobody needs you", { description: "No agent is blocked or holds a task." });
        return;
      }
    }
    const n = Number(a.split("-")[1]);
    if (wins[n - 1]) pickWindow(sel, wins[n - 1].id);
  };

  // app shortcuts win over the terminal: caught in the capture phase, before
  // the widget's own key handling sees them
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const a = appAction(e);
      if (!a) return;
      e.preventDefault();
      e.stopPropagation();
      act(a);
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const agentRow = (a: Agent) => (
    <SidebarMenuItem key={a.id}>
      <ContextMenu>
        <ContextMenuTrigger asChild>
          <SidebarMenuButton
            isActive={a.id === sel}
            onClick={() => a.attachable ? setSel(a.id) : toast(`${a.label} is on ${a.host}`, { description: "Mock host: nothing to attach to in the spike." })}
            className="h-9 gap-2.5"
          >
            <StateDot state={a.state} />
            <span className={`truncate ${a.unseen ? "font-semibold" : ""}`}>{a.label}</span>
            {a.unseen
              ? <span className="ml-auto flex items-center gap-1 text-[11px] font-medium text-violet-500"><span className="size-1.5 rounded-full bg-violet-500" />done</span>
              : <span className="ml-auto text-[11px] text-muted-foreground">{stateStyle[a.state]?.label ?? a.state}</span>}
          </SidebarMenuButton>
        </ContextMenuTrigger>
        <ContextMenuContent className="w-52">
          <ContextMenuItem disabled={!a.attachable} onSelect={() => setSel(a.id)}>Open</ContextMenuItem>
          <ContextMenuItem disabled={!a.attachable} onSelect={() => newShell(a.id)}>New shell</ContextMenuItem>
          <ContextMenuItem onSelect={() => Mesh.Seen(a.id)}>Mark as seen</ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuItem disabled>Restart (daemon)</ContextMenuItem>
          <ContextMenuItem disabled variant="destructive">Stop (daemon)</ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>
    </SidebarMenuItem>
  );

  const endedReason = ended[sel + "|" + curWin];

  return (
    <TooltipProvider delayDuration={300}>
      <SidebarProvider className="h-screen min-h-0 overflow-hidden">
        <ResizablePanelGroup orientation="horizontal" className="h-screen">
          <ResizablePanel defaultSize={248} minSize={180} maxSize={420}>
            <Sidebar collapsible="none" className="h-screen w-full border-r">
              <SidebarHeader className="drag pt-[38px]">
                <div className="flex items-center gap-2 px-2 pb-1">
                  <Bot className="size-4 text-muted-foreground" />
                  <span className="text-sm font-semibold tracking-tight">agentyard</span>
                  {attention.length > 0 && (
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <button className="no-drag ml-auto" onClick={() => act("attention")}>
                          <Badge className="bg-amber-500 text-white hover:bg-amber-600">{attention.length} need you</Badge>
                        </button>
                      </TooltipTrigger>
                      <TooltipContent>Jump to the next one <Kbd>{MOD}J</Kbd></TooltipContent>
                    </Tooltip>
                  )}
                </div>
              </SidebarHeader>
              <SidebarContent>
                <SidebarGroup>
                  <SidebarGroupLabel className="gap-1.5"><Monitor className="size-3.5" /> This Mac</SidebarGroupLabel>
                  <SidebarMenu>{local.map(agentRow)}</SidebarMenu>
                </SidebarGroup>
                {[...remote.entries()].map(([h, list]) => (
                  <SidebarGroup key={h}>
                    <SidebarGroupLabel className="gap-1.5"><Server className="size-3.5" /> {h} <span className="ml-auto font-normal">mock</span></SidebarGroupLabel>
                    <SidebarMenu>{list.map(agentRow)}</SidebarMenu>
                  </SidebarGroup>
                ))}
              </SidebarContent>
              <SidebarFooter>
                <button
                  onClick={() => setPalette(true)}
                  className="flex w-full items-center gap-2 rounded-md border bg-background/60 px-2.5 py-1.5 text-xs text-muted-foreground hover:bg-accent"
                >
                  <CommandIcon className="size-3.5" /> Go to agent or window… <Kbd className="ml-auto">{MOD}K</Kbd>
                </button>
              </SidebarFooter>
            </Sidebar>
          </ResizablePanel>
          <ResizableHandle />
          <ResizablePanel minSize={400}>
            <div className="flex h-screen min-w-0 flex-col bg-background">
              <div className="drag flex h-[38px] shrink-0 items-center gap-2 border-b px-2">
                <Tabs value={curWin} onValueChange={(v) => pickWindow(sel, v)} className="no-drag">
                  <TabsList className="h-7">
                    {windows.map((w, i) => (
                      <TabsTrigger key={w.id} value={w.id} className="h-6 gap-1.5 px-2.5 text-xs">
                        {w.label === "claude" || i === 0 ? <Bot className="size-3.5" /> : <SquareTerminal className="size-3.5" />}
                        {w.label || "window"}
                        {i < 9 && <span className="text-[10px] text-muted-foreground">{MOD}{i + 1}</span>}
                      </TabsTrigger>
                    ))}
                  </TabsList>
                </Tabs>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Button variant="ghost" size="sm" className="no-drag h-7 gap-1 px-2 text-xs" disabled={!agent?.attachable} onClick={() => newShell(sel)}>
                      <Plus className="size-3.5" /> shell
                    </Button>
                  </TooltipTrigger>
                  <TooltipContent>New shell in {agent?.label} <Kbd>{MOD}T</Kbd></TooltipContent>
                </Tooltip>
                <div className="ml-auto flex items-center gap-1 no-drag">
                  <Button variant="ghost" size="icon" className="size-7" onClick={() => setTheme(theme === "dark" ? "light" : "dark")}>
                    {theme === "dark" ? <Sun className="size-4" /> : <Moon className="size-4" />}
                  </Button>
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <Button variant="ghost" size="icon" className="size-7"><Settings2 className="size-4" /></Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className="w-56">
                      <DropdownMenuLabel>Terminal widget</DropdownMenuLabel>
                      <DropdownMenuRadioGroup value={widget} onValueChange={(v) => setWidget(v as WidgetKind)}>
                        <DropdownMenuRadioItem value="ghostty">ghostty-web (WASM)</DropdownMenuRadioItem>
                        <DropdownMenuRadioItem value="xterm">xterm.js (WebGL)</DropdownMenuRadioItem>
                      </DropdownMenuRadioGroup>
                      <DropdownMenuSeparator />
                      <DropdownMenuLabel>Transport</DropdownMenuLabel>
                      <DropdownMenuRadioGroup value={transport} onValueChange={(v) => setTransport(v as Transport)}>
                        <DropdownMenuRadioItem value="stream">Wails stream</DropdownMenuRadioItem>
                        <DropdownMenuRadioItem value="events">Wails events</DropdownMenuRadioItem>
                      </DropdownMenuRadioGroup>
                      <DropdownMenuSeparator />
                      <DropdownMenuLabel>Switching</DropdownMenuLabel>
                      <DropdownMenuRadioGroup value={mode} onValueChange={(v) => setMode(v as SwitchMode)}>
                        <DropdownMenuRadioItem value="keep">Keep each window alive</DropdownMenuRadioItem>
                        <DropdownMenuRadioItem value="repaint">One terminal, repaint</DropdownMenuRadioItem>
                      </DropdownMenuRadioGroup>
                      <DropdownMenuSeparator />
                      <DropdownMenuLabel>Notifications</DropdownMenuLabel>
                      <DropdownMenuRadioGroup value={notify} onValueChange={(v) => setNotify(v as Notify)}>
                        <DropdownMenuRadioItem value="inapp"><Bell className="size-3.5" /> In the app</DropdownMenuRadioItem>
                        <DropdownMenuRadioItem value="system"><Zap className="size-3.5" /> System</DropdownMenuRadioItem>
                        <DropdownMenuRadioItem value="off"><BellOff className="size-3.5" /> Off</DropdownMenuRadioItem>
                      </DropdownMenuRadioGroup>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
              </div>
              <div className="relative min-h-0 flex-1 p-2 pr-1" style={{ background: themes[theme].background }}>
                <div ref={hostEl} className="term-host absolute inset-2 right-1" />
                {endedReason && (
                  <div className="absolute inset-x-0 bottom-3 mx-auto w-fit rounded-md border bg-popover px-3 py-1.5 text-xs text-muted-foreground shadow">
                    {endedReason}
                  </div>
                )}
                {!agent && (
                  <div className="absolute inset-0 grid place-items-center text-sm text-muted-foreground">Pick an agent</div>
                )}
              </div>
              <div className="flex h-6 shrink-0 items-center gap-3 border-t px-3 font-mono text-[11px] text-muted-foreground">
                <span className="flex items-center gap-1.5">{agent && <StateDot state={agent.state} />}{agent?.label ?? "—"}</span>
                <span>{status.size}</span>
                <span className="flex items-center gap-1"><Cpu className="size-3" />{widget} · {transport} · {mode}</span>
                {status.switchMs > 0 && <span>switch {status.switchMs.toFixed(1)} ms</span>}
                <span className="ml-auto truncate">{status.note || cfg?.rex}</span>
              </div>
            </div>
          </ResizablePanel>
        </ResizablePanelGroup>

        <CommandDialog open={palette} onOpenChange={(o) => { setPalette(o); if (!o) setTimeout(() => host.current?.focus(), 0); }}>
          <Command>
          <CommandInput placeholder="Go to an agent or window, or run an action…" />
          <CommandList>
            <CommandEmpty>Nothing matches.</CommandEmpty>
            <CommandGroup heading="Agents">
              {agents.map((a) => (
                <CommandItem key={a.id} value={`agent ${a.label} ${a.host} ${a.state}`} onSelect={() => { setPalette(false); if (a.attachable) setSel(a.id); }}>
                  <StateDot state={a.state} /> {a.label}
                  <span className="text-xs text-muted-foreground">{a.host || "this Mac"} · {a.state}</span>
                </CommandItem>
              ))}
            </CommandGroup>
            <CommandGroup heading="Windows">
              {agents.filter((a) => a.attachable).flatMap((a) => (a.windows ?? []).map((w) => (
                <CommandItem key={a.id + w.id} value={`window ${a.label} ${w.label}`} onSelect={() => { setPalette(false); pickWindow(a.id, w.id); }}>
                  <SquareTerminal className="size-4" /> {a.label} <span className="text-muted-foreground">›</span> {w.label || "window"}
                </CommandItem>
              )))}
            </CommandGroup>
            <CommandSeparator />
            <CommandGroup heading="Actions">
              {agents.filter((a) => a.attachable).map((a) => (
                <CommandItem key={"sh" + a.id} value={`new shell in ${a.label}`} onSelect={() => { setPalette(false); newShell(a.id); }}>
                  <Plus className="size-4" /> New shell in {a.label}
                </CommandItem>
              ))}
              <CommandItem value="next agent that needs you attention jump" onSelect={() => { setPalette(false); act("attention"); }}>
                <Zap className="size-4" /> Next agent that needs you <CommandShortcut>{MOD}J</CommandShortcut>
              </CommandItem>
              <CommandItem value="toggle dark light theme" onSelect={() => { setPalette(false); setTheme(theme === "dark" ? "light" : "dark"); }}>
                <Sun className="size-4" /> Toggle dark / light
              </CommandItem>
              <CommandItem value={`use ${widget === "ghostty" ? "xterm.js" : "ghostty-web"} widget terminal`} onSelect={() => { setPalette(false); setWidget(widget === "ghostty" ? "xterm" : "ghostty"); }}>
                <SquareTerminal className="size-4" /> Use {widget === "ghostty" ? "xterm.js" : "ghostty-web"}
              </CommandItem>
              {agents.filter((a) => a.attachable).map((a) => (
                <CommandItem key={"stop" + a.id} value={`stop ${a.label}`} disabled onSelect={() => {}}>
                  Stop {a.label} <span className="text-xs text-muted-foreground">(daemon, not in the spike)</span>
                </CommandItem>
              ))}
            </CommandGroup>
          </CommandList>
          </Command>
        </CommandDialog>
        <Toaster position="bottom-right" theme={theme} />
      </SidebarProvider>
    </TooltipProvider>
  );
}
