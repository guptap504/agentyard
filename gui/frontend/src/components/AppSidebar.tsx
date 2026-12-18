import { Activity, Inbox, Monitor, Network, Plus, Server, Settings2 } from "lucide-react";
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
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import { dot, groups, inboxCount, status, tone, toneText } from "@/lib/agents";
import { attention, agents, set, show, useStore } from "@/lib/store";
import { label } from "@/lib/keys";
import type { Agent } from "@/lib/api";
import { AgentMenu } from "./AgentMenu";
import { DaemonStatus } from "./DaemonStatus";

export function AppSidebar() {
  const list = useStore((s) => agents(s));
  const view = useStore((s) => s.view);
  const tasks = useStore((s) => s.snap?.tasks ?? []);
  const need = list.filter((a) => a.attention !== "").length;
  const held = tasks.filter((t) => t.held).length;
  const links = useStore((s) => s.snap?.links ?? []);
  const gs = groups(list);
  // Linked machines with no agents yet get a group too, for their sheet.
  for (const l of links) if (l.host && !gs.some((g) => g.host === l.host)) gs.push({ host: l.host, agents: [] });

  return (
    <Sidebar variant="sidebar" collapsible="offcanvas">
      <SidebarHeader className="pt-10">
        <div className="flex items-center justify-between px-2">
          <span className="text-sm font-semibold tracking-tight">smolmesh</span>
          {need > 0 && (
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
          )}
        </div>
      </SidebarHeader>

      <SidebarContent>
        <SidebarGroup>
          <SidebarGroupContent>
            <SidebarMenu>
              <NavItem icon={<Inbox />} text="Messages" active={view.kind === "messages"} onClick={() => show({ kind: "messages" })} badge={held || undefined} />
              <NavItem icon={<Activity />} text="Activity" active={view.kind === "activity"} onClick={() => show({ kind: "activity" })} />
              <NavItem icon={<Network />} text="Peers" active={view.kind === "peers"} onClick={() => show({ kind: "peers" })} />
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>

        {gs.length === 0 && (
          <SidebarGroup>
            <SidebarGroupLabel>Agents</SidebarGroupLabel>
            <SidebarGroupAction title="Add a project" onClick={() => set({ addOpen: true })}>
              <Plus />
            </SidebarGroupAction>
            <p className="px-2 text-xs text-muted-foreground">No projects yet. Add a project folder to get its agent.</p>
          </SidebarGroup>
        )}

        {gs.map((g) => (
          <SidebarGroup key={g.host}>
            <SidebarGroupLabel className="gap-1.5">
              {g.host === "" ? <Monitor className="size-3.5" /> : <Server className="size-3.5" />}
              {g.host === "" ? "This computer" : g.host}
            </SidebarGroupLabel>
            {g.host === "" ? (
              <SidebarGroupAction title={`Add a project (${label("add-project")})`} onClick={() => set({ addOpen: true })}>
                <Plus />
              </SidebarGroupAction>
            ) : (
              <SidebarGroupAction title={`${g.host}: isolation and login`} onClick={() => set({ hostFor: g.host })}>
                <Settings2 />
              </SidebarGroupAction>
            )}
            <SidebarGroupContent>
              <SidebarMenu>
                {g.agents.map((a) => (
                  <AgentItem key={a.address} a={a} active={view.kind === "agent" && view.agent === a.address} />
                ))}
              </SidebarMenu>
            </SidebarGroupContent>
          </SidebarGroup>
        ))}
      </SidebarContent>

      <SidebarFooter>
        <DaemonStatus />
      </SidebarFooter>
    </Sidebar>
  );
}

function NavItem(p: { icon: React.ReactNode; text: string; active: boolean; onClick: () => void; badge?: number }) {
  return (
    <SidebarMenuItem>
      <SidebarMenuButton isActive={p.active} onClick={p.onClick}>
        {p.icon}
        <span>{p.text}</span>
      </SidebarMenuButton>
      {p.badge ? <SidebarMenuBadge className="bg-amber-400/90 text-black">{p.badge}</SidebarMenuBadge> : null}
    </SidebarMenuItem>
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
