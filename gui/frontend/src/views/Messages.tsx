import { useState } from "react";
import { ArrowRight, Check, Clock, Pause, Play, X, Zap } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { ScrollArea } from "@/components/ui/scroll-area";
import { cn } from "@/lib/utils";
import { Svc, type Task } from "@/lib/api";
import { act } from "@/lib/act";
import { show, useStore } from "@/lib/store";
import { confirmAction } from "@/components/Confirm";
import { TopNav } from "@/components/TopNav";

// Messages are the tasks agents send each other: those held for you
// first, then the open ones, then the finished ones.
export function Messages() {
  const tasks = useStore((s) => s.snap?.tasks ?? []);
  const paused = useStore((s) => s.snap?.paused);
  const held = tasks.filter((t) => t.held);
  const open = tasks.filter((t) => !t.held && (t.status === "submitted" || t.status === "working" || t.status === "awaiting_approval"));
  const done = tasks.filter((t) => !t.held && !open.includes(t)).slice(-50).reverse();
  const pausedTraces = new Set(paused?.traces ?? []);

  return (
    <div className="flex h-full flex-col">
      <header className="flex h-11 shrink-0 items-center gap-2 border-b border-border/60 px-4 [--wails-draggable:drag]">
        <h1 className="text-sm font-medium">Messages</h1>
        <span className="text-xs text-muted-foreground">tasks agents send each other</span>
        <div className="ml-auto flex gap-1 [--wails-draggable:no-drag]">
          {open.length > 0 && (
            <Button
              size="xs"
              variant="ghost"
              className="text-red-300"
              onClick={() =>
                confirmAction({
                  title: "Kill every open task?",
                  body: "Every open task in every trace is cancelled, and nothing more is typed for them. Agents keep running.",
                  action: "Kill them",
                  danger: true,
                  run: () => act("Killing every open task", () => Svc.Kill(""), (t) => `killed ${t?.length ?? 0} task(s)`),
                })
              }
            >
              <Zap /> Kill all
            </Button>
          )}
        </div>
        <TopNav className="ml-1 border-l border-border/60 pl-2" />
      </header>
      <ScrollArea className="min-h-0 flex-1">
        <div className="mx-auto max-w-3xl space-y-8 p-6">
          {tasks.length === 0 && (
            <Empty>
              <EmptyHeader>
                <EmptyTitle>No messages yet</EmptyTitle>
                <EmptyDescription>
                  When an agent asks a peer for something (a2a_send_task), the task shows here: who asked whom, what, and how it went. Peer agents in Peers first.
                </EmptyDescription>
              </EmptyHeader>
            </Empty>
          )}
          {held.length > 0 && (
            <Section title="Waiting for you" count={held.length} tone="amber">
              {held.map((t) => (
                <TaskCard key={t.task_id} t={t} paused={!!t.trace && pausedTraces.has(t.trace)} />
              ))}
            </Section>
          )}
          {open.length > 0 && (
            <Section title="Open" count={open.length}>
              {open.map((t) => (
                <TaskCard key={t.task_id} t={t} paused={!!t.trace && pausedTraces.has(t.trace)} />
              ))}
            </Section>
          )}
          {done.length > 0 && (
            <Section title="Finished" count={done.length}>
              {done.map((t) => (
                <TaskCard key={t.task_id} t={t} paused={false} />
              ))}
            </Section>
          )}
        </div>
      </ScrollArea>
    </div>
  );
}

function Section(p: { title: string; count: number; tone?: "amber"; children: React.ReactNode }) {
  return (
    <section>
      <h2 className={cn("mb-3 text-xs font-medium tracking-wide uppercase", p.tone === "amber" ? "text-amber-300" : "text-muted-foreground")}>
        {p.title} <span className="tabular-nums">· {p.count}</span>
      </h2>
      <div className="space-y-2">{p.children}</div>
    </section>
  );
}

const statusTone: Record<string, string> = {
  submitted: "bg-sky-500/15 text-sky-300",
  awaiting_approval: "bg-amber-500/15 text-amber-300",
  working: "bg-emerald-500/15 text-emerald-300",
  completed: "bg-zinc-500/15 text-zinc-300",
  canceled: "bg-zinc-500/15 text-zinc-400",
  failed: "bg-red-500/15 text-red-300",
};

const heldWords: Record<string, string> = {
  approval: "needs your approval",
  accept: "waits for you to accept it",
  deferred: "deferred",
  paused: "paused",
};

function TaskCard({ t, paused }: { t: Task; paused: boolean }) {
  const [more, setMore] = useState(false);
  const msg = t.message ?? "";
  const long = msg.length > 280;
  const finished = t.status === "completed" || t.status === "failed" || t.status === "canceled";
  return (
    <div className={cn("rounded-lg border bg-card/50 p-3", t.held === "approval" || t.held === "accept" ? "border-amber-500/40" : "border-border/60")}>
      <div className="mb-2 flex items-center gap-2 text-sm">
        <button className="font-medium hover:underline" onClick={() => show({ kind: "agent", agent: t.from })}>
          {t.from}
        </button>
        <ArrowRight className="size-3.5 text-muted-foreground" />
        <button className="font-medium hover:underline" onClick={() => show({ kind: "agent", agent: t.to })}>
          {t.to}
        </button>
        <Badge variant="secondary" className={cn("ml-1 border-0", statusTone[t.status])}>
          {t.status.replace("_", " ")}
        </Badge>
        {t.held && <Badge className="border-0 bg-amber-400/90 text-black">{heldWords[t.held] ?? t.held}</Badge>}
        {paused && <Badge variant="outline">trace paused</Badge>}
        {t.elapsed_s ? (
          <span className="ml-auto flex items-center gap-1 text-xs text-muted-foreground">
            <Clock className="size-3" /> {fmtS(t.elapsed_s)}
          </span>
        ) : null}
      </div>
      {msg && (
        <p className={cn("text-sm whitespace-pre-wrap text-foreground/90", !more && long && "line-clamp-4")}>
          {msg}
        </p>
      )}
      {long && (
        <button className="mt-1 text-xs text-muted-foreground hover:text-foreground" onClick={() => setMore(!more)}>
          {more ? "less" : "more"}
        </button>
      )}
      {t.summary && (
        <p className="mt-2 border-l-2 border-emerald-500/50 pl-2 text-sm text-muted-foreground">
          <span className="text-emerald-300">reply:</span> {t.summary}
        </p>
      )}
      {t.error && <p className="mt-2 border-l-2 border-red-500/50 pl-2 text-sm text-red-300">{t.error}</p>}
      <div className="mt-3 flex flex-wrap items-center gap-1.5">
        {t.held === "approval" && (
          <>
            <Button size="xs" onClick={() => act("Approving", () => Svc.Approve(t.task_id), () => "approved: it's delivered")}>
              <Check /> Approve
            </Button>
            <Button size="xs" variant="outline" onClick={() => act("Denying", () => Svc.Deny(t.task_id), () => "denied")}>
              <X /> Deny
            </Button>
          </>
        )}
        {(t.held === "accept" || t.held === "deferred") && (
          <>
            <Button size="xs" onClick={() => act("Accepting", () => Svc.Accept(t.task_id), () => "accepted: it's delivered")}>
              <Check /> Accept
            </Button>
            {t.held === "accept" && (
              <Button size="xs" variant="outline" onClick={() => act("Deferring", () => Svc.Defer(t.task_id), () => "deferred")}>
                Later
              </Button>
            )}
          </>
        )}
        {!finished && t.trace && (
          <>
            {paused ? (
              <Button size="xs" variant="ghost" onClick={() => act("Resuming the trace", () => Svc.Resume(t.trace!), () => "resumed")}>
                <Play /> Resume trace
              </Button>
            ) : (
              <Button size="xs" variant="ghost" onClick={() => act("Pausing the trace", () => Svc.Pause(t.trace!), () => "paused: nothing more is delivered in it")}>
                <Pause /> Pause trace
              </Button>
            )}
            <Button
              size="xs"
              variant="ghost"
              className="text-red-300"
              onClick={() =>
                confirmAction({
                  title: "Kill this trace?",
                  body: "Every open task in it is cancelled. The agents keep running.",
                  action: "Kill",
                  danger: true,
                  run: () => act("Killing the trace", () => Svc.Kill(t.trace!), (k) => `killed ${k?.length ?? 0} task(s)`),
                })
              }
            >
              <Zap /> Kill trace
            </Button>
          </>
        )}
        <span className="ml-auto font-mono text-[10px] text-muted-foreground/70">
          {t.task_id}
          {t.trace ? ` · ${t.trace}` : ""}
        </span>
      </div>
    </div>
  );
}

function fmtS(s: number) {
  return s < 60 ? s + " s" : s < 3600 ? Math.round(s / 60) + " min" : (s / 3600).toFixed(1) + " h";
}
