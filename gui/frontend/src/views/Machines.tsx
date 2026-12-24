// Machines: this computer and the others agents run on, linked over ssh.
// Add one, see whether it's linked, update its agentyard, open its
// isolation and login, or remove it.
import { useEffect, useState } from "react";
import { ChevronDown, Trash2, TriangleAlert } from "lucide-react";
import { AddMachineIcon, AddProjectIcon, IsolationIcon, MachineIcon, ThisComputerIcon, UpdateIcon } from "@/components/icons";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { ScrollArea } from "@/components/ui/scroll-area";
import { cn } from "@/lib/utils";
import { Svc, errText, type Host, type Machine } from "@/lib/api";
import { set, show, useStore } from "@/lib/store";
import { confirmAction } from "@/components/Confirm";
import { ErrorBox } from "@/components/fields";
import { AdminSteps, adminSteps, sandboxLabel } from "@/components/setup";
import { TopNav } from "@/components/TopNav";
import { MacPermissions } from "@/components/MacPermissions";
import { outdatedText } from "@/components/AppSidebar";
import machinesArt from "@/assets/illustrations/machines.webp";

export function Machines() {
  const [hosts, setHosts] = useState<Host[] | null>(null);
  const [err, setErr] = useState("");
  const [nonce, setNonce] = useState(0);
  const dialog = useStore((s) => s.machineAdd != null);
  const meshFile = useStore((s) => s.snap?.mesh_file ?? "mesh.yaml");
  useEffect(() => {
    if (dialog) return; // again when it closes
    let live = true;
    Svc.Hosts()
      .then((h) => live && (setHosts(h ?? []), setErr("")))
      .catch((e) => live && setErr(errText(e)));
    return () => {
      live = false;
    };
  }, [nonce, dialog]);

  const remove = (h: Host) => {
    const there = h.agents ?? [];
    confirmAction({
      title: `Remove ${h.name}?`,
      body:
        `This computer stops linking to ${h.name}, and ${meshFile} forgets it` +
        (there.length ? `, with ${there.join(", ")} and their peers entries` : "") +
        `. Nothing changes on ${h.name}: its agentyard, agents and files stay there. Add it again any time.`,
      action: "Remove",
      danger: true,
      run: async () => {
        try {
          await Svc.RemoveHost(h.name);
        } catch (e) {
          toast.error(`Couldn't remove ${h.name}`, { description: errText(e) });
        }
        setNonce((n) => n + 1);
      },
    });
  };

  return (
    <div className="flex h-full flex-col">
      <header data-view-header className="flex h-11 shrink-0 items-center gap-2 border-b border-border/60 px-4 [--wails-draggable:drag]">
        <h1 className="text-sm font-medium">Machines</h1>
        <span className="text-xs text-muted-foreground">where agents run: this computer, and others over ssh</span>
        <div className="ml-auto flex gap-1 [--wails-draggable:no-drag]">
          <Button size="xs" onClick={() => set({ machineAdd: {} })}>
            <AddMachineIcon /> Add a machine
          </Button>
        </div>
        <TopNav className="ml-1 border-l border-border/60 pl-2" />
      </header>
      <ScrollArea className="min-h-0 flex-1">
        <div className="mx-auto flex min-h-full max-w-3xl flex-col space-y-3 p-6">
          <ErrorBox text={err} />
          <ThisComputer />
          {hosts?.map((h) => <HostCard key={h.name} h={h} onRemove={() => remove(h)} />)}
          {hosts?.length === 0 && (
            <div className="flex flex-1 items-center">
              <Empty className="border border-dashed">
                <EmptyHeader>
                  <EmptyMedia>
                    <img src={machinesArt} alt="" width={224} height={112} className="illustration" />
                  </EmptyMedia>
                  <EmptyTitle>No other machines yet</EmptyTitle>
                  <EmptyDescription>
                    Add a dev box, a cloud VM or a server you can ssh to. agentyard sets it up as your user there, with no root, and agents on either machine can then work with each other.
                  </EmptyDescription>
                </EmptyHeader>
                <EmptyContent>
                  <Button size="sm" onClick={() => set({ machineAdd: {} })}>
                    <AddMachineIcon /> Add a machine
                  </Button>
                </EmptyContent>
              </Empty>
            </div>
          )}
        </div>
      </ScrollArea>
    </div>
  );
}

function ThisComputer() {
  const [m, setM] = useState<Machine | null>(null);
  const [nonce, setNonce] = useState(0);
  const self = useStore((s) => s.snap?.links?.find((l) => l.self)?.self);
  const n = useStore((s) => (s.snap?.agents ?? []).filter((a) => !a.host && a.kind === "project").length);
  const o = useStore((s) => (s.snap?.agents ?? []).filter((a) => !a.host && a.kind === "orchestrator").length);
  useEffect(() => {
    Svc.Machine("")
      .then(setM)
      .catch(() => setM(null));
  }, [nonce]);
  return (
    <Card icon={ThisComputerIcon} title="This computer" sub={self ? `known to others as ${self}` : undefined} tone="ok" status="here">
      <Facts>
        {m && <Fact k="Platform">{m.platform}</Fact>}
        {m && <Fact k="Isolation">{sandboxLabel(m, m.default)}</Fact>}
        <Fact k="Agents">
          {n + o === 0 ? "none yet" : [n && `${n} project${n === 1 ? "" : "s"}`, o && `${o} orchestrator${o === 1 ? "" : "s"}`].filter(Boolean).join(", ")}
        </Fact>
        {m && <SetupFact m={m} onChecked={() => setNonce((n) => n + 1)} />}
        <MacPermissions />
      </Facts>
    </Card>
  );
}

function HostCard({ h, onRemove }: { h: Host; onRemove: () => void }) {
  const link = useStore((s) => s.snap?.links?.find((l) => l.host === h.name));
  const remote = useStore((s) => (s.snap?.agents ?? []).filter((a) => a.host === h.name));
  const daemon = useStore((s) => !!s.snap?.daemon);
  const mine = useStore((s) => s.info?.version ?? "");
  const outdated = !!(link?.up && link.outdated);
  // What it offers (platform, isolation, admin steps), once it's linked.
  const [m, setM] = useState<Machine | null>(null);
  const up = !!link?.up;
  useEffect(() => {
    if (!up) return;
    let live = true;
    Svc.Machine(h.name)
      .then((r) => live && setM(r))
      .catch(() => live && setM(null));
    return () => {
      live = false;
    };
  }, [h.name, up, link?.version]);
  const update = () => set({ machineAdd: { name: h.name, target: h.target, sshArgs: h.ssh_args ?? [], update: true } });
  let tone: "ok" | "bad" | "idle" = "idle";
  let status = "not linked: the daemon isn't running";
  if (daemon && link) {
    if (link.up) {
      tone = "ok";
      status = `linked${link.rtt_ms ? ` · ${Math.round(link.rtt_ms)} ms` : ""}${link.since ? ` · since ${since(link.since)}` : ""}`;
    } else {
      tone = "bad";
      status = link.dials ? `not linked${link.since ? ` since ${since(link.since)}` : ""}` : "waits for it to link in";
    }
  } else if (daemon) status = "linking…";
  const agents = [...new Set([...remote.map((a) => a.address), ...(h.agents ?? [])])];

  return (
    <Card icon={MachineIcon} title={h.name} sub={h.target || "links in by itself"} tone={tone} status={status}>
      {link && !link.up && link.last_error && <p className="mb-2 text-xs break-words text-red-700 select-text dark:text-red-300">{link.last_error}</p>}
      {outdated && (
        <div className="mb-3 flex items-start gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-900 dark:text-amber-100">
          <TriangleAlert className="mt-px size-3.5 shrink-0 text-amber-600 dark:text-amber-500" />
          <span className="min-w-0 flex-1">
            {outdatedText(link!, mine)}. Something new here may not work there until it's updated
            {h.target ? ": Update copies this app's build and restarts its daemon; its agents keep running." : ` (it links in by itself: install this build on ${h.name}).`}
          </span>
        </div>
      )}
      <Facts>
        {m && <Fact k="Platform">{m.platform}</Fact>}
        {m && <Fact k="Isolation">{sandboxLabel(m, m.default)}</Fact>}
        <Fact k="Agents">
          {agents.length ? (
            <span className="flex flex-wrap gap-1">
              {agents.map((a) => (
                <button key={a} className="rounded-md bg-muted px-1.5 py-0.5 font-mono text-xs hover:bg-muted/70" onClick={() => remote.some((r) => r.address === a) && show({ kind: "agent", agent: a })}>
                  {a}
                </button>
              ))}
            </span>
          ) : (
            <span className="text-muted-foreground">none listed here yet</span>
          )}
        </Fact>
        {link?.up && (
          <Fact k="agentyard">
            <span className={cn("font-mono text-xs", outdated && "text-amber-700 dark:text-amber-300")}>
              {[link.version || "older than build stamps", !m && link.platform].filter(Boolean).join(" · ")}
            </span>
          </Fact>
        )}
        <Fact k="Login">{h.forward_login ? "short-lived tokens from this computer" : "its own (or none yet: open its isolation and login)"}</Fact>
        {m && <SetupFact m={m} />}
        {(link?.outbox ?? 0) > 0 && <Fact k="Waiting">{link!.outbox} message(s) to deliver when it's linked</Fact>}
      </Facts>
      <div className="mt-3 flex flex-wrap gap-1.5">
        {h.target && (
          <Button size="xs" variant="outline" disabled={!link?.up} title={link?.up ? undefined : `${h.name} isn't linked`} onClick={() => set({ addOpen: true, addHost: h.name })}>
            <AddProjectIcon /> Add a project
          </Button>
        )}
        <Button size="xs" variant="outline" onClick={() => set({ hostFor: h.name })}>
          <IsolationIcon /> Isolation and login
        </Button>
        {h.target && (
          <Button size="xs" variant={outdated ? "default" : "ghost"} onClick={update} title="Copy this build of agentyard there again and re-run its setup">
            <UpdateIcon /> Update
          </Button>
        )}
        <Button size="xs" variant="ghost" className="ml-auto text-red-700 dark:text-red-300" onClick={onRemove}>
          <Trash2 /> Remove
        </Button>
      </div>
    </Card>
  );
}

function Card(p: { icon: typeof MachineIcon; title: string; sub?: string; tone: "ok" | "bad" | "idle"; status: string; children: React.ReactNode }) {
  const Icon = p.icon;
  return (
    <section className="rounded-lg border border-border/60 bg-card/50 p-4">
      <div className="mb-3 flex items-center gap-2.5">
        <Icon className="size-4 text-muted-foreground" />
        <div className="min-w-0">
          <h2 className="text-sm font-medium">{p.title}</h2>
          {p.sub && <p className="truncate font-mono text-xs text-muted-foreground">{p.sub}</p>}
        </div>
        <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground">
          <span className={cn("size-2 rounded-full", p.tone === "ok" ? "bg-emerald-500" : p.tone === "bad" ? "bg-red-500" : "bg-zinc-500")} />
          {p.status}
        </span>
      </div>
      {p.children}
    </section>
  );
}

// SetupFact: the admin step that would give a machine stronger isolation,
// in one line, with the commands on hover.
function SetupFact({ m, onChecked }: { m: Machine; onChecked?: () => void }) {
  const steps = adminSteps(m);
  if (steps.length === 0) return null;
  return (
    <Fact k="Setup">
      <Popover>
        <PopoverTrigger
          openOnHover
          delay={150}
          className="inline-flex items-center gap-1.5 rounded-md text-left text-sm text-amber-700 decoration-dotted underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring dark:text-amber-300"
        >
          <TriangleAlert className="size-3.5 shrink-0 text-amber-600 dark:text-amber-500" />
          {steps[0].label} needs one admin step{steps.length > 1 ? ` (or ${steps.length - 1} other choice${steps.length > 2 ? "s" : ""})` : ""}
          <ChevronDown className="size-3 shrink-0 opacity-60" />
        </PopoverTrigger>
        <PopoverContent align="start" className="w-[34rem] max-w-[90vw] p-3 text-xs">
          <AdminSteps machine={m} onChecked={onChecked} />
        </PopoverContent>
      </Popover>
    </Fact>
  );
}

function Facts({ children }: { children: React.ReactNode }) {
  return <dl className="grid grid-cols-[6rem_1fr] gap-x-3 gap-y-1.5 text-sm">{children}</dl>;
}

function Fact({ k, children }: { k: string; children: React.ReactNode }) {
  return (
    <div className="contents">
      <dt className="text-muted-foreground">{k}</dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}

function since(iso: string) {
  const t = new Date(iso);
  const s = (Date.now() - t.getTime()) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.round(s / 60)} min`;
  if (s < 86400) return t.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  return t.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}
