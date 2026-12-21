import { lazy, Suspense } from "react";
import { Loader2, PenTool } from "lucide-react";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { agent, set, useStore } from "@/lib/store";
import { Svc } from "@/lib/api";

// The canvas is its own chunk: Excalidraw is about as big as the rest of
// the app, and only someone who opens a canvas needs it.
const CanvasView = lazy(() => import("./CanvasView"));

// showCanvas puts the agent's canvas on screen, in place of its window.
export function showCanvas(name: string) {
  set((s) => ({ view: { kind: "agent", agent: name }, canvas: { ...s.canvas, [name]: true } }));
  Svc.Viewing(name);
}

// CanvasTab is the canvas's tab in the agent's header, after its windows.
// It's there whether or not the agent runs: the canvas is a file.
export function CanvasTab({ name }: { name: string }) {
  const a = useStore((s) => agent(name, s));
  const on = useStore((s) => !!s.canvas[name]);
  if (!a || (a.host ?? "") !== "") return null; // spike: this machine's agents only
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
      <TooltipContent>A whiteboard you and {a.name} both draw on</TooltipContent>
    </Tooltip>
  );
}

// CanvasPane is where the canvas shows, loading Excalidraw first.
export function CanvasPane({ name }: { name: string }) {
  return (
    <Suspense
      fallback={
        <div className="flex h-full items-center justify-center text-sm text-muted-foreground">
          <Loader2 className="mr-2 size-4 animate-spin" /> Opening the canvas…
        </div>
      }
    >
      <CanvasView key={name} name={name} />
    </Suspense>
  );
}
