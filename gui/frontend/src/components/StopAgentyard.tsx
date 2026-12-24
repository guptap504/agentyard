import { useEffect, useState } from "react";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import { Svc, errText, on, type Agent, type Task } from "@/lib/api";
import { agents, set, useStore } from "@/lib/store";

// stopAgentyard opens Stop agentyard… (the app menu, the palette, the
// sidebar's footer).
export function stopAgentyard() {
  set({ stopOpen: true, palette: false, switcher: false });
}

// runningHere is whether an agent of this machine runs: it stops.
export function runningHere(a: Agent): boolean {
  return !a.host && (a.running || (a.state !== "stopped" && a.state !== "unknown"));
}

// failingTasks are the open tasks to this machine's agents: stopping an
// agent fails them back to their senders as "stopped by user".
export function failingTasks(tasks: Task[]): Task[] {
  return tasks.filter(
    (t) => !t.to.includes("@") && (t.status === "submitted" || t.status === "working" || t.status === "awaiting_approval"),
  );
}

// StopAgentyard is the whole stop, separate from Quit (which leaves agents
// and the daemon running): every agent here with its VM or sandbox, the
// daemon and agentyard's own Rex server, as agentyard down does; then the
// app quits. Agents on other machines keep running.
export function StopAgentyard() {
  const open = useStore((s) => s.stopOpen);
  const list = useStore((s) => agents(s));
  const tasks = useStore((s) => s.snap?.tasks ?? []);
  const [lines, setLines] = useState<string[]>([]);
  const [phase, setPhase] = useState<"ask" | "stopping" | "done" | "failed">("ask");
  const [err, setErr] = useState("");

  useEffect(() => on<string>("stopping", (l) => setLines((x) => [...x, l])), []);
  useEffect(() => {
    if (open) {
      setLines([]);
      setPhase("ask");
      setErr("");
    }
  }, [open]);

  const here = list.filter(runningHere);
  const elsewhere = list.filter((a) => a.host && a.running);
  const failing = failingTasks(tasks);
  const busy = phase === "stopping" || phase === "done";

  const stop = async () => {
    setPhase("stopping");
    try {
      await Svc.StopAgentyard();
      setPhase("done"); // the app quits in a moment
    } catch (e) {
      setErr(errText(e));
      setPhase("failed");
    }
  };

  return (
    <AlertDialog open={open} onOpenChange={(v) => !v && !busy && set({ stopOpen: false })}>
      <AlertDialogContent className="sm:max-w-md">
        <AlertDialogHeader>
          <AlertDialogTitle>Stop agentyard?</AlertDialogTitle>
          <AlertDialogDescription>
            Every agent on this machine stops with its VM or sandbox, then the daemon and agentyard's own Rex server,
            and the app quits. Their state is kept: they resume when started again. Quit, instead, leaves them running.
          </AlertDialogDescription>
        </AlertDialogHeader>
        {phase === "ask" && (
          <div className="flex flex-col gap-2 text-sm">
            {here.length > 0 ? (
              <div>
                <div className="mb-1 text-xs text-muted-foreground">Stopping:</div>
                <ul className="max-h-40 overflow-y-auto pl-1">
                  {here.map((a) => (
                    <li key={a.address}>
                      {a.name} <span className="text-xs text-muted-foreground">{a.state}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ) : (
              <p className="text-muted-foreground">No agent runs on this machine.</p>
            )}
            {failing.length > 0 && (
              <p className="text-amber-700 dark:text-amber-300">
                {failing.length === 1 ? "1 open task fails" : `${failing.length} open tasks fail`} back to its sender as
                “stopped by user”: {failing.map((t) => `${t.task_id} (to ${t.to})`).join(", ")}.
              </p>
            )}
            {elsewhere.length > 0 && (
              <p className="text-xs text-muted-foreground">
                Agents on other machines keep running: {elsewhere.map((a) => `${a.name} on ${a.host}`).join(", ")}.
              </p>
            )}
          </div>
        )}
        {phase !== "ask" && (
          <div className="flex flex-col gap-2 text-sm">
            {phase === "stopping" && <Progress value={null} aria-label="Stopping agentyard" />}
            <ul className="max-h-48 overflow-y-auto font-mono text-xs text-muted-foreground">
              {lines.map((l, i) => (
                <li key={i}>{l}</li>
              ))}
            </ul>
            {phase === "done" && <p>agentyard stopped. The app quits now.</p>}
            {phase === "failed" && <p className="text-destructive">Not everything stopped: {err}</p>}
          </div>
        )}
        <AlertDialogFooter>
          {!busy && <AlertDialogCancel>{phase === "failed" ? "Close" : "Cancel"}</AlertDialogCancel>}
          {(phase === "ask" || phase === "failed") && (
            <Button variant="destructive" onClick={stop}>
              {phase === "failed" ? "Try again" : "Stop agentyard"}
            </Button>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
