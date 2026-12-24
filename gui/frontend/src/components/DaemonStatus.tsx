import { AlertTriangle, Loader2, Monitor, Moon, Pause, Play, Power, RotateCw, SquareTerminal, Sun, SunMoon } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Progress } from "@/components/ui/progress";
import { Svc, type ProgressEvent } from "@/lib/api";
import { isTick } from "@/lib/download";
import { Download } from "./Download";
import { act } from "@/lib/act";
import { useStore } from "@/lib/store";
import { cn } from "@/lib/utils";
import { stopAgentyard } from "./StopAgentyard";
import { UpdateStatus, restartToUpdate, updateLine } from "./UpdateStatus";
import { UpdateIcon } from "@/components/icons";
import { choices, setTermDark, setTheme, useTheme, type ThemeChoice } from "@/lib/theme";

// DaemonStatus is the sidebar's footer: whether the daemon runs, what's
// wrong with it, and what you can do about it.
export function DaemonStatus() {
  const snap = useStore((s) => s.snap);
  const setupStep = useStore((s) => (s.snap?.daemon_starting ? lastSetup(s.progress) : null));
  const d = snap?.daemon;
  const paused = snap?.paused;
  const pausedAll = !!paused?.all;

  return (
    <div className="flex flex-col gap-2 px-1 pb-1 text-xs">
      <UpdateStatus />
      {snap?.daemon_older && (
        <div className="rounded-md border border-amber-500/40 bg-amber-500/10 p-2 text-amber-800 dark:text-amber-200">
          <div className="mb-1 flex items-center gap-1 font-medium">
            <AlertTriangle className="size-3.5" /> The daemon is an older agentyard
          </div>
          <p className="mb-2 text-amber-800/80 dark:text-amber-200/80">It may not understand what this app writes. Restarting it keeps agents running.</p>
          <Button size="xs" variant="outline" onClick={() => act("Restarting the daemon", () => Svc.RestartDaemon(), (m) => m)}>
            <RotateCw /> Restart the daemon
          </Button>
        </div>
      )}
      {d?.mesh_error && (
        <div className="rounded-md border border-red-500/40 bg-red-500/10 p-2 text-red-800 dark:text-red-200" title={d.mesh_error}>
          <div className="mb-1 font-medium">mesh.yaml didn't load</div>
          <p className="line-clamp-4 break-words text-red-800/80 dark:text-red-200/80">{d.mesh_error}</p>
          <p className="mt-1 text-red-800/60 dark:text-red-200/60">The daemon keeps using the last good version.</p>
        </div>
      )}
      {snap?.daemon_start_error && (
        <div className="rounded-md border border-red-500/40 bg-red-500/10 p-2 text-red-800 dark:text-red-200">
          <div className="mb-1 font-medium">The daemon didn't start</div>
          <p className="mb-2 line-clamp-6 break-words text-red-800/80 dark:text-red-200/80 select-text">{snap.daemon_start_error}</p>
          <Button size="xs" variant="outline" onClick={() => act("Starting the daemon", () => Svc.RestartDaemon(), (m) => m)}>
            <RotateCw /> Try again
          </Button>
        </div>
      )}
      {snap?.error && !snap.daemon_start_error && !snap.daemon_starting && <p className="break-words text-red-700 dark:text-red-300">{snap.error}</p>}
      {snap?.daemon_starting && setupStep && (
        <div className="rounded-md border border-border/60 bg-sidebar-accent/40 p-2">
          {isTick(setupStep) ? (
            <Download e={setupStep} />
          ) : (
            <Progress value={null} aria-label={setupStep.msg} className="gap-1">
              <span className="min-w-0 truncate text-xs">Setting up: {setupStep.msg}</span>
            </Progress>
          )}
        </div>
      )}
      {pausedAll && (
        <div className="flex items-center gap-1.5 rounded-md bg-sky-500/15 px-2 py-1 text-sky-800 dark:text-sky-200">
          <Pause className="size-3.5" /> Delivery paused
          <Button size="xs" variant="ghost" className="ml-auto h-5" onClick={() => act("Resuming delivery", () => Svc.Resume(""), () => "delivery resumed")}>
            Resume
          </Button>
        </div>
      )}
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <button className="flex items-center gap-2 rounded-md px-2 py-1.5 text-left hover:bg-sidebar-accent" />
          }
        >
          {snap?.daemon_starting ? (
            <Loader2 className="size-3 animate-spin text-muted-foreground" />
          ) : (
            <span className={cn("size-1.5 rounded-full", d ? "bg-emerald-600 dark:bg-emerald-400" : "bg-zinc-500")} />
          )}
          <span className="text-muted-foreground">
            {d ? `daemon running · up ${since(d.started)}` : snap?.daemon_starting ? (snap.daemon_setup ? `setting up: ${snap.daemon_setup}` : "starting the daemon…") : "daemon not running"}
          </span>
        </DropdownMenuTrigger>
        <DropdownMenuContent side="top" align="start" className="w-60">
          {!d && (
            <DropdownMenuItem onClick={() => act("Starting the resident agents", () => Svc.Start(null), () => "started")}>
              <Play /> Start the resident agents
            </DropdownMenuItem>
          )}
          {d && (
            <>
              {pausedAll ? (
                <DropdownMenuItem onClick={() => act("Resuming delivery", () => Svc.Resume(""), () => "delivery resumed")}>
                  <Play /> Resume all delivery
                </DropdownMenuItem>
              ) : (
                <DropdownMenuItem onClick={() => act("Pausing delivery", () => Svc.Pause(""), () => "delivery paused: nothing more is typed into agents")}>
                  <Pause /> Pause all delivery
                </DropdownMenuItem>
              )}
              <DropdownMenuItem onClick={() => act("Restarting the daemon", () => Svc.RestartDaemon(), (m) => m)}>
                <RotateCw /> Restart the daemon (agents keep running)
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              {snap?.update && (
                <>
                  <DropdownMenuItem
                    disabled={snap.update.state === "off" || snap.update.state === "checking" || snap.update.state === "downloading" || snap.update.state === "installing"}
                    onClick={() => (snap.update!.state === "ready" ? restartToUpdate() : act("Checking for updates", () => Svc.CheckForUpdates()))}
                    title={updateLine(snap.update)}
                  >
                    <UpdateIcon /> {snap.update.state === "ready" ? `Restart to update to ${snap.update.latest}` : "Check for updates"}
                  </DropdownMenuItem>
                  <p className="px-2 pb-1 text-[11px] text-muted-foreground">{updateLine(snap.update)}</p>
                  <DropdownMenuSeparator />
                </>
              )}
              <DropdownMenuItem variant="destructive" onClick={stopAgentyard}>
                <Power /> Stop agentyard…
              </DropdownMenuItem>
            </>
          )}
          <DropdownMenuSeparator />
          <AppearanceMenu />
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}

// AppearanceMenu is the theme, on this machine (lib/theme.ts); ⌘K has it
// too.
function AppearanceMenu() {
  const look = useTheme();
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>
        <SunMoon /> Appearance
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="w-60">
        <DropdownMenuRadioGroup value={look.choice} onValueChange={(v) => setTheme(v as ThemeChoice)}>
          {choices.map((c) => (
            <DropdownMenuRadioItem key={c.value} value={c.value}>
              {c.value === "system" ? <Monitor /> : c.value === "light" ? <Sun /> : <Moon />} {c.label}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
        <DropdownMenuSeparator />
        <DropdownMenuCheckboxItem checked={look.termDark} onCheckedChange={(on) => setTermDark(on)}>
          <SquareTerminal /> Dark terminal in light mode
        </DropdownMenuCheckboxItem>
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  );
}

// lastSetup is the step setup is on while the daemon's first start sets
// this machine up (its download's latest tick, if it counts bytes).
function lastSetup(all: ProgressEvent[]): ProgressEvent | null {
  for (let i = all.length - 1; i >= 0; i--) {
    const e = all[i];
    if (e.agent === "setup" && e.op === "setup") return e.status === "start" || isTick(e) ? e : null;
  }
  return null;
}

function since(t: string | undefined): string {
  if (!t) return "?";
  const s = Math.max(0, (Date.now() - new Date(t).getTime()) / 1000);
  if (s < 90) return Math.round(s) + " s";
  if (s < 5400) return Math.round(s / 60) + " min";
  if (s < 129600) return Math.round(s / 3600) + " h";
  return Math.round(s / 86400) + " d";
}
