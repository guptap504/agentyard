import { useEffect, useState } from "react";
import { FolderOpen, Loader2 } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Checkbox } from "@/components/ui/checkbox";
import { Switch } from "@/components/ui/switch";
import { Svc, errText, type AddPlan } from "@/lib/api";
import { agents, set, show, useStore } from "@/lib/store";
import { Choice, Row } from "./fields";

const HARNESSES = ["", "claude", "agy"];

// AddProject registers a folder as a project: pick it, say how its agent
// should run, check what detection found, then write it to mesh.yaml.
export function AddProject() {
  const open = useStore((s) => s.addOpen);
  const meshFile = useStore((s) => s.snap?.mesh_file ?? "mesh.yaml");
  const others = useStore((s) => agents(s).filter((a) => a.kind !== "worker").map((a) => a.address));
  const [path, setPath] = useState("");
  const [name, setName] = useState("");
  const [harness, setHarness] = useState("");
  const [model, setModel] = useState("");
  const [peers, setPeers] = useState<string[]>([]);
  const [detect, setDetect] = useState(true);
  const [plan, setPlan] = useState<AddPlan | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  useEffect(() => {
    if (open) {
      setPath("");
      setName("");
      setHarness("");
      setModel("");
      setPeers([]);
      setDetect(true);
      setPlan(null);
      setErr("");
    }
  }, [open]);

  const close = () => set({ addOpen: false });
  const pick = async () => {
    try {
      const p = await Svc.PickFolder();
      if (p) setPath(p);
    } catch (e) {
      setErr(errText(e));
    }
  };
  const check = async () => {
    setBusy(true);
    setErr("");
    try {
      setPlan(await Svc.PlanAdd({ path, name, harness, model, peers, detect }));
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  const add = async () => {
    if (!plan) return;
    setBusy(true);
    try {
      await Svc.Add(plan.token);
      toast.success(`Added ${plan.name}`, { description: "Its first start builds its template (about a minute)." });
      close();
      setTimeout(() => show({ kind: "agent", agent: plan.name }), 300);
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={(v) => !v && close()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Add a project</DialogTitle>
          <DialogDescription>
            Its agent runs in its own VM. Nothing in the folder changes; the entry goes in {meshFile}.
          </DialogDescription>
        </DialogHeader>

        {!plan ? (
          <div className="space-y-4 py-2">
            <Row label="Folder" hint="The project's folder. A git repository is best: smolmesh checkpoints it.">
              <div className="flex gap-2">
                <Input value={path} onChange={(e) => setPath(e.target.value)} placeholder="~/code/myproject" className="font-mono text-xs" />
                <Button variant="outline" onClick={pick}>
                  <FolderOpen /> Choose…
                </Button>
              </div>
            </Row>
            <Row label="Name" hint="How other agents and the CLI address it.">
              <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="the folder's name" />
            </Row>
            <Row label="Agent" hint="The coding agent in its VM. Your host login is reused.">
              <Choice value={harness} onChange={setHarness} options={HARNESSES} unset="the mesh default (claude)" />
            </Row>
            <Row label="Model" hint="e.g. sonnet, opus, haiku (claude) or gemini-3.6-flash-low (agy)">
              <Input value={model} onChange={(e) => setModel(e.target.value)} placeholder="the agent's default" />
            </Row>
            {others.length > 0 && (
              <Row label="Peers" hint="It and these may message each other, both ways. Change it later in Peers.">
                <div className="flex flex-wrap gap-x-4 gap-y-2 pt-1.5">
                  {others.map((o) => (
                    <label key={o} className="flex items-center gap-1.5 text-sm">
                      <Checkbox
                        checked={peers.includes(o)}
                        onCheckedChange={(c) => setPeers((ps) => (c ? [...ps, o] : ps.filter((x) => x !== o)))}
                      />
                      {o}
                    </label>
                  ))}
                </div>
              </Row>
            )}
            <Row label="Toolchain" hint="Look at the folder (go.mod, package.json, Cargo.toml…) and give the VM what it needs.">
              <div className="flex items-center gap-2 pt-1">
                <Switch checked={detect} onCheckedChange={setDetect} />
                <span className="text-sm">{detect ? "detect it" : "don't detect"}</span>
              </div>
            </Row>
          </div>
        ) : (
          <div className="space-y-3 py-2 text-sm">
            {plan.already && (
              <p className="rounded-md border border-amber-500/40 bg-amber-500/10 p-2 text-amber-200">
                This folder is already in the mesh as {plan.already}.
              </p>
            )}
            <Row label="Folder">
              <span className="pt-1.5 font-mono text-xs">{plan.dir}</span>
            </Row>
            <Row label="Name">
              <span className="pt-1.5">{plan.name}</span>
            </Row>
            <Row label="Found">
              <span className="pt-1.5">{plan.found?.length ? plan.found.join(", ") : plan.skipped || "no toolchain detected"}</span>
            </Row>
            {(plan.egress?.length ?? 0) > 0 && (
              <Row label="Network">
                <span className="pt-1.5 font-mono text-xs">{plan.egress!.join(", ")}</span>
              </Row>
            )}
            {plan.note && <p className="text-muted-foreground">{plan.note}</p>}
            <div>
              <p className="mb-1 text-xs text-muted-foreground">It adds this to {meshFile}:</p>
              <pre className="max-h-64 overflow-auto rounded-md bg-muted/50 p-3 font-mono text-xs">{plan.yaml}</pre>
            </div>
          </div>
        )}

        {err && <p className="text-sm whitespace-pre-wrap text-red-300">{err}</p>}

        <DialogFooter>
          {plan ? (
            <>
              <Button variant="ghost" onClick={() => setPlan(null)} disabled={busy}>
                Back
              </Button>
              <Button onClick={add} disabled={busy || !!plan.already}>
                {busy && <Loader2 className="animate-spin" />} Add {plan.name}
              </Button>
            </>
          ) : (
            <>
              <Button variant="ghost" onClick={close}>
                Cancel
              </Button>
              <Button onClick={check} disabled={busy || !path.trim()}>
                {busy && <Loader2 className="animate-spin" />} Check
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
