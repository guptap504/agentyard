// TopNav is the app-wide views, at the right end of every view's top bar:
// Agents (the home view, and each agent's own), Messages (with the count
// held for you), Activity, Peers and Machines.
import type { LucideIcon } from "lucide-react";
import { ActivityIcon, MachineIcon, MessagesIcon, PeersIcon, YardIcon } from "@/components/icons";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import { label as keyLabel, type Action } from "@/lib/keys";
import { show, useStore } from "@/lib/store";

type Kind = "home" | "messages" | "activity" | "peers" | "machines";

const items: { kind: Kind; icon: LucideIcon; label: string; tip: string }[] = [
  {
    kind: "home",
    icon: YardIcon,
    label: "Agents",
    tip: "Your agents: pick one in the sidebar",
  },
  {
    kind: "messages",
    icon: MessagesIcon,
    label: "Messages",
    tip: "Tasks between agents, and those held for you",
  },
  {
    kind: "activity",
    icon: ActivityIcon,
    label: "Activity",
    tip: "Starts, stops, builds and the audit log",
  },
  {
    kind: "peers",
    icon: PeersIcon,
    label: "Peers",
    tip: "Who may send tasks to whom",
  },
  {
    kind: "machines",
    icon: MachineIcon,
    label: "Machines",
    tip: "Other machines over ssh: add, update or remove one",
  },
];

export function TopNav({ className }: { className?: string }) {
  const view = useStore((s) => s.view.kind);
  const held = useStore((s) => (s.snap?.tasks ?? []).filter((t) => t.held).length);
  return (
    <nav className={cn("flex shrink-0 items-center gap-0.5 [--wails-draggable:no-drag]", className)} aria-label="Views">
      {items.map(({ kind, icon: Icon, label, tip }) => {
        const on = view === kind || (kind === "home" && view === "agent");
        const badge = kind === "messages" && held > 0 ? held : 0;
        return (
          <Tooltip key={kind}>
            <TooltipTrigger
              render={
                <button
                  onClick={() => show(on || kind === "home" ? { kind: "home" } : { kind })}
                  aria-pressed={on}
                  aria-label={label}
                  className={cn(
                    "relative flex h-7 min-w-7 items-center justify-center gap-1 rounded-md px-1.5 text-xs transition-colors",
                    on ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:bg-accent/50 hover:text-foreground",
                  )}
                />
              }
            >
              <Icon className="size-4" />
              {badge > 0 && <span className="rounded-full bg-amber-400/90 px-1.5 text-[10px] leading-4 font-medium text-black">{badge}</span>}
            </TooltipTrigger>
            <TooltipContent>
              <span className="font-medium">{label}</span> · {tip}
              <Kbd className="ml-1.5">{keyLabel(`view-${kind}` as Action)}</Kbd>
            </TooltipContent>
          </Tooltip>
        );
      })}
    </nav>
  );
}
