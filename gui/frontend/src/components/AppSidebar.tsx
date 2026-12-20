import { Plus, Settings2, TriangleAlert } from "lucide-react";
import { AddMachineIcon, AddProjectIcon, LeadIcon, MachineIcon, ThisComputerIcon } from "@/components/icons";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupAction,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import { dot, groups, inboxCount, status, tone, toneText } from "@/lib/agents";
import { attention, agents, set, show, useStore } from "@/lib/store";
import { label } from "@/lib/keys";
import { isMac, type Agent } from "@/lib/api";
import { AgentMenu } from "./AgentMenu";
import { DaemonStatus } from "./DaemonStatus";

// outdatedText says how a host's agentyard differs from this app's (mine:
// its version stamp): older, newer, or another build. One with no stamp
// predates them, so it's older.
export function outdatedText(l: { host: string; version?: string }, mine = "") {
  const c = l.version ? compareVersions(l.version, mine) : -1;
  if (c < 0) return `${l.host} runs an older agentyard${l.version ? ` (${l.version})` : ""} than this app`;
  if (c > 0) return `${l.host} runs a newer agentyard (${l.version}) than this app`;
  return `${l.host} runs another build of agentyard than this app`;
}

// compareVersions orders two version stamps: releases (v0.10.0) by their
// numbers, development builds (20261220-dev) by their dates. 0: they
// can't be ordered (a release and a development build, or the same).
export function compareVersions(a: string, b: string): number {
  const rel = (v: string) => /^v?(\d+)\.(\d+)\.(\d+)$/.exec(v)?.slice(1).map(Number);
  const ra = rel(a);
  const rb = rel(b);
  if (ra && rb) {
    for (let i = 0; i < 3; i++) if (ra[i] !== rb[i]) return ra[i] < rb[i] ? -1 : 1;
    return 0;
  }
  const dev = (v: string) => /^(\d{8})-dev$/.exec(v)?.[1];
  const da = dev(a);
  const db = dev(b);
  if (da && db && da !== db) return da < db ? -1 : 1;
  return 0;
}

export function AppSidebar() {
  const list = useStore((s) => agents(s));
  const view = useStore((s) => s.view);
  const need = list.filter((a) => a.attention !== "").length;
  const links = useStore((s) => s.snap?.links ?? []);
  // Why this computer runs no agents (a Windows PC), if it doesn't.
  const noAgentsHere = useStore((s) => s.snap?.no_agents_here ?? "");
  const mine = useStore((s) => s.info?.version ?? "");
  const gs = groups(list);
  // This computer always comes first, and linked machines with no agents
  // yet get a group too: each is where a project can be added.
  if (!gs.some((g) => g.host === "")) gs.unshift({ host: "", agents: [] });
  for (const l of links) if (l.host && !gs.some((g) => g.host === l.host)) gs.push({ host: l.host, agents: [] });

  const needs = (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            onClick={() => attention(list)}
            className="rounded-full bg-amber-400/90 px-2 py-0.5 text-xs font-medium text-black hover:bg-amber-300"
          />
        }
      >
        {need} need{need === 1 ? "s" : ""} you
      </TooltipTrigger>
      <TooltipContent>
        Go to the next agent that needs you <Kbd>{label("attention")}</Kbd>
      </TooltipContent>
    </Tooltip>
  );
  return (
    <Sidebar variant="sidebar" collapsible="offcanvas">
      {/* The title sits on the top row, centred on the toggle (SidebarToggle);
          on macOS after the window's buttons, so "needs you" gets a row
          of its own under it there. */}
      <SidebarHeader className={cn("pr-10 [--wails-draggable:drag]", isMac ? "pt-4" : "pt-3")}>
        <div className={cn("flex items-center justify-between px-2", isMac && "pl-[84px]")}>
          <button onClick={() => show({ kind: "home" })} className="h-5 text-sm font-semibold tracking-tight [--wails-draggable:no-drag]" title="Agents">
            agentyard
          </button>
          {need > 0 && !isMac && needs}
        </div>
        {need > 0 && isMac && <div className="px-2">{needs}</div>}
      </SidebarHeader>

      <SidebarContent>

        {gs.map((g) => (
          <SidebarGroup key={g.host}>
            <SidebarGroupLabel className="gap-1.5">
              {g.host === "" ? <ThisComputerIcon className="size-3.5" /> : <MachineIcon className="size-3.5" />}
              {g.host === "" ? "This computer" : g.host}
              {links.some((l) => l.host === g.host && l.outdated) && (
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <button
                        aria-label={`${g.host} runs another agentyard`}
                        className="text-amber-500 hover:text-amber-400"
                        onClick={() => show({ kind: "machines" })}
                      />
                    }
                  >
                    <TriangleAlert className="size-3.5" />
                  </TooltipTrigger>
                  <TooltipContent>{outdatedText(links.find((l) => l.host === g.host)!, mine)}: Machines → Update</TooltipContent>
                </Tooltip>
              )}
            </SidebarGroupLabel>
            {g.host === "" && noAgentsHere ? null : g.host === "" ? (
              <>
                <SidebarGroupAction title="Add an orchestrator: an agent that coordinates and manages your projects" className="right-9" onClick={() => set({ orchOpen: true })}>
                  <LeadIcon />
                </SidebarGroupAction>
                <SidebarGroupAction title={`Add a project (${label("add-project")})`} onClick={() => set({ addOpen: true, addHost: "" })}>
                  <Plus />
                </SidebarGroupAction>
              </>
            ) : (
              <>
                <SidebarGroupAction title={`${g.host}: isolation and login`} className="right-9" onClick={() => set({ hostFor: g.host })}>
                  <Settings2 />
                </SidebarGroupAction>
                <SidebarGroupAction title={`Add a project on ${g.host}`} onClick={() => set({ addOpen: true, addHost: g.host })}>
                  <Plus />
                </SidebarGroupAction>
              </>
            )}
            <SidebarGroupContent>
              <SidebarMenu>
                {g.agents.map((a) => (
                  <AgentItem key={a.address} a={a} active={view.kind === "agent" && view.agent === a.address} />
                ))}
                {g.agents.length === 0 && g.host === "" && noAgentsHere && (
                  <p className="px-2 py-1 text-xs text-muted-foreground" title={noAgentsHere}>
                    Agents don't run on this computer yet. Add a machine below: its agents show here, and you work with them from this app.
                  </p>
                )}
                {g.agents.length === 0 && !(g.host === "" && noAgentsHere) && (
                  <SidebarMenuItem>
                    <SidebarMenuButton
                      onClick={() => set({ addOpen: true, addHost: g.host })}
                      className="text-muted-foreground"
                      title={g.host ? `Add a project folder on ${g.host}: its agent runs there` : "Add a project folder: its agent runs here"}
                    >
                      <AddProjectIcon /> Add a project…
                    </SidebarMenuButton>
                  </SidebarMenuItem>
                )}
              </SidebarMenu>
            </SidebarGroupContent>
          </SidebarGroup>
        ))}

        <SidebarGroup className="mt-auto">
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton onClick={() => set({ machineAdd: {} })} className="text-muted-foreground" title="Set up another machine over ssh, as you there (no root)">
                <AddMachineIcon /> Add a machine…
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
        </SidebarGroup>
      </SidebarContent>

      <SidebarFooter>
        <DaemonStatus />
      </SidebarFooter>
    </Sidebar>
  );
}

function AgentItem({ a, active }: { a: Agent; active: boolean }) {
  const t = tone(a);
  const n = inboxCount(a);
  const waiting = !!a.inbox && a.inbox.awaiting_accept + a.inbox.awaiting_approval > 0;
  return (
    <SidebarMenuItem>
      <AgentMenu agent={a}>
        <SidebarMenuButton
          isActive={active}
          onClick={() => show({ kind: "agent", agent: a.address })}
          className="h-9"
          title={a.attention || a.path || a.address}
        >
          <span className={cn("size-2 shrink-0 rounded-full", dot[t])} />
          <span className="truncate">{a.name}</span>
          {a.unseen && <span className="size-1.5 shrink-0 rounded-full bg-violet-400" title="Finished since you last looked" />}
          {n > 0 && (
            <span
              className={cn(
                "ml-auto shrink-0 rounded-full px-1.5 text-[10px] font-medium tabular-nums",
                waiting ? "bg-amber-400/90 text-black" : "bg-muted text-muted-foreground",
              )}
              title={`${n} message(s) waiting`}
            >
              {n}
            </span>
          )}
          <span className={cn("shrink-0 text-[11px]", n > 0 ? "" : "ml-auto", toneText[t])}>{status(a)}</span>
        </SidebarMenuButton>
      </AgentMenu>
    </SidebarMenuItem>
  );
}
