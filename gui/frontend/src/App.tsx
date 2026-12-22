import { useEffect } from "react";
import { SidebarInset, SidebarProvider } from "@/components/ui/sidebar";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AppSidebar } from "@/components/AppSidebar";
import { AgentHeader, NotRunning, PendingChanges, useOpenWhenRunning } from "@/components/AgentView";
import { TermArea } from "@/components/TermArea";
import { CanvasPane } from "@/components/CanvasTab";
import { EditorPane } from "@/components/EditorTab";
import { Palette } from "@/components/Palette";
import { AgentSwitcher } from "@/components/AgentSwitcher";
import { Shortcuts } from "@/components/Shortcuts";
import { AddProject } from "@/components/AddProject";
import { AddOrchestrator } from "@/components/AddOrchestrator";
import { HostSheet } from "./components/HostSheet";
import { AgentSettings } from "@/components/AgentSettings";
import { ConfirmHost } from "@/components/Confirm";
import { StopAgentyard } from "@/components/StopAgentyard";
import { Boundary } from "@/components/Boundary";
import { useMenu, useNotifications, useShortcuts } from "@/components/Notify";
import { Home } from "@/views/Home";
import { Messages } from "@/views/Messages";
import { Activity } from "@/views/Activity";
import { Peers } from "@/views/Peers";
import { Machines } from "@/views/Machines";
import { AddMachine } from "@/components/AddMachine";
import { agent, paneShown, setSidebar, start, useStore } from "@/lib/store";
import { SidebarToggle } from "@/components/SidebarToggle";

export default function App() {
  useEffect(start, []);
  useShortcuts();
  useNotifications();
  useMenu();
  const view = useStore((s) => s.view);
  const sidebar = useStore((s) => s.sidebar);
  const name = view.kind === "agent" ? view.agent : "";
  const a = useStore((s) => (name ? agent(name, s) : undefined));
  const hasWindow = useStore((s) => !!(name && s.active[name]));
  useOpenWhenRunning(a);
  const pane = useStore((s) => (name && a ? paneShown(name, s) : ""));
  const showTerm = view.kind === "agent" && !!a?.running && hasWindow && !pane;

  return (
    <TooltipProvider delay={400}>
      <SidebarProvider className="h-svh" open={sidebar} onOpenChange={setSidebar}>
        <SidebarToggle />
        <Boundary name="sidebar">
          <AppSidebar />
        </Boundary>
        <SidebarInset className="flex min-w-0 flex-col overflow-hidden" data-sidebar-hidden={sidebar ? undefined : ""}>
          {view.kind === "agent" && a && (
            <Boundary name="header">
              <AgentHeader name={name} />
              <PendingChanges name={name} />
            </Boundary>
          )}
          <div className="relative min-h-0 flex-1">
            <TermArea visible={showTerm} />
            <Boundary name={view.kind === "agent" ? "agent view" : view.kind + " view"} key={view.kind}>
              {view.kind === "agent" && a && pane === "canvas" && <CanvasPane name={name} />}
              {view.kind === "agent" && a && pane === "editor" && <EditorPane name={name} />}
              {view.kind === "agent" && a && !showTerm && !pane && <NotRunning name={name} />}
              {view.kind === "agent" && !a && <Home />}
              {view.kind === "home" && <Home />}
              {view.kind === "messages" && <Messages />}
              {view.kind === "activity" && <Activity />}
              {view.kind === "peers" && <Peers />}
              {view.kind === "machines" && <Machines />}
            </Boundary>
          </div>
        </SidebarInset>
      </SidebarProvider>
      <Boundary name="palette">
        <Palette />
      </Boundary>
      <Boundary name="agent switcher">
        <AgentSwitcher />
      </Boundary>
      <Boundary name="shortcuts">
        <Shortcuts />
      </Boundary>
      <Boundary name="add dialog">
        <AddProject />
        <AddOrchestrator />
      </Boundary>
      <Boundary name="add a machine">
        <AddMachine />
      </Boundary>
      <Boundary name="settings">
        <AgentSettings />
        <HostSheet />
      </Boundary>
      <ConfirmHost />
      <Boundary name="stop agentyard">
        <StopAgentyard />
      </Boundary>
      <Toaster position="bottom-right" theme="dark" richColors closeButton />
    </TooltipProvider>
  );
}
