import { PenTool } from "lucide-react";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { agent, showCanvas, useStore } from "@/lib/store";
import CanvasView from "./CanvasView";

// CanvasTab is the canvas's tab in the agent's header, beside the agent's
// own tab (before the shells).
// It's there whether or not the agent runs, and for an agent on another
// machine too: the canvas is a file the daemon reads, there or here.
export function CanvasTab({ name }: { name: string }) {
  const a = useStore((s) => agent(name, s));
  const on = useStore((s) => !!s.canvas[name]);
  if (!a || a.kind === "worker") return null;
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            onClick={() => showCanvas(name)}
            className={cn(
              "flex h-7 shrink-0 items-center gap-1.5 rounded-md px-2.5 text-xs transition-colors",
              on ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:bg-accent/50 hover:text-foreground",
            )}
          />
        }
      >
        <PenTool className="size-3.5" />
        canvas
      </TooltipTrigger>
      <TooltipContent>A whiteboard you and {a.name} both draw on: ask it to explain the architecture there</TooltipContent>
    </Tooltip>
  );
}

// CanvasPane is where the canvas shows. Excalidraw itself is in the
// canvas's frame (canvas.html), its own bundle: none of it is in the
// app's.
export function CanvasPane({ name }: { name: string }) {
  return <CanvasView key={name} name={name} />;
}
