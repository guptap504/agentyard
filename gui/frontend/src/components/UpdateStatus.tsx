// UpdateStatus is the self-updater in the sidebar's footer: a card when
// an update is downloaded and ready, and a note once after updating.
import { useEffect } from "react";
import { ArrowUpCircle } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Svc } from "@/lib/api";
import { act } from "@/lib/act";
import { useStore } from "@/lib/store";

let toldUpdated = false;

export function UpdateStatus() {
  const u = useStore((s) => s.snap?.update);
  useEffect(() => {
    if (u?.updated && !toldUpdated) {
      toldUpdated = true;
      toast.success(`Updated to agentyard ${u.current}`, { description: `From ${u.updated}. Agents kept running.` });
    }
  }, [u?.updated, u?.current]);
  if (u?.state !== "ready") return null;
  return (
    <div className="rounded-md border border-amber-500/40 bg-amber-500/10 p-2 text-amber-100">
      <div className="mb-1 flex items-center gap-1 font-medium">
        <ArrowUpCircle className="size-3.5 text-amber-400" /> agentyard {u.latest} is ready
      </div>
      <p className="mb-2 text-amber-100/75">
        {u.notes ? firstLine(u.notes) : "Downloaded and checked."} The app restarts; agents keep running.
      </p>
      <Button size="xs" onClick={() => act("Updating agentyard", () => Svc.RestartToUpdate())}>
        Restart to update
      </Button>
    </div>
  );
}

// updateLine is the footer menu's line about updates.
export function updateLine(u: { state: string; current: string; latest?: string; why?: string; error?: string } | undefined): string {
  if (!u) return "";
  switch (u.state) {
    case "off":
      return `agentyard ${u.current}: ${u.why || "doesn't update itself"}`;
    case "checking":
      return `agentyard ${u.current}: checking for updates…`;
    case "downloading":
      return `agentyard ${u.current}: downloading ${u.latest}…`;
    case "ready":
      return `agentyard ${u.latest} is ready: restart to update`;
    case "error":
      return `agentyard ${u.current}: the update check failed (${u.error})`;
  }
  return `agentyard ${u.current}${u.latest && u.latest === u.current ? ": up to date" : ""}`;
}

function firstLine(s: string): string {
  const l = s.split("\n").map((x) => x.replace(/^[#*\-\s]+/, "").trim()).find(Boolean) ?? "";
  return l.length > 120 ? l.slice(0, 117) + "…" : l + (/[.!?]$/.test(l) ? "" : ".");
}
