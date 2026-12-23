import { useEffect, useState } from "react";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Kbd } from "@/components/ui/kbd";
import { shortcuts } from "@/lib/keys";
import { set, useStore } from "@/lib/store";
import { focusTerminal } from "./TermArea";

// Shortcuts is ⌘/: every key the app has, in one sheet.
export function Shortcuts() {
  const open = useStore((s) => s.shortcuts);
  // The editor's sections come with the editor's code (CodeMirror's
  // keymaps), loaded the first time the sheet opens.
  const [editor, setEditor] = useState<ReturnType<typeof shortcuts>>([]);
  useEffect(() => {
    if (open && !editor.length) void import("@/editor/commands").then((m) => setEditor(m.sheetGroups()));
  }, [open]);
  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        set({ shortcuts: v });
        if (!v) requestAnimationFrame(focusTerminal);
      }}
    >
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>Keyboard shortcuts</DialogTitle>
          <DialogDescription>They work in a terminal too: the app takes them before the program does.</DialogDescription>
        </DialogHeader>
        <div className="grid gap-x-8 gap-y-5 sm:grid-cols-2">
          {[...shortcuts(), ...editor].map((g) => (
            <section key={g.title} className="space-y-1.5">
              <h3 className="text-xs font-medium tracking-wide text-muted-foreground uppercase">{g.title}</h3>
              <dl className="divide-y divide-border/50">
                {g.items.map((it) => (
                  <div key={it.text} className="flex items-center gap-3 py-1.5 text-sm">
                    <dt className={it.keys.length ? "flex-1" : "flex-1 text-xs text-muted-foreground"}>{it.text}</dt>
                    <dd className="flex shrink-0 gap-1">
                      {it.keys.map((k) => (
                        <Kbd key={k}>{k}</Kbd>
                      ))}
                    </dd>
                  </div>
                ))}
              </dl>
            </section>
          ))}
        </div>
      </DialogContent>
    </Dialog>
  );
}
