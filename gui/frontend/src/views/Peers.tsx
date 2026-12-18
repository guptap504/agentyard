import { ArrowRight, Check } from "lucide-react";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { cn } from "@/lib/utils";
import { Svc } from "@/lib/api";
import { act } from "@/lib/act";
import { agents, useStore } from "@/lib/store";

// Peers is who may message whom: a row per sender, a column per
// recipient. A cell toggles that one direction.
export function Peers() {
  const list = useStore((s) => agents(s).filter((a) => a.kind !== "worker"));
  const peers = useStore((s) => s.snap?.peers ?? {});
  const may = (a: string, b: string) => (peers[a] ?? []).includes(b);
  const toggle = (a: string, b: string) =>
    may(a, b)
      ? act(`${a} may no longer message ${b}`, () => Svc.Unpeer(a, b, true), () => `${a} → ${b} removed`)
      : act(`Letting ${a} message ${b}`, () => Svc.Peer(a, b, true), () => `${a} may message ${b}`);

  return (
    <div className="flex h-full flex-col">
      <header className="flex h-11 shrink-0 items-center gap-2 border-b border-border/60 px-4 [--wails-draggable:drag]">
        <h1 className="text-sm font-medium">Peers</h1>
        <span className="text-xs text-muted-foreground">who may send tasks to whom</span>
      </header>
      <ScrollArea className="min-h-0 flex-1">
        {list.length < 2 ? (
          <Empty>
            <EmptyHeader>
              <EmptyTitle>Peers need two agents</EmptyTitle>
              <EmptyDescription>Add another project; then choose here which agents may ask which for help.</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <div className="p-6">
            <p className="mb-4 max-w-2xl text-sm text-muted-foreground">
              A tick lets the row's agent send tasks to the column's agent (a2a_send_task). Each direction is its own choice; the change is written to mesh.yaml and
              takes effect at once.
            </p>
            <table className="border-separate border-spacing-1 text-sm">
              <thead>
                <tr>
                  <th className="px-2 text-left text-xs font-normal text-muted-foreground">
                    from <ArrowRight className="inline size-3" /> to
                  </th>
                  {list.map((b) => (
                    <th key={b.address} className="h-28 w-10 align-bottom">
                      <span className="inline-block origin-bottom-left translate-x-5 -rotate-45 text-xs font-medium whitespace-nowrap">{b.name}</span>
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {list.map((a) => (
                  <tr key={a.address}>
                    <td className="pr-3 text-right text-xs font-medium whitespace-nowrap">{a.name}</td>
                    {list.map((b) =>
                      a.address === b.address ? (
                        <td key={b.address} className="size-9 rounded-md bg-muted/30" />
                      ) : (
                        <td key={b.address} className="p-0">
                          <button
                            onClick={() => toggle(a.address, b.address)}
                            title={may(a.address, b.address) ? `${a.name} may message ${b.name}` : `Let ${a.name} message ${b.name}`}
                            className={cn(
                              "flex size-9 items-center justify-center rounded-md border transition-colors",
                              may(a.address, b.address)
                                ? "border-emerald-500/50 bg-emerald-500/15 text-emerald-300 hover:bg-emerald-500/25"
                                : "border-border/60 text-transparent hover:border-border hover:text-muted-foreground",
                            )}
                          >
                            <Check className="size-4" />
                          </button>
                        </td>
                      ),
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </ScrollArea>
    </div>
  );
}
