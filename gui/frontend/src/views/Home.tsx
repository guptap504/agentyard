import { AlertTriangle, Play } from "lucide-react";
import { AddProjectIcon, MachineIcon, UnisolatedIcon } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import { dot, groups, status, tone, toneText } from "@/lib/agents";
import { Svc } from "@/lib/api";
import { act } from "@/lib/act";
import { label } from "@/lib/keys";
import { agents, set, show, subtitle, useStore } from "@/lib/store";
import { TopNav } from "@/components/TopNav";
import { Note } from "@/components/fields";
import { AdminSteps, adminSteps, sandboxLabel, useMachine } from "@/components/setup";
import yard from "@/assets/illustrations/yard.webp";

// Home is the overview: who needs you, every agent at a glance, and what
// agentyard wants you to know.
export function Home() {
  const list = useStore((s) => agents(s));
  const links = useStore((s) => (s.snap?.links ?? []).filter((l) => l.dials));
  const snap = useStore((s) => s.snap);
  const need = list.filter((a) => a.attention !== "");
  const warnings = snap?.warnings ?? [];
  const git = snap?.git ?? [];
  const { machine, loaded } = useMachine("", true);
  const unisolated = loaded && machine.default === "none";
  const why = (machine.sandboxes ?? []).find((s) => s.id === "vm")?.why;

  return (
    <div className="h-full overflow-y-auto">
      <header data-view-header className="sticky top-0 z-10 flex h-11 items-center justify-end bg-background/80 px-3 backdrop-blur [--wails-draggable:drag]">
        <TopNav />
      </header>
      <div className="mx-auto flex min-h-[calc(100%-var(--topbar-height))] max-w-3xl flex-col space-y-8 px-6 pb-10">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Agents</h1>
          <p className="text-sm text-muted-foreground">
            {list.length === 0
              ? "No projects yet."
              : `${list.filter((a) => a.running).length} of ${list.length} running` + (need.length ? ` · ${need.length} need you` : "")}
          </p>
        </div>

        {list.length === 0 && (
          <div className="flex flex-1 items-center">
            <div className="w-full rounded-xl border border-dashed border-border p-8 text-center">
              <img src={yard} alt="" width={128} height={128} className="illustration mx-auto mb-4" />
              <p className="mb-4 text-sm text-muted-foreground">
                Add a project folder: agentyard gives it a coding agent{loaded && machine.default !== "none" ? ` in its own ${sandboxLabel(machine, machine.default).toLowerCase()}` : ""}, with your login reused.
              </p>
              <div className="flex flex-wrap justify-center gap-2">
                <Button onClick={() => set({ addOpen: true, addHost: "" })}>
                  <AddProjectIcon /> Add a project
                </Button>
                {links.map((l) => (
                  <Button key={l.host} variant="outline" disabled={!l.up} title={l.up ? undefined : `${l.host} isn't linked`} onClick={() => set({ addOpen: true, addHost: l.host })}>
                    <MachineIcon /> On {l.host}
                  </Button>
                ))}
              </div>
            </div>
          </div>
        )}

        {need.length > 0 && (
          <section className="space-y-2">
            <h2 className="text-xs font-medium tracking-wide text-amber-700 dark:text-amber-300 uppercase">Needs you</h2>
            {need.map((a) => (
              <button
                key={a.address}
                onClick={() => show({ kind: "agent", agent: a.address })}
                className="flex w-full items-center gap-3 rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-left hover:bg-amber-500/10"
              >
                <span className={cn("size-2 rounded-full", dot[tone(a)])} />
                <span className="font-medium">{a.name}</span>
                <span className="text-sm text-amber-800/90 dark:text-amber-200/90">{a.attention}</span>
              </button>
            ))}
          </section>
        )}

        {groups(list).map((g) => (
          <section key={g.host} className="space-y-2">
            <h2 className="text-xs font-medium tracking-wide text-muted-foreground uppercase">{g.host || "This computer"}</h2>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              {g.agents.map((a) => (
                <button
                  key={a.address}
                  onClick={() => show({ kind: "agent", agent: a.address })}
                  className="rounded-lg border border-border/60 bg-card/40 p-3 text-left hover:bg-card"
                >
                  <div className="flex items-center gap-2">
                    <span className={cn("size-2 rounded-full", dot[tone(a)])} />
                    <span className="font-medium">{a.name}</span>
                    {a.unseen && <span className="size-1.5 rounded-full bg-violet-600 dark:bg-violet-400" title="Finished since you last looked" />}
                    <span className={cn("ml-auto text-xs", toneText[tone(a)])}>{status(a)}</span>
                  </div>
                  <p className="mt-1 truncate text-xs text-muted-foreground">
                    {subtitle(a)}
                  </p>
                </button>
              ))}
            </div>
          </section>
        ))}

        {list.some((a) => a.lifecycle === "resident" && !a.running) && (
          <Button variant="outline" onClick={() => act("Starting the resident agents", () => Svc.Start(null), () => "started")}>
            <Play /> Start the resident agents
          </Button>
        )}

        {unisolated && (
          <section className="space-y-2">
            <Note tone="warn" icon={UnisolatedIcon} title="Agents on this machine run without isolation">
              <p>
                Each one runs as you, and can read and change everything your account can{why ? ` (${why})` : ""}.
                {adminSteps(machine, true).length > 0 ? " One admin command would give them a sandbox:" : ""}
              </p>
            </Note>
            <AdminSteps machine={machine} defaults />
          </section>
        )}

        {(warnings.length > 0 || git.length > 0) && (
          <section className="space-y-2">
            <h2 className="text-xs font-medium tracking-wide text-muted-foreground uppercase">Worth knowing</h2>
            {git.map((g) => (
              <div key={g.agent + g.fingerprint} className="flex gap-2 rounded-lg border border-amber-500/30 p-3 text-sm">
                <AlertTriangle className="mt-0.5 size-4 shrink-0 text-amber-700 dark:text-amber-300" />
                <div>
                  <span className="font-medium">{g.agent}</span>: its .git changed ({g.summary}). Review it with{" "}
                  <code className="text-xs">agentyard git review {g.agent}</code>.
                </div>
              </div>
            ))}
            {warnings.map((w, i) => (
              <div key={i} className="flex gap-2 rounded-lg border border-border/60 p-3 text-sm text-muted-foreground">
                <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                <p>{w}</p>
              </div>
            ))}
          </section>
        )}

        <p className="text-xs text-muted-foreground">
          <Kbd>{label("agents")}</Kbd> agents · <Kbd>{label("palette")}</Kbd> commands · <Kbd>{label("attention")}</Kbd> whoever needs you · <Kbd>{label("next-agent")}</Kbd>
          <Kbd>{label("prev-agent")}</Kbd> next, previous · <Kbd>{label("window-0")}</Kbd>… windows · <Kbd>{label("new-shell")}</Kbd> new shell ·{" "}
          <button className="underline-offset-2 hover:text-foreground hover:underline" onClick={() => set({ shortcuts: true })}>
            all shortcuts <Kbd>{label("shortcuts")}</Kbd>
          </button>
        </p>
      </div>
    </div>
  );
}
