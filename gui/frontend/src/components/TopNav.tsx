// TopNav is the app-wide views, at the right end of every view's top bar:
// Agents (the home view, and each agent's own), Messages (with the count
// held for you), Activity, Peers and Machines.
import { Activity, Bot, Inbox, Network, Server, type LucideIcon } from "lucide-react";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { show, useStore } from "@/lib/store";

type Kind = "home" | "messages" | "activity" | "peers" | "machines";

const items: { kind: Kind; icon: LucideIcon; label: string; tip: string }[] = [
  {
    kind: "home",
    icon: Bot,
    label: "Agents",
    tip: "Your agents: pick one in the sidebar",
  },
  {
    kind: "messages",
    icon: Inbox,
    label: "Messages",
    tip: "Tasks between agents, and those held for you",
  },
  {
    kind: "activity",
    icon: Activity,
    label: "Activity",
    tip: "Starts, stops, builds and the audit log",
  },
  {
    kind: "peers",
    icon: Network,
    label: "Peers",
    tip: "Who may send tasks to whom",
  },
  {
    kind: "machines",
    icon: Server,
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
            </TooltipContent>
          </Tooltip>
        );
      })}
    </nav>
  );
}
