import { useMemo, useState } from "react";
import { ArrowLeft, ArrowLeftRight, ArrowRight, Check, Plus, Search, Unlink } from "lucide-react";
import { MachineIcon, ThisComputerIcon } from "@/components/icons";
import peersArt from "@/assets/illustrations/peers.webp";
import { Button } from "@/components/ui/button";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ScrollArea } from "@/components/ui/scroll-area";
import { TopNav } from "@/components/TopNav";
import { cn } from "@/lib/utils";
import { Svc, type Agent } from "@/lib/api";
import { act } from "@/lib/act";
import { dot, groups, hostOf, tone } from "@/lib/agents";
import { agents, useStore } from "@/lib/store";

// Link is a pair's state, seen from one of them (me) toward the other: out
// (I may send it tasks), in (it may send me tasks), both or none.
type Link = "none" | "out" | "in" | "both";

const linkOf = (out: boolean, inn: boolean): Link => (out && inn ? "both" : out ? "out" : inn ? "in" : "none");

// Peers is who may send tasks to whom, one row per agent with the agents
// it's linked to: it grows with the links there are, not with every pair
// there could be.
export function Peers() {
  const list = useStore((s) => agents(s).filter((a) => a.kind !== "worker"));
  const peers = useStore((s) => s.snap?.peers ?? {});
  const [q, setQ] = useState("");
  const may = (a: string, b: string) => (peers[a] ?? []).includes(b);
  const byAddr = useMemo(() => new Map(list.map((a) => [a.address, a])), [list]);

  // links is each agent's peers, in either direction, linked both ways first.
  const links = useMemo(() => {
    const out = new Map<string, { peer: Agent; link: Link }[]>();
    for (const a of list) {
      const mine: { peer: Agent; link: Link }[] = [];
      for (const b of list) {
        if (b.address === a.address) continue;
        const l = linkOf(may(a.address, b.address), may(b.address, a.address));
        if (l !== "none") mine.push({ peer: b, link: l });
      }
      const rank: Record<Link, number> = { both: 0, out: 1, in: 2, none: 3 };
      mine.sort((x, y) => rank[x.link] - rank[y.link] || x.peer.address.localeCompare(y.peer.address));
      out.set(a.address, mine);
    }
    return out;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [list, peers]);

  const pairs = useMemo(() => {
    let n = 0;
    for (const v of links.values()) n += v.length;
    return n / 2;
  }, [links]);

  // set moves the pair (a, b) from what it is to want: one call for each
  // direction that changes.
  const set = (a: string, b: string, from: Link, want: Link) => {
    if (from === want) return;
    const has = (l: Link) => ({ out: l === "out" || l === "both", in: l === "in" || l === "both" });
    const h0 = has(from),
      h1 = has(want);
    const steps: (() => Promise<unknown>)[] = [];
    if (h0.out !== h1.out) steps.push(() => (h1.out ? Svc.Peer(a, b, true) : Svc.Unpeer(a, b, true)));
    if (h0.in !== h1.in) steps.push(() => (h1.in ? Svc.Peer(b, a, true) : Svc.Unpeer(b, a, true)));
    const [na, nb] = [byAddr.get(a)?.name ?? a, byAddr.get(b)?.name ?? b];
    const say: Record<Link, string> = {
      none: `${na} and ${nb} can't message each other`,
      out: `${na} may send tasks to ${nb}`,
      in: `${nb} may send tasks to ${na}`,
      both: `${na} and ${nb} may message each other`,
    };
    act(
      say[want],
      async () => {
        for (const s of steps) await s();
      },
      () => say[want],
    );
  };

  const f = q.trim().toLowerCase();
  const shown = f ? list.filter((a) => a.address.toLowerCase().includes(f) || (links.get(a.address) ?? []).some((l) => l.peer.address.toLowerCase().includes(f))) : list;
  const sections = groups(shown);
  const hosts = groups(list).length;

  return (
    <div className="flex h-full flex-col">
      <header data-view-header className="flex h-11 shrink-0 items-center gap-2 border-b border-border/60 px-4 [--wails-draggable:drag]">
        <h1 className="text-sm font-medium">Peers</h1>
        <span className="text-xs text-muted-foreground">who may send tasks to whom</span>
        <TopNav className="ml-auto" />
      </header>
      <ScrollArea className="min-h-0 flex-1">
        {list.length < 2 ? (
          <div className="flex min-h-full flex-col">
            <Empty>
              <EmptyHeader>
                <EmptyMedia>
                  <img src={peersArt} alt="" width={224} height={112} className="illustration" />
                </EmptyMedia>
                <EmptyTitle>Peers need two agents</EmptyTitle>
                <EmptyDescription>Add another project; then choose here which agents may ask which for help.</EmptyDescription>
              </EmptyHeader>
            </Empty>
          </div>
        ) : (
          <div className="mx-auto max-w-3xl space-y-6 p-6">
            <div className="flex items-start gap-4">
              <div className="flex-1 space-y-1">
                <p className="text-sm text-muted-foreground">
                  An agent can send tasks only to the agents it's linked to. Link two with <span className="text-foreground">+ Link</span>; click a link to change its direction or remove it. It's
                  written to mesh.yaml and applies at once.
                </p>
                <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                  <span>
                    {pairs} {pairs === 1 ? "link" : "links"} among {list.length} agents
                  </span>
                  <Legend icon={ArrowLeftRight} text="both ways" />
                  <Legend icon={ArrowRight} text="sends to" />
                  <Legend icon={ArrowLeft} text="takes tasks from" />
                </p>
              </div>
              {list.length > 6 || q ? (
                <div className="relative w-52 shrink-0">
                  <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Filter agents" className="h-8 pl-8 text-sm" />
                </div>
              ) : null}
            </div>

            {sections.length === 0 && <p className="text-sm text-muted-foreground">No agent matches “{q}”.</p>}
            {sections.map((g) => (
              <section key={g.host} className="space-y-2">
                {hosts > 1 && (
                  <h2 className="flex items-center gap-1.5 text-xs font-medium tracking-wide text-muted-foreground uppercase">
                    {g.host ? <MachineIcon className="size-3.5" /> : <ThisComputerIcon className="size-3.5" />}
                    {g.host || "This computer"}
                  </h2>
                )}
                <div className="divide-y divide-border/60 rounded-xl border border-border/60">
                  {g.agents.map((a) => (
                    <AgentRow
                      key={a.address}
                      a={a}
                      links={links.get(a.address) ?? []}
                      others={list.filter((b) => b.address !== a.address && !(links.get(a.address) ?? []).some((l) => l.peer.address === b.address))}
                      onSet={(b, from, want) => set(a.address, b, from, want)}
                    />
                  ))}
                </div>
              </section>
            ))}
          </div>
        )}
      </ScrollArea>
    </div>
  );
}

function Legend({ icon: Icon, text }: { icon: typeof ArrowRight; text: string }) {
  return (
    <span className="flex items-center gap-1">
      <Icon className="size-3" /> {text}
    </span>
  );
}

// AgentRow is one agent, its links, and + Link for more.
function AgentRow({ a, links, others, onSet }: { a: Agent; links: { peer: Agent; link: Link }[]; others: Agent[]; onSet: (b: string, from: Link, want: Link) => void }) {
  return (
    <div className="grid grid-cols-[minmax(0,11rem)_minmax(0,1fr)] items-start gap-4 px-4 py-2.5">
      <span className="flex min-w-0 items-center gap-2 pt-1">
        <span className={cn("size-2 shrink-0 rounded-full", dot[tone(a)])} />
        <span className="truncate text-sm font-medium" title={a.address}>
          {a.name}
        </span>
      </span>
      <div className="flex flex-wrap items-center gap-1.5">
        {links.length === 0 && <span className="pr-1 text-xs text-muted-foreground">No peers</span>}
        {links.map((l) => (
          <LinkChip key={l.peer.address} me={a} {...l} onSet={(w) => onSet(l.peer.address, l.link, w)} />
        ))}
        <AddLink me={a} others={others} onAdd={(b) => onSet(b, "none", "both")} />
      </div>
    </div>
  );
}

const glyph: Record<Exclude<Link, "none">, typeof ArrowRight> = { both: ArrowLeftRight, out: ArrowRight, in: ArrowLeft };

// Peer names an agent the way a chip shows it: its name, and its machine
// when that isn't this computer.
function Peer({ a }: { a: Agent }) {
  const host = hostOf(a);
  return (
    <>
      <span className="truncate">{a.name}</span>
      {host && <span className="text-[10px] text-muted-foreground">@{host}</span>}
    </>
  );
}

// LinkChip is one link: its direction and the peer; click it to change it.
function LinkChip({ me, peer, link, onSet }: { me: Agent; peer: Agent; link: Link; onSet: (l: Link) => void }) {
  const [open, setOpen] = useState(false);
  if (link === "none") return null;
  const Icon = glyph[link];
  let opts: { v: Link; icon: typeof ArrowRight; label: string }[] = [
    { v: "both", icon: ArrowLeftRight, label: "Both ways" },
    { v: "out", icon: ArrowRight, label: `Only ${me.name} sends ${peer.name} tasks` },
    { v: "in", icon: ArrowLeft, label: `Only ${peer.name} sends ${me.name} tasks` },
  ];
  // An orchestrator takes tasks only from you: its links go one way, from it.
  const orch = me.kind === "orchestrator" ? me : peer.kind === "orchestrator" ? peer : null;
  if (orch) {
    const proj = orch === me ? peer : me;
    opts = [{ v: orch === me ? "out" : "in", icon: orch === me ? ArrowRight : ArrowLeft, label: `${orch.name} coordinates ${proj.name}: sends it tasks, may start and stop it` }];
  }
  const tip = link === "both" ? `${me.name} and ${peer.name} may send each other tasks` : link === "out" ? `${me.name} may send ${peer.name} tasks` : `${peer.name} may send ${me.name} tasks`;
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <button
            title={tip}
            className={cn(
              "flex h-7 max-w-56 items-center gap-1.5 rounded-md border px-2 text-xs transition-colors",
              link === "both" ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-800 dark:text-emerald-200 hover:bg-emerald-500/20" : "border-border bg-muted/40 text-foreground hover:bg-muted",
            )}
          />
        }
      >
        <Icon className="size-3.5 shrink-0" />
        <Peer a={peer} />
      </PopoverTrigger>
      <PopoverContent align="start" className="w-72 gap-1 p-1">
        <p className="px-2 pt-1.5 pb-1 text-xs text-muted-foreground">
          {me.name} and {peer.name}
        </p>
        {opts.map((o) => (
          <button
            key={o.v}
            onClick={() => {
              setOpen(false);
              onSet(o.v);
            }}
            className="flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm hover:bg-accent"
          >
            <o.icon className="size-4 shrink-0 text-muted-foreground" />
            <span className="flex-1">{o.label}</span>
            {link === o.v && <Check className="size-4 text-emerald-700 dark:text-emerald-400" />}
          </button>
        ))}
        <div className="my-1 h-px bg-border" />
        <button
          onClick={() => {
            setOpen(false);
            onSet("none");
          }}
          className="flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm text-red-700 dark:text-red-300 hover:bg-red-500/10"
        >
          <Unlink className="size-4 shrink-0" /> Unlink
        </button>
      </PopoverContent>
    </Popover>
  );
}

// AddLink links me with another agent, both ways (a chip changes that). The
// list stays open, to add several in a row.
function AddLink({ me, others, onAdd }: { me: Agent; others: Agent[]; onAdd: (b: string) => void }) {
  const [open, setOpen] = useState(false);
  if (others.length === 0) return null;
  const by = groups(others);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger render={<Button size="xs" variant="ghost" className="h-7 text-muted-foreground" aria-label={`Link ${me.name} with another agent`} />}>
        <Plus /> Link
      </PopoverTrigger>
      <PopoverContent align="start" className="w-72 p-0">
        <Command>
          <CommandInput placeholder={`Link ${me.name} with…`} />
          <CommandList>
            <CommandEmpty>No agent matches.</CommandEmpty>
            {by.map((g) => (
              <CommandGroup key={g.host} heading={by.length > 1 ? g.host || "This computer" : undefined}>
                {g.agents.map((b) => (
                  <CommandItem key={b.address} value={b.address} onSelect={() => onAdd(b.address)}>
                    <span className={cn("size-2 shrink-0 rounded-full", dot[tone(b)])} />
                    <Peer a={b} />
                  </CommandItem>
                ))}
              </CommandGroup>
            ))}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}
