import { Suspense, lazy } from "react";
import { Loader2 } from "lucide-react";
import { closePane } from "@/lib/store";
import { confirmAction } from "./Confirm";

// The editor tab: CodeMirror on the project's folder, through the daemon
// (Svc.File*), so an agent on another machine's project opens the same way.
// CodeMirror and its languages are their own chunks (editor/), loaded
// when an editor is first shown: none of it is in the app's bundle.
const Editor = lazy(() => import("@/editor/Editor"));

// EditorHooks are what the loaded editor lets the rest of the app do: the
// menus' and keys' close and find. Before it loads, nothing is open.
export interface EditorHooks {
  dirty(agent: string): string[]; // the paths with unsaved changes
  closeFile(agent: string): boolean; // close the file on screen (asking if it isn't saved); false: none was
  find(agent: string): void;
  drop(agent: string): void; // forget the open files, unsaved changes too
}

let hooks: EditorHooks | null = null;

export function setEditorHooks(h: EditorHooks) {
  hooks = h;
}

// editorCloseFile is ⌘W in the editor: its file on screen, else the tab.
export function editorCloseFile(agent: string) {
  if (!hooks?.closeFile(agent)) closeEditor(agent);
}

export function editorFind(agent: string) {
  hooks?.find(agent);
}

// closeEditor closes the editor's tab, asking first if a file has
// changes that aren't saved: closing forgets them.
export function closeEditor(agent: string) {
  const dirty = hooks?.dirty(agent) ?? [];
  const go = () => {
    hooks?.drop(agent);
    closePane(agent, "editor");
  };
  if (!dirty.length) return go();
  confirmAction({
    title: dirty.length === 1 ? `Close the editor without saving ${dirty[0]}?` : `Close the editor without saving ${dirty.length} files?`,
    body: `Your changes to ${dirty.join(", ")} aren't saved, and closing the editor forgets them.`,
    action: "Discard and close",
    danger: true,
    run: go,
  });
}

export function EditorPane({ name }: { name: string }) {
  return (
    <Suspense
      fallback={
        <div className="flex h-full items-center justify-center gap-2 text-sm text-muted-foreground">
          <Loader2 className="size-4 animate-spin" /> Loading the editor…
        </div>
      }
    >
      <Editor key={name} agent={name} />
    </Suspense>
  );
}
