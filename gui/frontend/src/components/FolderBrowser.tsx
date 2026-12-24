// FolderBrowser picks a folder on another machine, where there's no file
// dialog: its subfolders, git repositories first, one level at a time.
import { useEffect, useState } from "react";
import { ChevronRight, CornerLeftUp, FolderGit2, FolderOpen, Folder, Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ScrollArea } from "@/components/ui/scroll-area";
import { cn } from "@/lib/utils";
import { Svc, errText } from "@/lib/api";
import type * as M from "../../bindings/github.com/guptap504/agentyard/gui/models";

export function FolderBrowser({ host, value, onPick }: { host: string; value: string; onPick: (path: string) => void }) {
  const [open, setOpen] = useState(false);
  const [at, setAt] = useState("");
  const [d, setD] = useState<M.Dirs | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (open) setAt(value.trim() || "~/");
  }, [open]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!open || !at) return;
    let live = true;
    setBusy(true);
    setErr("");
    Svc.Dirs(host, at)
      .then((r) => live && setD(r))
      .catch((e) => {
        if (!live) return;
        // A path that isn't a folder yet: start from home instead.
        if (at !== "~/") setAt("~/");
        else setErr(errText(e));
      })
      .finally(() => live && setBusy(false));
    return () => {
      live = false;
    };
  }, [open, at, host]);
  // Above home is never a project; home itself only for an agent with no
  // isolation (a sandbox would get all of it).
  const home = d?.path === "~" || d?.path === "~/";
  const tooHigh = !d || d.path === "/";
  const join = (name: string) => (d!.path.endsWith("/") ? d!.path : d!.path + "/") + name;
  const choose = (p: string) => {
    onPick(p);
    setOpen(false);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger render={<Button type="button" variant="outline" />}>
        <FolderOpen /> Browse…
      </PopoverTrigger>
      <PopoverContent align="end" className="w-96 p-0">
        <div className="flex items-center gap-1.5 border-b px-2 py-1.5">
          <Button type="button" size="icon-xs" variant="ghost" disabled={!d?.parent} onClick={() => d?.parent && setAt(d.parent)} aria-label="Up a folder" title="Up a folder">
            <CornerLeftUp />
          </Button>
          <span className="min-w-0 flex-1 truncate font-mono text-xs" title={d?.path}>
            {host}:{d?.path ?? at}
          </span>
          {busy && <Loader2 className="size-3.5 animate-spin text-muted-foreground" />}
        </div>
        <ScrollArea className="h-72">
          {err && <p className="p-3 text-xs text-red-700 select-text dark:text-red-300">{err}</p>}
          {d && d.dirs?.length === 0 && <p className="p-3 text-xs text-muted-foreground">No folders in here.</p>}
          <ul className="p-1">
            {d?.dirs?.map((x) => (
              <li key={x.name} className="group flex items-center rounded-md hover:bg-muted/60">
                <button type="button" className="flex min-w-0 flex-1 items-center gap-2 px-2 py-1.5 text-left text-sm" onClick={() => setAt(join(x.name))} title="Open it">
                  {x.git ? <FolderGit2 className="size-4 shrink-0 text-emerald-600 dark:text-emerald-500" /> : <Folder className="size-4 shrink-0 text-muted-foreground" />}
                  <span className="truncate">{x.name}</span>
                  {x.git && <span className="rounded bg-emerald-500/15 px-1 text-[10px] text-emerald-700 dark:text-emerald-300">git</span>}
                  <ChevronRight className="ml-auto size-3.5 shrink-0 text-muted-foreground opacity-0 group-hover:opacity-100" />
                </button>
                <Button type="button" size="xs" variant="ghost" className={cn("mr-1 opacity-0 group-hover:opacity-100", x.git && "opacity-100")} onClick={() => choose(join(x.name))}>
                  Choose
                </Button>
              </li>
            ))}
          </ul>
        </ScrollArea>
        <div className="flex items-center gap-2 border-t p-2">
          <span className={cn("min-w-0 flex-1 text-xs", home ? "text-amber-700 dark:text-amber-200" : "truncate text-muted-foreground")}>
            {tooHigh
              ? "Open a project's folder."
              : home
                ? "This is the whole home folder: open the project's own folder. Only an agent with no isolation may have this one."
                : d?.git
                  ? "This folder is a git repository."
                  : "Open a folder, or choose one."}
          </span>
          <Button type="button" size="xs" variant={home ? "outline" : "default"} disabled={tooHigh} onClick={() => d && choose(d.path)}>
            Choose this folder
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}
