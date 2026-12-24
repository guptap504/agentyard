import { FileCode, PenTool, X } from "lucide-react";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { label } from "@/lib/keys";
import { agent, canEdit, closePane, paneOpen, paneShown, showPane, useStore, type Pane } from "@/lib/store";
import { closeEditor } from "./EditorTab";
import CanvasView from "./CanvasView";

// PaneTabs are the agent's open panes' tabs in its header, beside its own
// tab (before the shells): its canvas, then its editor, each there once
// you open it (the ⋯ menu, ⌘K; the canvas also when the agent draws on
// it). They're there whether or not the agent runs, and for an agent on
// another machine too: the canvas is a file the daemon reads, and so are
// the project's files, there or here.
export function PaneTabs({ name }: { name: string }) {
  const a = useStore((s) => agent(name, s));
  const canvas = useStore((s) => paneOpen(name, "canvas", s));
  const editor = useStore((s) => paneOpen(name, "editor", s));
  if (!a || a.kind === "worker") return null;
  return (
    <>
      {canvas && <PaneTab name={name} pane="canvas" />}
      {editor && canEdit(a) && <PaneTab name={name} pane="editor" />}
    </>
  );
}

const about: Record<Pane, { icon: typeof PenTool; text: string; tip: (agent: string) => string }> = {
  canvas: { icon: PenTool, text: "canvas", tip: (n) => `A whiteboard you and ${n} both draw on: ask it to explain the architecture there` },
  editor: { icon: FileCode, text: "editor", tip: (n) => `${n}'s project folder: open, edit and save its files` },
};

function PaneTab({ name, pane }: { name: string; pane: Pane }) {
  const a = useStore((s) => agent(name, s));
  const on = useStore((s) => paneShown(name, s) === pane);
  const unsaved = useStore((s) => (pane === "editor" ? (s.editorDirty[name] ?? 0) : 0));
  if (!a) return null;
  const { icon: Icon, text, tip } = about[pane];
  const close = () => (pane === "editor" ? closeEditor(name) : closePane(name, pane));
  return (
    <div
      className={cn(
        "group/tab relative flex h-7 shrink-0 items-center rounded-md text-xs transition-colors",
        on ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:bg-accent/50 hover:text-foreground",
      )}
    >
      <Tooltip>
        <TooltipTrigger
          render={
            <button
              onClick={() => showPane(name, pane)}
              onAuxClick={(e) => e.button === 1 && close()}
              className="flex h-full items-center gap-1.5 pr-1 pl-2.5"
            />
          }
        >
          <Icon className="size-3.5" />
          {text}
          {unsaved > 0 && <span aria-label="unsaved changes" className="size-1.5 rounded-full bg-amber-600 dark:bg-amber-300" />}
        </TooltipTrigger>
        <TooltipContent>
          {tip(a.name)}
          {unsaved > 0 ? ` · ${unsaved === 1 ? "a file isn't" : unsaved + " files aren't"} saved` : ""}
        </TooltipContent>
      </Tooltip>
      <button
        aria-label={`Close the ${text}`}
        title={`Close (${label("close-window")}): ${pane === "canvas" ? "the drawing stays" : "asks first if a file isn't saved"}`}
        onClick={close}
        className={cn(
          "mr-1 flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:bg-foreground/15 hover:text-foreground",
          on ? "opacity-100" : "opacity-0 group-hover/tab:opacity-100",
        )}
      >
        <X className="size-3" />
      </button>
    </div>
  );
}

// CanvasPane is where the canvas shows. Excalidraw itself is in the
// canvas's frame (canvas.html), its own bundle: none of it is in the
// app's.
export function CanvasPane({ name }: { name: string }) {
  return <CanvasView key={name} name={name} />;
}
