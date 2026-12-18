import { useEffect, useState } from "react";
import { Loader2 } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Svc, errText, type Settings } from "@/lib/api";
import { act } from "@/lib/act";
import { agent, getState, set, useStore } from "@/lib/store";
import { Choice, Row } from "./fields";

const HARNESS = ["", "claude", "agy", "codex"];
const LIFECYCLE = ["", "resident", "on-demand", "ephemeral"];
const INBOUND = ["", "auto", "ask", "queue"];
const APPROVAL = ["", "true", "false"];

// AgentSettings edits a project's own keys in mesh.yaml. An empty field
// leaves the key unset: the repo's .smolmesh.yaml or the mesh defaults
// apply.
export function AgentSettings() {
  const name = useStore((s) => s.settingsFor);
  const meshFile = useStore((s) => s.snap?.mesh_file ?? "mesh.yaml");
  const [st, setSt] = useState<Settings | null>(null);
  const [egress, setEgress] = useState("");
  const [init, setInit] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setSt(null);
    setErr("");
    if (!name) return;
    Svc.GetSettings(name)
      .then((s) => {
        setSt(s);
        setEgress((s.egress ?? []).join(", "));
        setInit((s.init ?? []).join("\n"));
      })
      .catch((e) => setErr(errText(e)));
  }, [name]);

  const close = () => set({ settingsFor: "" });
  const up = (k: keyof Settings) => (v: string) => setSt((s) => (s ? { ...s, [k]: v } : s));
  const save = async () => {
    if (!st) return;
    setBusy(true);
    setErr("");
    const next: Settings = {
      ...st,
      egress: egress.split(/[,\s]+/).filter(Boolean),
      init: init.split("\n").map((l) => l.trim()).filter(Boolean),
    };
    try {
      await Svc.SaveSettings(name, next);
      const a = agent(name, getState());
      close();
      if (a?.running)
        toast.success(`Saved ${name}'s settings`, {
          description: "Most changes take effect when it restarts.",
          action: { label: "Restart now", onClick: () => act("Restarting " + name, () => Svc.Restart(name), () => name + " restarted") },
          duration: 15000,
        });
      else toast.success(`Saved ${name}'s settings`);
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Sheet open={!!name} onOpenChange={(v) => !v && close()}>
      <SheetContent className="data-[side=right]:w-[600px] data-[side=right]:sm:max-w-[min(600px,90vw)]">
        <SheetHeader>
          <SheetTitle>{name}: settings</SheetTitle>
          <SheetDescription>
            Its own keys in {meshFile}. "(default)" leaves a key unset, so the project's .smolmesh.yaml or your mesh defaults apply.
          </SheetDescription>
        </SheetHeader>
        <div className="flex-1 space-y-4 overflow-y-auto px-4">
          {!st && !err && <Loader2 className="animate-spin text-muted-foreground" />}
          {st?.remote && <p className="text-sm text-amber-200">{name} runs on another host: edit it there (its mesh.yaml configures it).</p>}
          {st && !st.remote && (
            <>
              <Row label="Agent" hint="claude, agy (Antigravity) or codex">
                <Choice value={st.harness} onChange={up("harness")} options={HARNESS} />
              </Row>
              <Row label="Model" hint="sonnet, opus, haiku… or the harness's own model id">
                <Input value={st.model} onChange={(e) => up("model")(e.target.value)} placeholder="the agent's default" />
              </Row>
              <Row label="Description" hint="Shown to other agents in their peer list, so they know what to ask it.">
                <Input value={st.description} onChange={(e) => up("description")(e.target.value)} placeholder="what this project is" />
              </Row>
              <Row label="Lifecycle" hint="resident: starts with up · on-demand: starts when a task arrives · ephemeral: a fresh VM per task">
                <Choice value={st.lifecycle} onChange={up("lifecycle")} options={LIFECYCLE} />
              </Row>
              <Row label="Inbound" hint="auto: tasks are typed in unless you're at it · ask: wait for you · queue: only when idle">
                <Choice value={st.inbound} onChange={up("inbound")} options={INBOUND} />
              </Row>
              <Row label="Idle timeout" hint="Stop it after this long idle, e.g. 30m (on-demand agents).">
                <Input value={st.idle_timeout} onChange={(e) => up("idle_timeout")(e.target.value)} placeholder="off" />
              </Row>
              <Row label="Approve tasks" hint="true: every task sent to it waits for you in Messages.">
                <Choice value={st.approval} onChange={up("approval")} options={APPROVAL} />
              </Row>
              <Row label="CPUs">
                <Input value={st.cpus} onChange={(e) => up("cpus")(e.target.value)} placeholder="default" />
              </Row>
              <Row label="Memory" hint="VM memory in MiB, e.g. 8192">
                <Input value={st.memory} onChange={(e) => up("memory")(e.target.value)} placeholder="default" />
              </Row>
              <Row label="Network" hint="Extra hosts the VM may reach, comma-separated (e.g. proxy.golang.org).">
                <Input value={egress} onChange={(e) => setEgress(e.target.value)} placeholder="none beyond the agent's API" className="font-mono text-xs" />
              </Row>
              <Row label="Setup" hint="Shell commands run once, as root, when its template is built (debian:trixie). One per line.">
                <Textarea value={init} onChange={(e) => setInit(e.target.value)} rows={4} className="font-mono text-xs" />
              </Row>
            </>
          )}
          {err && <p className="text-sm whitespace-pre-wrap text-red-300">{err}</p>}
        </div>
        <SheetFooter>
          <Button onClick={save} disabled={busy || !st || st.remote}>
            {busy && <Loader2 className="animate-spin" />} Save
          </Button>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  );
}
