// UpdateStatus is the self-updater in the sidebar's footer: a card when
// an update is downloaded and ready.
import { Button } from "@/components/ui/button";
import { UpdateIcon } from "@/components/icons";
import { Svc } from "@/lib/api";
import { act } from "@/lib/act";
import { useStore } from "@/lib/store";
import { Progress } from "@/components/ui/progress";
import { bytesLine, percent, type Bytes } from "@/lib/download";


// restartToUpdate installs the downloaded update and restarts the app:
// the card's button, the footer menu's, ⌘K's and the menu bar's. Only a
// failure is a toast (act); while it installs, the update shows as
// "installing" and nothing offers it again.
export function restartToUpdate() {
  act("Updating agentyard", () => Svc.RestartToUpdate());
}

export function UpdateStatus() {
  const u = useStore((s) => s.snap?.update);
  if (u?.state === "downloading" && u.bytes)
    return (
      <Progress value={percent(u.bytes)} aria-label={`downloading agentyard ${u.latest}`} className="gap-1 px-2">
        <div className="flex w-full min-w-0 items-baseline gap-2 text-muted-foreground">
          <span className="truncate">Downloading agentyard {u.latest}</span>
          <span className="ml-auto shrink-0 tabular-nums">{bytesLine(u.bytes)}</span>
        </div>
      </Progress>
    );
  if (u?.state !== "ready") return null;
  return (
    <div className="rounded-md border border-amber-500/40 bg-amber-500/10 p-2 text-amber-800 dark:text-amber-100">
      <div className="mb-1 flex items-center gap-1 font-medium">
        <UpdateIcon className="size-3.5 text-amber-700 dark:text-amber-400" /> agentyard {u.latest} is ready
      </div>
      <p className="mb-2 text-amber-800/75 dark:text-amber-100/75">
        {u.notes ? firstLine(u.notes) : "Downloaded and checked."} The app restarts; agents keep running.
      </p>
      <Button size="xs" onClick={restartToUpdate}>
        Restart to update
      </Button>
    </div>
  );
}

// updateLine is the footer menu's line about updates.
export function updateLine(
  u: { state: string; current: string; latest?: string; why?: string; error?: string; bytes?: Bytes | null } | undefined,
): string {
  if (!u) return "";
  switch (u.state) {
    case "off":
      return `agentyard ${u.current}: ${u.why || "doesn't update itself"}`;
    case "checking":
      return `agentyard ${u.current}: checking for updates…`;
    case "downloading":
      return `agentyard ${u.current}: downloading ${u.latest}${u.bytes ? ` (${bytesLine(u.bytes)})` : "…"}`;
    case "ready":
      return `agentyard ${u.latest} is ready: restart to update`;
    case "installing":
      return `agentyard ${u.latest}: installing, then the app restarts…`;
    case "error":
      return `agentyard ${u.current}: the update check failed (${u.error})`;
  }
  return `agentyard ${u.current}${u.latest && u.latest === u.current ? ": up to date" : ""}`;
}

function firstLine(s: string): string {
  const l = s.split("\n").map((x) => x.replace(/^[#*\-\s]+/, "").trim()).find(Boolean) ?? "";
  return l.length > 120 ? l.slice(0, 117) + "…" : l + (/[.!?]$/.test(l) ? "" : ".");
}
