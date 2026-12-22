// Download is a progress bar for one step: a download's bytes when the
// daemon counts them ("Downloading Codex 0.179.0 — 34.2 MB of 61.0 MB · 4.1
// MB/s"), else, for a step whose tool gives no numbers (an image pull, a
// template build), an indeterminate bar with the step's words.
import { Progress } from "@/components/ui/progress";
import type { ProgressEvent } from "@/lib/api";
import { bytesLine, percent } from "@/lib/download";
import { cn } from "@/lib/utils";

export function Download({ e, className }: { e: ProgressEvent; className?: string }) {
  const b = e.bytes ?? null;
  const value = percent(b);
  const what = b ? bytesLine(b, e.rate ?? 0) : "";
  return (
    <Progress value={value} className={cn("gap-1", className)} aria-label={e.msg} getAriaValueText={() => (what ? `${e.msg}: ${what}` : e.msg)}>
      <div className="flex w-full min-w-0 items-baseline gap-2 text-xs">
        <span className="min-w-0 truncate">{upper(e.msg)}</span>
        {what && <span className="ml-auto shrink-0 text-muted-foreground tabular-nums">{what}</span>}
      </div>
    </Progress>
  );
}

function upper(s: string): string {
  return s ? s[0].toUpperCase() + s.slice(1) : s;
}
