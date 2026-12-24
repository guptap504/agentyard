import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { ArrowRight, Check, ChevronRight, Clock, Loader2, Pause, Play, Send, Trash2, X, Zap } from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { Svc, errText, type Task } from "@/lib/api";
import { act } from "@/lib/act";
import { agents, show, useStore } from "@/lib/store";
import { confirmAction } from "@/components/Confirm";
import { OptionSelect, type Opt } from "@/components/fields";
import { TopNav } from "@/components/TopNav";
import messagesArt from "@/assets/illustrations/messages.webp";

// USER is who a task sent from here comes from (broker.UserSender).
const USER = "the user";

// Messages are the tasks agents send each other, and the ones you send
// them: those held for you first, then the open ones, then the finished
// ones. A task opens to its whole message and reply.
export function Messages() {
  const tasks = useStore((s) => s.snap?.tasks ?? []);
  const canSend = useStore((s) => agents(s).some((a) => a.kind !== "worker" && !a.host));
  const paused = useStore((s) => s.snap?.paused);
  const held = tasks.filter((t) => t.held);
  const open = tasks.filter((t) => !t.held && (t.status === "submitted" || t.status === "working" || t.status === "awaiting_approval"));
  const done = tasks.filter((t) => !t.held && !open.includes(t)).slice(-50).reverse();
  // Which rows are open, kept here: a task moves between the sections
  // (approved, it goes from Waiting to Open), and a row of its own in each
  // would close as it moved. One that waited for you opens to start with,
  // and stays so until you close it.
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const waited = useRef(new Set<string>());
  for (const t of held) waited.current.add(t.task_id);
  const row = (t: Task, paused: boolean) => {
    const on = expanded[t.task_id] ?? waited.current.has(t.task_id);
    return <TaskRow key={t.task_id} t={t} paused={paused} open={on} onToggle={() => setExpanded((m) => ({ ...m, [t.task_id]: !on }))} />;
  };
  const pausedTraces = new Set(paused?.traces ?? []);

  return (
    <div className="flex h-full flex-col">
      <header data-view-header className="flex h-11 shrink-0 items-center gap-2 border-b border-border/60 px-4 [--wails-draggable:drag]">
        <h1 className="text-sm font-medium">Messages</h1>
        <span className="text-xs text-muted-foreground">tasks between agents, and yours to them</span>
        <div className="ml-auto flex gap-1 [--wails-draggable:no-drag]">
          {done.length > 0 && (
            <Button
              size="xs"
              variant="ghost"
              onClick={() =>
                confirmAction({
                  title: "Clear the finished tasks?",
                  body: "They leave this list. Checkpoints stay (agentyard rollback still works), and a reply an agent hasn't had yet stays until it has.",
                  action: "Clear",
                  run: () => forget([]),
                })
              }
            >
              <Trash2 /> Clear finished
            </Button>
          )}
          {open.length > 0 && (
            <Button
              size="xs"
              variant="ghost"
              className="text-red-700 dark:text-red-300"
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
        <div className="mx-auto flex min-h-full max-w-3xl flex-col space-y-8 p-6">
          <Compose />
          {tasks.length === 0 && (
            <Empty>
              <EmptyHeader>
                <EmptyMedia>
                  <img src={messagesArt} alt="" width={128} height={128} className="illustration" />
                </EmptyMedia>
                <EmptyTitle>No messages yet</EmptyTitle>
                <EmptyDescription>
                  {canSend
                    ? "Send one above, or peer agents in Peers: when one asks another for something (a2a_send_task), the task shows here, with who asked whom, what, and the reply."
                    : "Add a project on this computer to send it tasks from here (tasks of your own go to this computer's agents for now), or peer agents in Peers: when one asks another for something (a2a_send_task), the task shows here, with the reply."}
                </EmptyDescription>
              </EmptyHeader>
            </Empty>
          )}
          {held.length > 0 && (
            <Section title="Waiting for you" count={held.length} tone="amber">
              {held.map((t) => row(t, !!t.trace && pausedTraces.has(t.trace)))}
            </Section>
          )}
          {open.length > 0 && (
            <Section title="Open" count={open.length}>
              {open.map((t) => row(t, !!t.trace && pausedTraces.has(t.trace)))}
            </Section>
          )}
          {done.length > 0 && (
            <Section title="Finished" count={done.length}>
              {done.map((t) => row(t, false))}
            </Section>
          )}
        </div>
      </ScrollArea>
    </div>
  );
}

async function forget(ids: string[]) {
  try {
    const r = await Svc.Forget(ids);
    const n = r?.removed?.length ?? 0;
    const kept = r?.kept ?? [];
    if (kept.length) toast.warning(n ? `Removed ${n}; kept ${kept.length}` : "Kept it", { description: kept.join("; ") });
  } catch (e) {
    toast.error("Couldn't remove it", { description: errText(e) });
  }
}

const RUNNING = new Set(["idle", "waiting", "working", "starting", "building"]);

// Compose sends a task of your own to any of this machine's agents: it's
// delivered as a peer's would be, and its reply shows below.
// lastTo keeps the recipient while you look at other pages.
let lastTo = "";

function Compose() {
  const all = useStore((s) => agents(s).filter((a) => a.kind !== "worker" && !a.host));
  const [to, setToState] = useState(() => (all.some((a) => a.address === lastTo) ? lastTo : ""));
  const setTo = (v: string) => setToState((lastTo = v));
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const running = all.filter((a) => RUNNING.has(a.state));
  useEffect(() => {
    if (!to && running.length) setTo(running[0].address);
  }, [to, running]);
  if (all.length === 0) return null;

  const options: Opt[] = [...all]
    .sort((a, b) => Number(RUNNING.has(b.state)) - Number(RUNNING.has(a.state)))
    .map((a) => ({ value: a.address, label: a.address, detail: RUNNING.has(a.state) ? a.state : "stopped: sending starts it" }));
  const send = async () => {
    if (!to || !text.trim() || busy) return;
    setBusy(true);
    try {
      await Svc.Send(to, text);
      setText(""); // it's the newest line below, and its reply shows there
    } catch (e) {
      toast.error(`Couldn't send to ${to}`, { description: errText(e) });
    } finally {
      setBusy(false);
    }
  };
  const keys = (e: KeyboardEvent) => {
    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      send();
    }
  };
  return (
    <section className="rounded-lg border border-border/60 bg-card/50 p-3">
      <div className="mb-2 flex items-center gap-2 text-sm">
        <span className="font-medium">You</span>
        <ArrowRight className="size-3.5 text-muted-foreground" />
        <OptionSelect value={to} onChange={setTo} options={options} label="Send to" className="h-7 w-56" />
      </div>
      <Textarea
        value={text}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={keys}
        rows={3}
        placeholder={to ? `What should ${to} do? It gets this as a task, like one from a peer, and replies here.` : "Choose an agent."}
        aria-label="Message"
      />
      <div className="mt-2 flex items-center gap-2">
        <span className="text-xs text-muted-foreground">⌘↵ sends. It waits for the agent's turn to end, as a peer's task does.</span>
        <Button size="sm" className="ml-auto" disabled={!to || !text.trim() || busy} onClick={send}>
          {busy ? <Loader2 className="animate-spin" /> : <Send />} Send
        </Button>
      </div>
    </section>
  );
}

function Section(p: { title: string; count: number; tone?: "amber"; children: React.ReactNode }) {
  return (
    <section>
      <h2 className={cn("mb-3 text-xs font-medium tracking-wide uppercase", p.tone === "amber" ? "text-amber-700 dark:text-amber-300" : "text-muted-foreground")}>
        {p.title} <span className="tabular-nums">· {p.count}</span>
      </h2>
      <div className="space-y-2">{p.children}</div>
    </section>
  );
}

const statusTone: Record<string, string> = {
  submitted: "bg-sky-500/15 text-sky-700 dark:text-sky-300",
  awaiting_approval: "bg-amber-500/15 text-amber-800 dark:text-amber-300",
  working: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300",
  completed: "bg-zinc-500/15 text-zinc-700 dark:text-zinc-300",
  canceled: "bg-zinc-500/15 text-zinc-600 dark:text-zinc-400",
  failed: "bg-red-500/15 text-red-700 dark:text-red-300",
};

const heldWords: Record<string, string> = {
  approval: "needs your approval",
  accept: "waits for you to accept it",
  deferred: "deferred",
  paused: "paused",
};

function Who({ name }: { name: string }) {
  if (name === USER) return <span className="font-medium">You</span>;
  return (
    <button
      className="font-medium hover:underline"
      onClick={(e) => {
        e.stopPropagation();
        show({ kind: "agent", agent: name });
      }}
    >
      {name}
    </button>
  );
}

// TaskRow is one task: a line, which opens to its whole message and reply.
// Whether it's open is Messages', which outlives the row.
function TaskRow({ t, paused, open, onToggle }: { t: Task; paused: boolean; open: boolean; onToggle: () => void }) {
  const [full, setFull] = useState<Task | null>(null);
  const [loadErr, setLoadErr] = useState("");
  const finished = t.status === "completed" || t.status === "failed" || t.status === "canceled";

  // The list has the first line; the detail has the rest. Fetched when it
  // opens, and again when the task changes.
  useEffect(() => {
    if (!open) return;
    let live = true;
    Svc.Task(t.task_id)
      .then((d) => live && (setFull(d), setLoadErr("")))
      .catch((e) => live && setLoadErr(errText(e)));
    return () => {
      live = false;
    };
  }, [open, t.task_id, t.status, t.updated]);
  const d = full ?? t;
  const reply = finished && (d.summary || d.artifacts);

  return (
    <div className={cn("rounded-lg border bg-card/50", t.held === "approval" || t.held === "accept" ? "border-amber-500/40" : "border-border/60")}>
      <div
        role="button"
        tabIndex={0}
        aria-expanded={open}
        onClick={onToggle}
        // Only the row's own keys: Enter or Space on a button in it (an
        // agent's name, Remove) is that button's, not a toggle.
        onKeyDown={(e) => e.target === e.currentTarget && (e.key === "Enter" || e.key === " ") && (e.preventDefault(), onToggle())}
        className="flex cursor-pointer items-center gap-2 px-3 py-2 text-sm outline-none select-none focus-visible:ring-3 focus-visible:ring-ring/50"
      >
        <ChevronRight className={cn("size-3.5 shrink-0 text-muted-foreground transition-transform", open && "rotate-90")} />
        <Who name={t.from} />
        <ArrowRight className="size-3.5 shrink-0 text-muted-foreground" />
        <Who name={t.to} />
        <Badge variant="secondary" className={cn("border-0", statusTone[t.status])}>
          {t.status.replace("_", " ")}
        </Badge>
        {t.held && <Badge className="border-0 bg-amber-400/90 text-black">{heldWords[t.held] ?? t.held}</Badge>}
        {paused && <Badge variant="outline">trace paused</Badge>}
        {!open && <span className="min-w-0 flex-1 truncate text-muted-foreground">{t.message}</span>}
        <span className={cn("flex shrink-0 items-center gap-1 text-xs text-muted-foreground", open && "ml-auto")} title={stampTitle(t)}>
          <Clock className="size-3" /> {ago(finished ? t.updated : t.created)}
          {t.elapsed_s ? ` · ${fmtS(t.elapsed_s)}` : ""}
        </span>
        {finished && (
          <Button
            size="icon-xs"
            variant="ghost"
            aria-label="Remove from the list"
            title="Remove from the list"
            onClick={(e) => {
              e.stopPropagation();
              forget([t.task_id]);
            }}
          >
            <X />
          </Button>
        )}
      </div>

      {open && (
        <div className="space-y-3 border-t border-border/60 px-3 pt-2 pb-3">
          {loadErr && <p className="text-xs text-red-700 dark:text-red-300">{loadErr}</p>}
          <Block label="Message" when={t.created}>
            <p className="text-sm whitespace-pre-wrap text-foreground/90 select-text">{d.message}</p>
          </Block>
          {reply && (
            <Block label="Reply" when={t.updated} tone="ok">
              <p className="text-sm whitespace-pre-wrap select-text">{d.summary}</p>
              {d.artifacts?.breaking && <p className="mt-1.5 text-sm text-red-700 dark:text-red-300 select-text">Breaking: {d.artifacts.breaking}</p>}
              {d.artifacts?.deviations && <p className="mt-1.5 text-sm text-amber-700 dark:text-amber-300 select-text">Done differently: {d.artifacts.deviations}</p>}
              <Artifacts t={d} />
            </Block>
          )}
          {d.error && (
            <Block label={t.status === "canceled" ? "Cancelled" : "Failed"} when={t.updated} tone="bad">
              <p className="text-sm text-red-700 dark:text-red-300 select-text">{d.error}</p>
            </Block>
          )}
          {!finished && !t.held && <p className="text-xs text-muted-foreground">{d.peer_state || "No reply yet."}</p>}
          <Actions t={t} paused={paused} finished={finished} />
        </div>
      )}
    </div>
  );
}

function Block(p: { label: string; when?: string; tone?: "ok" | "bad"; children: React.ReactNode }) {
  return (
    <div className={cn("border-l-2 pl-2.5", p.tone === "ok" ? "border-emerald-500/50" : p.tone === "bad" ? "border-red-500/50" : "border-border")}>
      <div className="mb-0.5 flex items-center gap-2 text-[11px] tracking-wide text-muted-foreground uppercase">
        <span className={cn(p.tone === "ok" && "text-emerald-700 dark:text-emerald-300")}>{p.label}</span>
        {p.when && <span className="normal-case tracking-normal">{fullTime(p.when)}</span>}
      </div>
      {p.children}
    </div>
  );
}

function Artifacts({ t }: { t: Task }) {
  const a = t.artifacts;
  if (!a) return null;
  const rows: [string, string][] = [];
  if (a.commit) rows.push(["Commit", a.commit + (a.branch ? ` on ${a.branch}` : "")]);
  else if (a.branch) rows.push(["Branch", a.branch]);
  if (a.files?.length) rows.push(["Files", a.files.join(", ")]);
  if (a.tests) rows.push(["Tests", a.tests]);
  if (!rows.length) return null;
  return (
    <dl className="mt-2 grid grid-cols-[4.5rem_1fr] gap-x-3 gap-y-0.5 text-xs">
      {rows.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-muted-foreground">{k}</dt>
          <dd className="font-mono break-all select-text">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

function Actions({ t, paused, finished }: { t: Task; paused: boolean; finished: boolean }) {
  return (
    <div className="flex flex-wrap items-center gap-1.5">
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
            className="text-red-700 dark:text-red-300"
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
      <span className="ml-auto font-mono text-[10px] text-muted-foreground/70 select-text">
        {t.task_id}
        {t.trace ? ` · ${t.trace}` : ""}
      </span>
    </div>
  );
}

// ago is a time as "just now", "4 min ago", "3 h ago", or a date.
function ago(iso?: string) {
  if (!iso) return "";
  const t = new Date(iso);
  const s = Math.max(0, (Date.now() - t.getTime()) / 1000);
  if (s < 45) return "just now";
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  return t.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

function fullTime(iso?: string) {
  if (!iso) return "";
  return new Date(iso).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function stampTitle(t: Task) {
  const parts = [`Sent ${fullTime(t.created)}`];
  if (t.updated && t.updated !== t.created) parts.push(`last change ${fullTime(t.updated)}`);
  return parts.join(", ");
}

function fmtS(s: number) {
  return s < 60 ? s + " s" : s < 3600 ? Math.round(s / 60) + " min" : (s / 3600).toFixed(1) + " h";
}
