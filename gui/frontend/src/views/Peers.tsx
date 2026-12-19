import { useMemo, useState } from "react";
import {
  ArrowLeft,
  ArrowLeftRight,
  ArrowRight,
  Network,
  Search,
  Server,
  Unlink,
} from "lucide-react";
import { ScrollArea } from "@/components/ui/scroll-area";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { TopNav } from "@/components/TopNav";
import { cn } from "@/lib/utils";
import { Svc, type Agent } from "@/lib/api";
import { act } from "@/lib/act";
import { dot, hostOf, tone } from "@/lib/agents";
import { agents, useStore } from "@/lib/store";

// Link is one pair's state: who may send tasks to whom.
type Link = "none" | "ab" | "ba" | "both";

// Peers is who may send tasks to whom, one row per pair of agents: a
// choice of not linked, one way either way, or both ways. Linked pairs
// come first.
export function Peers() {
  const list = useStore((s) => agents(s).filter((a) => a.kind !== "worker"));
  const peers = useStore((s) => s.snap?.peers ?? {});
  const [q, setQ] = useState("");
  const may = (a: string, b: string) => (peers[a] ?? []).includes(b);

  const pairs = useMemo(() => {
    const out: { a: Agent; b: Agent; link: Link }[] = [];
    for (let i = 0; i < list.length; i++)
      for (let j = i + 1; j < list.length; j++) {
        const a = list[i],
          b = list[j];
        const ab = may(a.address, b.address),
          ba = may(b.address, a.address);
        out.push({
          a,
          b,
          link: ab && ba ? "both" : ab ? "ab" : ba ? "ba" : "none",
        });
      }
    const f = q.trim().toLowerCase();
    return out
      .filter(
        (p) =>
          !f ||
          p.a.address.toLowerCase().includes(f) ||
          p.b.address.toLowerCase().includes(f),
      )
      .sort((x, y) => Number(x.link === "none") - Number(y.link === "none"));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [list, peers, q]);
  const linked = pairs.filter((p) => p.link !== "none");
  const unlinked = pairs.filter((p) => p.link === "none");

  // set moves a pair to want: at most one call per direction that changes.
  const set = (a: string, b: string, from: Link, want: Link) => {
    if (from === want) return;
    const has = (l: Link) => ({
      ab: l === "ab" || l === "both",
      ba: l === "ba" || l === "both",
    });
    const h0 = has(from),
      h1 = has(want);
    const steps: (() => Promise<unknown>)[] = [];
    if (h0.ab !== h1.ab)
      steps.push(() => (h1.ab ? Svc.Peer(a, b, true) : Svc.Unpeer(a, b, true)));
    if (h0.ba !== h1.ba)
      steps.push(() => (h1.ba ? Svc.Peer(b, a, true) : Svc.Unpeer(b, a, true)));
    const say: Record<Link, string> = {
      none: `${a} and ${b} can't message each other`,
      ab: `${a} may send tasks to ${b}`,
      ba: `${b} may send tasks to ${a}`,
      both: `${a} and ${b} may message each other`,
    };
    act(
      say[want],
      async () => {
        for (const s of steps) await s();
      },
      () => say[want],
    );
  };

  return (
    <div className="flex h-full flex-col">
      <header className="flex h-11 shrink-0 items-center gap-2 border-b border-border/60 px-4 [--wails-draggable:drag]">
        <h1 className="text-sm font-medium">Peers</h1>
        <span className="text-xs text-muted-foreground">
          who may send tasks to whom
        </span>
        <TopNav className="ml-auto" />
      </header>
      <ScrollArea className="min-h-0 flex-1">
        {list.length < 2 ? (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Network />
              </EmptyMedia>
              <EmptyTitle>Peers need two agents</EmptyTitle>
              <EmptyDescription>
                Add another project; then choose here which agents may ask which
                for help.
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <div className="mx-auto max-w-3xl space-y-6 p-6">
            <div className="flex items-start gap-4">
              <p className="flex-1 text-sm text-muted-foreground">
                An agent can send a task only to the agents it's linked to. Each
                direction is its own choice; it's written to mesh.yaml and
                applies at once.
              </p>
              {pairs.length > 6 || q ? (
                <div className="relative w-52 shrink-0">
                  <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={q}
                    onChange={(e) => setQ(e.target.value)}
                    placeholder="Filter agents"
                    className="h-8 pl-8 text-sm"
                  />
                </div>
              ) : null}
            </div>

            <Group
              title="Linked"
              count={linked.length}
              empty="No agent may message another yet: pick a direction below."
            >
              {linked.map((p) => (
                <PairRow
                  key={p.a.address + "|" + p.b.address}
                  {...p}
                  onSet={(w) => set(p.a.address, p.b.address, p.link, w)}
                />
              ))}
            </Group>
            {unlinked.length > 0 && (
              <Group title="Not linked" count={unlinked.length}>
                {unlinked.map((p) => (
                  <PairRow
                    key={p.a.address + "|" + p.b.address}
                    {...p}
                    onSet={(w) => set(p.a.address, p.b.address, p.link, w)}
                  />
                ))}
              </Group>
            )}
          </div>
        )}
      </ScrollArea>
    </div>
  );
}

function Group({
  title,
  count,
  empty,
  children,
}: {
  title: string;
  count: number;
  empty?: string;
  children: React.ReactNode;
}) {
  return (
    <section className="space-y-2">
      <h2 className="flex items-center gap-2 text-xs font-medium tracking-wide text-muted-foreground uppercase">
        {title}{" "}
        <span className="rounded bg-muted px-1.5 text-[10px] normal-case">
          {count}
        </span>
      </h2>
      {count === 0 && empty ? (
        <p className="text-sm text-muted-foreground">{empty}</p>
      ) : (
        <div className="divide-y divide-border/60 rounded-xl border border-border/60">
          {children}
        </div>
      )}
    </section>
  );
}

function AgentName({ a, align }: { a: Agent; align?: "right" }) {
  const host = hostOf(a);
  return (
    <span
      className={cn(
        "flex min-w-0 items-center gap-2",
        align === "right" && "justify-end",
      )}
    >
      <span className={cn("size-2 shrink-0 rounded-full", dot[tone(a)])} />
      <span className="truncate text-sm font-medium">{a.name}</span>
      {host && (
        <span className="flex shrink-0 items-center gap-1 rounded bg-muted px-1.5 text-[10px] text-muted-foreground">
          <Server className="size-3" /> {host}
        </span>
      )}
    </span>
  );
}

// PairRow is one pair and its four choices, each a picture of the arrow.
function PairRow({
  a,
  b,
  link,
  onSet,
}: {
  a: Agent;
  b: Agent;
  link: Link;
  onSet: (l: Link) => void;
}) {
  const opts: { v: Link; icon: typeof ArrowRight; tip: string }[] = [
    {
      v: "none",
      icon: Unlink,
      tip: "Not linked: neither can send the other a task",
    },
    { v: "ab", icon: ArrowRight, tip: `${a.name} may send tasks to ${b.name}` },
    { v: "both", icon: ArrowLeftRight, tip: "Both ways" },
    { v: "ba", icon: ArrowLeft, tip: `${b.name} may send tasks to ${a.name}` },
  ];
  return (
    <div className="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] items-center gap-4 px-4 py-2.5">
      <AgentName a={a} align="right" />
      <div
        role="radiogroup"
        aria-label={`${a.name} and ${b.name}`}
        className="flex rounded-lg border border-border/60 bg-muted/30 p-0.5"
      >
        {opts.map(({ v, icon: Icon, tip }) => {
          const on = link === v;
          return (
            <Tooltip key={v}>
              <TooltipTrigger
                render={
                  <button
                    role="radio"
                    aria-checked={on}
                    aria-label={tip}
                    onClick={() => onSet(v)}
                    className={cn(
                      "flex h-7 w-10 items-center justify-center rounded-md transition-colors",
                      on
                        ? v === "none"
                          ? "bg-background text-foreground shadow-sm"
                          : "bg-emerald-500/20 text-emerald-300 shadow-sm ring-1 ring-emerald-500/40"
                        : "text-muted-foreground hover:bg-background/60 hover:text-foreground",
                    )}
                  />
                }
              >
                <Icon className="size-4" />
              </TooltipTrigger>
              <TooltipContent>{tip}</TooltipContent>
            </Tooltip>
          );
        })}
      </div>
      <AgentName a={b} />
    </div>
  );
}
