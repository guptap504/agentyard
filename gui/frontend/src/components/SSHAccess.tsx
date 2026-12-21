// SSHAccess is an agent's use of the user's SSH keys: which keys from
// the SSH agent on its machine it may use, and for which servers. The
// keys never enter its sandbox: agentyard signs logins for it.
import { useEffect, useState } from "react";
import { Check, KeyRound, RefreshCw, ShieldCheck, TriangleAlert } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Switch } from "@/components/ui/switch";
import { Svc, errText, type SSHStatus } from "@/lib/api";
import { Chips, CodeBox, Note } from "./fields";
import { hostProblem } from "./SettingsTabs";

const HOSTS = ["github.com", "gitlab.com", "bitbucket.org"];

const short = (t: string) => t.replace(/^ssh-/, "").replace(/^ecdsa-sha2-nistp/, "ecdsa ").replace(/^sk-/, "security key ");

// addKey is how to put a key into the SSH agent on os.
function addKey(os: string): string {
  switch (os) {
    case "darwin":
      return "ssh-add --apple-use-keychain ~/.ssh/id_ed25519";
    case "windows":
      return "ssh-add $env:USERPROFILE\\.ssh\\id_ed25519";
  }
  return "ssh-add ~/.ssh/id_ed25519";
}

export function SSHAccess({
  keys,
  hosts,
  onChange,
  host,
  os,
}: {
  keys: string[];
  hosts: string[];
  onChange: (keys: string[], hosts: string[]) => void;
  host: string; // the agent's machine ("" this one)
  os: string;
}) {
  const [on, setOn] = useState(keys.length > 0);
  const [st, setSt] = useState<SSHStatus | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const where = host || "this computer";

  const load = async () => {
    setBusy(true);
    try {
      setSt((await Svc.SSHStatus(host, hosts)) ?? null);
      setErr("");
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  const hostsKey = hosts.join(",");
  useEffect(() => {
    if (on) void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [on, host, hostsKey]);

  const toggle = (v: boolean) => {
    setOn(v);
    if (!v) onChange([], hosts);
    else if (hosts.length === 0) onChange(keys, ["github.com"]);
  };
  const pick = (fp: string, v: boolean) => onChange(v ? [...keys, fp] : keys.filter((k) => k !== fp), hosts);

  const agentKeys = st?.keys ?? [];
  const gone = keys.filter((k) => !agentKeys.some((a) => a.fingerprint === k));
  const unknown = hosts.filter((h) => st && st.known && st.known[h] === false);

  return (
    <div className="space-y-2">
      <label className="flex items-center gap-2 text-sm">
        <Switch checked={on} onCheckedChange={toggle} aria-label="Use my SSH keys" />
        Use my SSH keys, for git over SSH
      </label>
      {on && (
        <>
          <Note tone="info" icon={ShieldCheck}>
            Your private keys stay on {where}. agentyard signs the logins it makes, with the keys you pick and only to the servers below, while
            it runs. Each use shows in Activity.
          </Note>
          {err && <Note tone="warn" icon={TriangleAlert} title="Couldn't ask about SSH">{err}</Note>}
          {st && !st.agent && (
            <Note tone="warn" icon={TriangleAlert} title={`No SSH agent on ${where}`}>
              {os === "windows" ? (
                <>
                  Windows' OpenSSH agent isn't running. Starting it is an admin step: in an admin PowerShell run
                  <CodeBox code="Get-Service ssh-agent | Set-Service -StartupType Automatic -PassThru | Start-Service" />
                  then add your key:
                  <CodeBox code={addKey(os)} />
                </>
              ) : (
                <>Your account has no SSH agent running. Start one, add your key, then check again.</>
              )}
            </Note>
          )}
          {st && st.agent && st.error && (
            <Note tone="warn" icon={TriangleAlert} title="The SSH agent didn't answer">
              {st.error}
            </Note>
          )}
          {st && st.agent && !st.error && agentKeys.length === 0 && (
            <Note tone="warn" icon={KeyRound} title="Your SSH agent has no keys">
              Add the key you use for git, then check again:
              <CodeBox code={addKey(os)} />
            </Note>
          )}
          {agentKeys.length > 0 && (
            <div className="divide-y divide-border rounded-lg border border-border" role="group" aria-label="Keys it may use">
              {agentKeys.map((k) => (
                <label key={k.fingerprint} className="flex cursor-pointer items-center gap-2.5 px-2.5 py-2 text-sm">
                  <Checkbox checked={keys.includes(k.fingerprint)} onCheckedChange={(v) => pick(k.fingerprint, !!v)} />
                  <KeyRound className="size-3.5 shrink-0 text-muted-foreground" />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate">{k.comment || "(no comment)"}</span>
                    <span className="block truncate font-mono text-[11px] text-muted-foreground">
                      {short(k.type)} · {k.fingerprint}
                    </span>
                  </span>
                </label>
              ))}
            </div>
          )}
          {gone.length > 0 && st && (
            <Note tone="warn" icon={TriangleAlert} title={`${gone.length === 1 ? "A key it may use isn't" : "Keys it may use aren't"} in your SSH agent now`}>
              <span className="font-mono text-xs">{gone.join(", ")}</span>. It can't use {gone.length === 1 ? "it" : "them"} until{" "}
              {gone.length === 1 ? "it's" : "they're"} added again.{" "}
              <button type="button" className="underline" onClick={() => onChange(keys.filter((k) => !gone.includes(k)), hosts)}>
                Forget {gone.length === 1 ? "it" : "them"}
              </button>
            </Note>
          )}
          <div className="space-y-1">
            <span className="text-xs text-muted-foreground">Servers it may log in to</span>
            <Chips values={hosts} onChange={(h) => onChange(keys, h)} placeholder="a server, such as github.com" suggestions={HOSTS} check={hostProblem} label="SSH servers" />
          </div>
          {unknown.length > 0 && (
            <Note tone="warn" icon={TriangleAlert} title={`agentyard doesn't know ${unknown.join(", ")}'s host key`}>
              So it can't check it's talking to the real server. Connect once from {where}, and accept the key if it's right:
              <CodeBox code={`ssh -T git@${unknown[0]}`} />
            </Note>
          )}
          {st && hosts.length > 0 && unknown.length === 0 && (
            <span className="flex items-center gap-1 text-xs text-muted-foreground">
              <Check className="size-3.5" /> host keys known for {hosts.join(", ")}
            </span>
          )}
          <div>
            <Button type="button" variant="ghost" size="sm" onClick={() => void load()} disabled={busy}>
              <RefreshCw className={busy ? "animate-spin" : ""} /> Check again
            </Button>
          </div>
        </>
      )}
    </div>
  );
}
