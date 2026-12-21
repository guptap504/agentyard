// SidebarToggle hides and shows the sidebar (⌘B). It sits on the top bar,
// centred on its height, wherever the sidebar is: at its right edge when
// shown; when hidden, at the bar's start, after the window's own buttons
// if they're there, where the views' headers leave it room (index.css:
// --topbar-*, data-sidebar-hidden).
import { PanelLeft } from "lucide-react";
import { Kbd } from "@/components/ui/kbd";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useSidebar } from "@/components/ui/sidebar";
import { label } from "@/lib/keys";
import { cn } from "@/lib/utils";

export function SidebarToggle() {
  const { open, toggleSidebar } = useSidebar();
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            onClick={toggleSidebar}
            aria-label={open ? "Hide the sidebar" : "Show the sidebar"}
            aria-expanded={open}
            className={cn(
              "fixed z-30 flex size-7 items-center justify-center rounded-md text-muted-foreground transition-[left] duration-200 ease-linear hover:bg-accent/60 hover:text-foreground [--wails-draggable:no-drag]",
              "top-[calc((var(--topbar-height)-1.75rem)/2)]",
              open ? "left-[calc(var(--sidebar-width)-2.25rem)]" : "left-(--topbar-start)",
            )}
          />
        }
      >
        <PanelLeft className="size-4" />
      </TooltipTrigger>
      <TooltipContent side="bottom">
        {open ? "Hide the sidebar" : "Show the sidebar"} <Kbd className="ml-1.5">{label("toggle-sidebar")}</Kbd>
      </TooltipContent>
    </Tooltip>
  );
}
