import { useEffect, useMemo, useRef, useState } from "react";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { cn } from "@/lib/utils";
import { Svc, type LogLine, type ProgressEvent } from "@/lib/api";
import { agents, useStore } from "@/lib/store";
import { isTick } from "@/lib/download";
import { TopNav } from "@/components/TopNav";
import activityArt from "@/assets/illustrations/activity.webp";

// Activity is what the daemon does (live progress: starts, builds,
// deliveries, recovery) and what happened (the audit log).
export function Activity() {
  const [tab, setTab] = useState<"live" | "log">("live");
  const [only, setOnly] = useState("");
  const names = useStore((s) => agents(s).map((a) => a.address));
  return (
    <div className="flex h-full flex-col">
      <header data-view-header className="flex h-11 shrink-0 items-center gap-3 border-b border-border/60 px-4 [--wails-draggable:drag]">
        <h1 className="text-sm font-medium">Activity</h1>
        <Tabs value={tab} onValueChange={(v) => setTab(v as any)} className="[--wails-draggable:no-drag]">
          <TabsList className="h-7">
            <TabsTrigger value="live" className="text-xs">
              Live
            </TabsTrigger>
            <TabsTrigger value="log" className="text-xs">
              Log
            </TabsTrigger>
          </TabsList>
        </Tabs>
        <select
          value={only}
          onChange={(e) => setOnly(e.target.value)}
          className="ml-auto h-7 rounded-md border border-border bg-transparent px-2 text-xs [--wails-draggable:no-drag]"
        >
          <option value="">every agent</option>
          {names.map((n) => (
            <option key={n} value={n}>
              {n}
            </option>
          ))}
        </select>
        <TopNav className="ml-1 border-l border-border/60 pl-2" />
      </header>
      {tab === "live" ? <Live only={only} /> : <Log only={only} />}
    </div>
  );
}

function Live({ only }: { only: string }) {
  const all = useStore((s) => s.progress);
  const evs = useMemo(() => all.filter((e) => (!only || e.agent === only) && e.step !== "template.output" && !isTick(e)).slice(-400), [all, only]);
  const end = useRef<HTMLDivElement>(null);
  // Follow each new event: by the last one, since once the log is full
  // its length stays the same.
  const newest = evs.at(-1);
  useEffect(() => end.current?.scrollIntoView({ block: "end" }), [newest]);
  if (!evs.length)
    return (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia>
            <img src={activityArt} alt="" width={224} height={112} className="illustration" />
          </EmptyMedia>
          <EmptyTitle>Nothing yet</EmptyTitle>
          <EmptyDescription>The daemon's steps show here as they happen: agents starting, templates building, messages delivered, recovery.</EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  return (
    <ScrollArea className="min-h-0 flex-1">
      <ol className="space-y-0.5 p-4 font-mono text-xs">
        {evs.map((e, i) => (
          <EventRow key={i} e={e} />
        ))}
        <div ref={end} />
      </ol>
    </ScrollArea>
  );
}

function EventRow({ e }: { e: ProgressEvent }) {
  return (
    <li className="flex gap-3 leading-5">
      <span className="shrink-0 text-muted-foreground/70 tabular-nums">{clock(e.time)}</span>
      <span className="w-24 shrink-0 truncate text-sky-700 dark:text-sky-300">{e.agent}</span>
      <span
        className={cn(
          "w-3 shrink-0 text-center",
          e.status === "ok" ? "text-emerald-700 dark:text-emerald-400" : e.status === "fail" ? "text-red-700 dark:text-red-400" : e.status === "start" ? "text-sky-700 dark:text-sky-400" : "text-muted-foreground",
        )}
      >
        {e.status === "ok" ? "✓" : e.status === "fail" ? "✗" : e.status === "start" ? "›" : "·"}
      </span>
      <span className={cn("min-w-0 break-words", e.status === "fail" && "text-red-700 dark:text-red-300")}>{e.msg}</span>
    </li>
  );
}

function Log({ only }: { only: string }) {
  const [lines, setLines] = useState<LogLine[]>([]);
  const [err, setErr] = useState("");
  useEffect(() => {
    let last = 0;
    let stop = false;
    const pull = async () => {
      try {
        const got = (await Svc.Log(last, last ? 500 : 300)) ?? [];
        if (stop) return;
        if (got.length) {
          last = got[got.length - 1].id;
          setLines((l) => [...l, ...got].slice(-2000));
        }
        setErr("");
      } catch (e: any) {
        setErr(e?.message ?? String(e));
      }
    };
    // The next pull is timed from the end of the last, so a slow one
    // can't overlap it and append the same lines twice.
    let t = 0;
    const loop = async () => {
      await pull();
      if (!stop) t = window.setTimeout(loop, 3000);
    };
    loop();
    return () => {
      stop = true;
      clearTimeout(t);
    };
  }, []);
  const shown = useMemo(() => [...lines].reverse().filter((l) => !only || l.agent === only || l.who.includes(only)), [lines, only]);
  return (
    <ScrollArea className="min-h-0 flex-1">
      {err && <p className="p-4 text-xs text-red-700 dark:text-red-300">{err}</p>}
      <table className="w-full text-xs">
        <tbody>
          {shown.map((l) => (
            <tr key={l.id} className="border-b border-border/30 align-top">
              <td className="py-1.5 pr-3 pl-4 whitespace-nowrap text-muted-foreground tabular-nums">{stamp(l.at)}</td>
              <td className="py-1.5 pr-3 whitespace-nowrap text-sky-700 dark:text-sky-300">{l.who}</td>
              <td className="py-1.5 pr-4">
                {l.what}
                {l.task && <span className="ml-2 font-mono text-[10px] text-muted-foreground/70">{l.task}</span>}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {!shown.length && !err && <p className="p-6 text-center text-xs text-muted-foreground">The audit log is empty.</p>}
    </ScrollArea>
  );
}

function clock(t: string) {
  return new Date(t).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function stamp(t: string) {
  const d = new Date(t);
  const today = new Date().toDateString() === d.toDateString();
  return today ? clock(t) : d.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}
