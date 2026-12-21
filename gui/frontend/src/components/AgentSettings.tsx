import { useEffect, useState, type FormEvent } from "react";
import { AlertTriangle, Globe, Loader2, Network, SlidersHorizontal } from "lucide-react";
import { IsolationIcon } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Svc, errText, type Settings } from "@/lib/api";
import { agents, set, useStore } from "@/lib/store";
import { ErrorBox, Note } from "./fields";
import { isoIcon, isolationOf, keyRefProblem, needsAuth, sandboxLabel, useMachine } from "./setup";
import { SettingsTabs } from "./SettingsTabs";


// AgentSettings edits a project's own keys in mesh.yaml. An empty field
// leaves the key unset: the repo's .agentyard.yaml or the mesh defaults
// apply. The repo's own .mcp.json, .claude/settings.json and CLAUDE.md
// apply too; these come on top of them.
export function AgentSettings() {
  const name = useStore((s) => s.settingsFor);
  // A port to add, from the agent's ports list: on Access, unsaved.
  const addPort = useStore((s) => s.settingsPort);
  const meshFile = useStore((s) => s.snap?.mesh_file ?? "mesh.yaml");
  const [st, setSt] = useState<Settings | null>(null);
  // An agent on another machine is set there: its machine's options, and
  // its neighbours there for reads.
  const host = st?.host ?? "";
  const orchestrator = useStore((s) => agents(s).find((a) => a.address === s.settingsFor)?.kind === "orchestrator");
  const editable = !!st && !st.remote; // else there's nothing to save: say why, and only Close
  const others = useStore((s) =>
    agents(s)
      .filter((a) => a.kind === "project" && (a.host ?? "") === host && a.address !== s.settingsFor && a.name !== s.settingsFor)
      .map((a) => a.name),
  );
  const [init, setInit] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [tab, setTab] = useState("agent");
  const { machine, loaded, err: machineErr, reload: reloadMachine } = useMachine(host, !!name && !!st && !st.remote);

  useEffect(() => {
    setSt(null);
    setErr("");
    setTab("agent");
    if (!name) return;
    // live: an answer for an agent whose sheet is no longer open (a slow
    // remote one) mustn't fill the next agent's sheet, to be saved there.
    let live = true;
    Svc.GetSettings(name)
      .then((s) => {
        if (!live) return;
        const ports = s.ports ?? [];
        const add = addPort && !ports.some((p) => p === addPort || p.endsWith(":" + addPort)) ? [addPort] : [];
        setSt({ ...s, egress: s.egress ?? [], reads: s.reads ?? [], ports: [...ports, ...add], allow: s.allow ?? [], mcp: s.mcp ?? [] });
        setInit((s.init ?? []).join("\n"));
        if (addPort) setTab("access");
      })
      .catch((e) => live && setErr(errText(e)));
    return () => {
      live = false;
    };
  }, [name]);

  const close = () => set({ settingsFor: "", settingsPort: "" });
  const up =
    <K extends keyof Settings>(k: K) =>
    (v: Settings[K]) =>
      setSt((s) => (s ? { ...s, [k]: v } : s));

  const iso = st ? isolationOf(machine, st.isolation) : "";
  const vmLess = iso === "none";
  const IsoIcon = isoIcon[iso] ?? IsolationIcon;
  const askAuth = !!st && needsAuth(machine, st.harness, st.auth, loaded);
  const keyBad = st?.auth === "api_key" ? keyRefProblem(st.api_key) : "";
  const blocked = askAuth ? "Choose how it logs in first." : keyBad ? "Say where its API key is kept first." : "";

  const save = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!st || st.remote) return;
    if (blocked) {
      setTab("isolation");
      return;
    }
    setBusy(true);
    setErr("");
    const next: Settings = {
      ...st,
      init: init.split("\n").map((l) => l.trim()).filter(Boolean),
      api_key: st.auth === "api_key" ? st.api_key.trim() : "",
    };
    try {
      await Svc.SaveSettings(name, next);
      close(); // a running agent's page says what changed, and offers the restart
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Sheet open={!!name} onOpenChange={(v) => !v && close()}>
      <SheetContent className="data-[side=right]:w-[680px] data-[side=right]:sm:max-w-[min(680px,94vw)]">
        <form onSubmit={save} className="flex min-h-0 flex-1 flex-col gap-4">
          <SheetHeader>
            <SheetTitle className="flex items-center gap-2">
              <SlidersHorizontal className="size-4 text-muted-foreground" />
              {name}
              {st && !st.remote && loaded && (
                <span
                  className={
                    "rounded-full px-2 py-0.5 text-[11px] font-normal " +
                    (vmLess ? "bg-amber-500/15 text-amber-700 dark:text-amber-200" : "bg-muted text-muted-foreground")
                  }
                >
                  <IsoIcon className="mr-1 inline size-3" />
                  {sandboxLabel(machine, iso) || "isolation"}
                </span>
              )}
            </SheetTitle>
            <SheetDescription className={editable ? "" : "hidden"}>
              Its own keys in {host ? `${host}'s mesh.yaml` : meshFile}. "Default" leaves a key unset, so the project's .agentyard.yaml or your mesh defaults apply.
            </SheetDescription>
          </SheetHeader>
          <div className="min-h-0 flex-1 overflow-y-auto px-4">
            {!st && !err && <Loader2 className="animate-spin text-muted-foreground" />}
            {st?.remote && (
              <Note tone="info" icon={Globe} title={`${name} runs on ${st.host || "another machine"}, which isn't linked now`}>
                Its settings are in that machine's mesh.yaml: they show here while it's linked (Machines says why it isn't).
              </Note>
            )}
            {st && !st.remote && addPort && (
              <div className="mb-4">
                <Note tone="info" icon={Network} title={`Port ${addPort} is added to Ports, under Access`}>
                  Nothing changes until you save, and saving changes nothing until a restart: {name} then starts in a new{" "}
                  {iso === "devcontainer" ? "container" : iso === "gvisor" ? "sandbox" : "VM"} with it published on {host || "this computer"}'s localhost, so its
                  shells close. Until then, Forward in its ports list reaches it without a restart.
                </Note>
              </div>
            )}
            {st && !st.remote && (st.warnings ?? []).length > 0 && (
              // What `agentyard spec` warns of: a login it can't use, a
              // setting its harness ignores. Saved settings refresh it.
              <Note icon={AlertTriangle} title="Before it starts" className="mb-3">
                {(st.warnings ?? []).map((w, i) => (
                  <p key={i}>{w}</p>
                ))}
              </Note>
            )}
            {st && !st.remote && (
              <SettingsTabs
                st={st}
                up={up}
                init={init}
                setInit={setInit}
                machine={machine}
                loaded={loaded}
                machineErr={machineErr}
                reloadMachine={reloadMachine}
                others={others}
                tab={tab}
                setTab={setTab}
                vmLess={vmLess}
                contained={iso === "devcontainer" || iso === "gvisor"}
                gvisor={iso === "gvisor"}
                askAuth={askAuth}
                attention={askAuth || !!keyBad}
              />
            )}
          </div>
          {err && orchestrator && !st && (
            <div className="px-4">
              <Note tone="info" icon={SlidersHorizontal} title={`${name} is an orchestrator`}>
                {err.replace(/^.*? is an orchestrator: /, "").replace(/^./, (c) => c.toUpperCase())}.
              </Note>
            </div>
          )}
          {err && !(orchestrator && !st) && (
            <div className="max-h-40 shrink-0 overflow-y-auto border-t px-4 py-3">
              <ErrorBox text={err} />
            </div>
          )}
          <SheetFooter className="flex-row items-center justify-end gap-2">
            {blocked && st && !st.remote && (
              <button type="button" className="mr-auto flex items-center gap-1.5 text-xs text-amber-700 hover:underline dark:text-amber-200" onClick={() => setTab("isolation")}>
                <AlertTriangle className="size-3.5" /> {blocked}
              </button>
            )}
            <Button type="button" variant={editable || (!st && !err) ? "ghost" : "default"} onClick={close}>
              {editable ? "Cancel" : "Close"}
            </Button>
            {(editable || (!st && !err)) && (
              <Button type="submit" disabled={busy || !editable || !!blocked}>
                {busy && <Loader2 className="animate-spin" />} Save
              </Button>
            )}
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  );
}

