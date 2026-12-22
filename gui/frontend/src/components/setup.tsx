// The setup forms' machine-aware choices: how the agent is isolated, how
// it logs in, which harness and which model. Both the add dialog and the
// settings sheet use them; what to offer comes from Svc.Machine.
import { useEffect, useState, type ReactNode } from "react";
import { Radio } from "@base-ui/react/radio";
import { RadioGroup } from "@base-ui/react/radio-group";
import {
  AlertTriangle,
  CheckCircle2,
  CircleHelp,
  ListPlus,
  Loader2,
  RefreshCw,
  Repeat,
  RotateCw,
  Send,
  Sparkles,
  Wand2,
  type LucideIcon,
} from "lucide-react";
import { CredentialsIcon, DevContainerIcon, GVisorIcon, HarnessIcon, IsolationIcon, LoginIcon, MicroVMIcon, UnisolatedIcon } from "@/components/icons";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Button } from "@/components/ui/button";
import { Svc, errText, isMac, type Choice, type Login, type Machine, type Sandbox } from "@/lib/api";
import { act } from "@/lib/act";
import { cn } from "@/lib/utils";
import { CodeBox, Combo, Note, OptionSelect, dec, enc, type ComboAction, type Opt } from "./fields";

const here = isMac ? "this Mac" : "this computer";

// FALLBACK is what the forms offer while (or if) the machine can't say:
// every harness agentyard has, from this app (Svc.Fallback), once it has
// answered.
let FALLBACK: Machine = {
  host: "",
  platform: "",
  os: "",
  sandboxes: [],
  default: "",
  logins: [],
  harnesses: [],
  default_harness: "",
  runs: {},
  sandbox_login: {},
  asks: {},
  harness_mounts: [],
  project_settings: "",
};
let fallback: Promise<Machine> | null = null;

// useMachine loads what a machine offers each time a form opens (a
// login's state changes while the app runs). What it got, and its error,
// count only for the host they came from: switching hosts shows nothing
// (loading) until that host answers, never the last host's choices.
// reload reads it again (after Check again), keeping what's shown till then.
export function useMachine(host: string, active: boolean) {
  const [got, setGot] = useState<{ host: string; m: Machine } | null>(null);
  const [err, setErr] = useState<{ host: string; text: string } | null>(null);
  const [nonce, setNonce] = useState(0);
  const [, setFell] = useState(0);
  useEffect(() => {
    fallback ??= Svc.Fallback().then((f) => (FALLBACK = f));
    fallback.then(() => setFell((n) => n + 1)).catch(() => {});
  }, []);
  useEffect(() => {
    if (!active) return;
    let live = true;
    setErr(null);
    Svc.Machine(host)
      .then((r) => live && setGot({ host, m: r }))
      .catch((e) => live && setErr({ host, text: errText(e) }));
    return () => {
      live = false;
    };
  }, [host, active, nonce]);
  const m = got?.host === host ? got.m : null;
  const reload = () => setNonce((n) => n + 1);
  return { machine: m ?? FALLBACK, loaded: !!m, err: err?.host === host ? err.text : "", reload };
}

// The harness an unset one resolves to (agentyard's own default, as the
// machine says).
export const harnessOf = (h: string, m: Machine) => h || m.default_harness;

export function loginOf(m: Machine, harness: string): Login | undefined {
  return (m.logins ?? []).find((l) => l.harness === harnessOf(harness, m));
}

// isolationOf is the isolation an agent gets: its own, else the machine's
// best (the repo's .agentyard.yaml could still choose, which the form can't
// see).
export const isolationOf = (m: Machine, iso: string) => iso || m.default;

export function sandboxLabel(m: Machine, id: string): string {
  return (m.sandboxes ?? []).find((s) => s.id === id)?.label ?? id;
}

// needsAuth: the machine has no login to reuse and none is chosen, so the
// form asks rather than defaults.
export function needsAuth(m: Machine, harness: string, auth: string, loaded: boolean): boolean {
  const l = loginOf(m, harness);
  // A machine this computer forwards its login to has one to reuse.
  return loaded && !!l && l.known && !l.here && !l.forwarding && auth === "";
}

export const isoIcon: Record<string, LucideIcon> = { vm: MicroVMIcon, gvisor: GVisorIcon, devcontainer: DevContainerIcon, none: UnisolatedIcon };

// IsolationPicker chooses how the agent is contained: Automatic (the
// machine's best), or one of its sandboxes. Unavailable ones say why and
// show the admin step that would make them available, which agentyard
// never runs.
// folder, when given, names what the sandbox gets in place of "its project
// folder" (an orchestrator has none: it asks its projects' agents).
// onChecked, when given, reads the machine again after Check again.
// harness is the agent's ("" = the default), for how it asks unisolated.
export function IsolationPicker({
  machine,
  value,
  onChange,
  loaded,
  folder,
  onChecked,
  harness = "",
}: {
  machine: Machine;
  value: string;
  onChange: (v: string) => void;
  loaded: boolean;
  folder?: string;
  onChecked?: () => void;
  harness?: string;
}) {
  const boxes = machine.sandboxes ?? [];
  const eff = isolationOf(machine, value);
  if (!loaded) return <Loader2 className="size-4 animate-spin text-muted-foreground" />;
  return (
    <div className="space-y-3">
      <RadioGroup
        value={enc(value)}
        onValueChange={(v) => onChange(dec(v))}
        aria-label="Isolation"
        className="grid grid-cols-2 gap-2"
      >
        <Card
          value=""
          icon={Wand2}
          label="Automatic"
          badge={machine.default ? sandboxLabel(machine, machine.default) : undefined}
          detail={`The best ${machine.host || here} has, unless your mesh defaults choose (a repo's .agentyard.yaml can't set isolation).`}
        />
        {boxes.map((s) => (
          <SandboxCard key={s.id} s={folder ? { ...s, detail: s.detail.replace("its project folder", folder) } : s} />
        ))}
      </RadioGroup>
      {eff === "none" && <NoIsolation automatic={value === ""} fixable={adminSteps(machine).length > 0} asks={asksOf(machine, harness)} />}
      {boxes
        .filter((s) => s.id === eff && s.available && s.warning)
        .map((s) => (
          <Note key={s.id} tone="warn" icon={AlertTriangle} title={`${s.label} here works a little differently`}>
            <p>{s.warning}</p>
          </Note>
        ))}
      <AdminSteps machine={machine} onChecked={onChecked} />
    </div>
  );
}

// adminSteps are the sandboxes an admin step would make available, the
// strongest first. defaults: only those Automatic would pick (not dev
// containers, which an agent chooses explicitly).
export const adminSteps = (m: Machine, defaults?: boolean) =>
  (m.sandboxes ?? []).filter((s) => !s.available && s.upgrade && (!defaults || s.id !== "devcontainer"));

// The agentyard command on another machine, as its shell takes it.
const remoteBin = (m: Machine) => (m.os === "windows" ? "%USERPROFILE%\\.agentyard\\bin\\agentyard.exe" : "~/.agentyard/bin/agentyard");

// AdminSteps says, for each sandbox an admin could make available, the
// exact command to copy, what to do after it, and a button that checks
// again (on this machine) or the command that does (on another). agentyard
// never runs any of it.
export function AdminSteps({ machine, defaults, onChecked }: { machine: Machine; defaults?: boolean; onChecked?: () => void }) {
  const steps = adminSteps(machine, defaults);
  const [busy, setBusy] = useState(false);
  if (steps.length === 0) return null;
  const where = machine.host || here;
  const recheck = async () => {
    setBusy(true);
    await act(`Checking ${here} again`, () => Svc.Recheck(), (msg) => msg);
    setBusy(false);
    onChecked?.();
  };
  return (
    <div className="space-y-2">
      {steps.map((s, i) => {
        const u = s.upgrade!;
        const title = (
          <>
            How to get {s.label} on {where}
            {i === 0 && steps.length > 1 && <span className="ml-1.5 rounded bg-sky-500/20 px-1.5 py-0.5 text-[11px] font-normal">strongest</span>}
          </>
        );
        if (i > 0) {
          // The others stay one line until opened.
          return (
            <details key={s.id} className="group rounded-lg border border-sky-500/30 bg-sky-500/5 text-xs text-sky-900 dark:text-sky-100">
              <summary className="flex cursor-pointer list-none items-center gap-2 p-2.5 text-sm font-medium">
                <CircleHelp className="size-4 shrink-0" /> Or: {title}
                <span className="ml-auto text-xs font-normal opacity-70 group-open:hidden">show the command</span>
              </summary>
              <div className="-mt-1 px-2.5 pb-2.5 pl-8">
                <StepBody s={s} u={u} machine={machine} where={where} busy={busy} recheck={recheck} />
              </div>
            </details>
          );
        }
        return (
          <Note key={s.id} tone="info" icon={CircleHelp} title={title}>
            <StepBody s={s} u={u} machine={machine} where={where} busy={busy} recheck={recheck} />
          </Note>
        );
      })}
    </div>
  );
}

// StepBody is one admin step: why, the command, and what comes after.
function StepBody({ s, u, machine, where, busy, recheck }: { s: Sandbox; u: NonNullable<Sandbox["upgrade"]>; machine: Machine; where: string; busy: boolean; recheck: () => void }) {
  let n = 1;
  const win = machine.os === "windows";
  const bin = remoteBin(machine);
  return (
    <div className="space-y-1">
      <p>
        {s.why ? cap(s.why) + "." : ""} {u.gives ? `This gives ${u.gives}.` : ""}
      </p>
      <p className="font-medium">
        {n++}. Someone with admin rights runs this once on {where}
        {win ? ", in a Command Prompt opened with Run as administrator" : ""}:
      </p>
      <CodeBox code={u.command} />
      {u.relogin && (
        <p className="font-medium">
          {n++}. Log out and back in{machine.host ? ` (a new ssh session to ${machine.host})` : ""}: the group only applies from the next login.
        </p>
      )}
      {u.restart && (
        <p className="font-medium">
          {n++}. Restart {machine.host || here}: it takes effect after a restart.
        </p>
      )}
      {machine.host ? (
        <>
          <p className="font-medium">
            {n++}. Then, on {machine.host}{win ? " (a Command Prompt, no admin)" : ""}, set it up again and restart its daemon:
          </p>
          <CodeBox code={`${bin} setup && ${bin} daemon restart`} />
        </>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          <p className="font-medium">{n++}. Then:</p>
          <Button type="button" size="xs" variant="outline" disabled={busy} onClick={recheck}>
            {busy ? <Loader2 className="animate-spin" /> : <RefreshCw />} Check again
          </Button>
          <p className="opacity-80">sets {here} up again and restarts the daemon; running agents keep going.</p>
        </div>
      )}
      <p className="opacity-70">agentyard never runs admin commands itself.</p>
    </div>
  );
}

function SandboxCard({ s }: { s: Sandbox }) {
  return (
    <Card
      value={s.id}
      icon={isoIcon[s.id] ?? IsolationIcon}
      label={s.label}
      detail={
        s.available ? (
          <>
            {s.detail}
            {s.warning && <span className="mt-1 flex items-center gap-1 text-amber-700 dark:text-amber-300"><AlertTriangle className="size-3 shrink-0" /> Differs here: choose it to see how.</span>}
          </>
        ) : (
          `Unavailable: ${s.why || "not on this machine"}.${s.upgrade ? " One admin command makes it available: see below." : ""}`
        )
      }
      disabled={!s.available}
      tone={s.isolated ? undefined : "warn"}
    />
  );
}

// asksOf is how the agent's harness asks before tools with no sandbox, as
// the harness says ("" when the machine doesn't say).
export const asksOf = (m: Machine, harness: string) => m.asks?.[harnessOf(harness, m)] ?? "";

// NoIsolation says what an unisolated agent can do; asks is how its
// harness asks before tools (asksOf).
export function NoIsolation({ automatic, fixable, asks }: { automatic?: boolean; fixable?: boolean; asks?: string }) {
  return (
    <Note tone="warn" icon={AlertTriangle} title={automatic ? "Automatic means no isolation here" : "No isolation"}>
      <p>The agent runs as you: it can read and change everything your account can, on this machine and anywhere your account reaches.</p>
      <p>{asks || "Its harness asks before it uses tools"}, unless its permissions are set to skip.</p>
      {fixable && automatic && <p className="font-medium">An admin command below would isolate it.</p>}
    </Note>
  );
}

// Card is one radio choice drawn as a card.
function Card({
  value,
  icon: Icon,
  label,
  detail,
  badge,
  disabled,
  tone,
  tip,
  row,
  children,
}: {
  row?: boolean; // one line: icon, words, radio
  value: string;
  icon: LucideIcon;
  label: string;
  detail: ReactNode;
  badge?: string;
  disabled?: boolean;
  tone?: "warn";
  tip?: string; // why it's disabled, on hover
  children?: ReactNode;
}) {
  const radio = (
    <Radio.Root
      value={enc(value)}
      disabled={disabled}
      nativeButton
      render={<button type="button" />}
      className={cn(
        "group/card relative flex h-full w-full flex-col items-start gap-1 rounded-lg border border-border bg-transparent p-3 text-left outline-none transition-colors",
        "hover:bg-muted/50 focus-visible:ring-3 focus-visible:ring-ring/50",
        "data-checked:border-sky-500/70 data-checked:bg-sky-500/10",
        tone === "warn" && "data-checked:border-amber-500/70 data-checked:bg-amber-500/10",
        "data-disabled:pointer-events-none data-disabled:opacity-55",
        row && "py-2",
      )}
    >
      {row ? (
        <span className="flex w-full items-start gap-3">
          <Icon className={cn("mt-0.5 size-4 shrink-0 text-muted-foreground", tone === "warn" && "text-amber-600 dark:text-amber-300")} />
          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className="flex items-center gap-2">
              <span className="text-sm font-medium">{label}</span>
              {badge && <span className="rounded-full bg-muted px-1.5 py-px text-[11px] text-muted-foreground">{badge}</span>}
            </span>
            <span className="text-xs leading-snug text-muted-foreground">{detail}</span>
          </span>
          <Dot />
        </span>
      ) : (
        <>
          <span className="flex w-full items-center gap-2">
            <Icon className={cn("size-4 shrink-0 text-muted-foreground", tone === "warn" && "text-amber-600 dark:text-amber-300")} />
            <span className="text-sm font-medium">{label}</span>
            {badge && <span className="rounded-full bg-muted px-1.5 py-px text-[11px] text-muted-foreground">{badge}</span>}
            <Dot />
          </span>
          <span className="text-xs leading-snug text-muted-foreground">{detail}</span>
        </>
      )}
      {children}
    </Radio.Root>
  );
  if (!tip) return radio;
  return (
    <Tooltip>
      <TooltipTrigger render={<div className="h-full" />}>{radio}</TooltipTrigger>
      <TooltipContent className="max-w-64">{tip}</TooltipContent>
    </Tooltip>
  );
}

function Dot() {
  return (
    <span className="ml-auto flex size-4 shrink-0 items-center justify-center rounded-full border border-border group-data-checked/card:border-sky-500 group-data-checked/card:bg-sky-500">
      <Radio.Indicator className="size-1.5 rounded-full bg-white" />
    </span>
  );
}

// noSandboxLogin says a harness's own login, made in a sandbox, isn't kept.
const noSandboxLogin = (name: string) => `Not yet in a sandbox: ${name}'s own login is kept only without isolation. Reuse a login, forward one, or use an API key.`;

// AuthPicker chooses how the agent logs in, apart from its isolation:
// reuse this machine's login, a short-lived token forwarded from the
// machine you work on, its own login made once in its window, or (in
// settings) an API key reference.
export function AuthPicker({
  machine,
  harness,
  value,
  onChange,
  apiKey,
  onApiKey,
  loaded,
  sandboxed,
}: {
  machine: Machine;
  harness: string;
  value: string;
  sandboxed?: boolean; // it runs isolated: a login made there isn't kept for every harness yet
  onChange: (v: string) => void;
  apiKey?: string;
  onApiKey?: (v: string) => void; // set: offer an API key
  loaded: boolean;
}) {
  const login = loginOf(machine, harness);
  const ask = needsAuth(machine, harness, value, loaded);
  // Some harnesses keep their own login only without isolation, so far
  // (the machine's sandbox_login says which keep it in a sandbox too).
  const h = harnessOf(harness, machine);
  const noOwnLogin = !!sandboxed && !machine.sandbox_login?.[h];
  const NO_SANDBOX_LOGIN = noSandboxLogin((machine.harnesses ?? []).find((c) => c.id === h)?.label ?? h);
  const from = login?.forward_from || here;
  const remote = !!machine.host;
  const fwdTip = login?.can_forward
    ? undefined
    : remote
      ? `${cap(from)} has no login to forward a token from.`
      : `${cap(here)} is where a forwarded token comes from, so there's nothing to forward here: it's for agents on another machine.`;
  const fwdShort = login?.can_forward ? "" : remote ? `Not available: ${from} has no login to forward.` : `Not needed here: ${here} is where forwarded tokens come from.`;
  const reuseValue = value === "reuse" || (login && login.known && !login.here) ? "reuse" : "";
  // The radio value: none while it asks; "" and reuse are one card.
  const radio = ask ? null : value === "" || value === "reuse" ? enc("") : value;
  if (!loaded) return <Loader2 className="size-4 animate-spin text-muted-foreground" />;
  return (
    <div className="space-y-3">
      <LoginStatus login={login} harness={harness} machine={machine} />
      {ask && (
        <p className="flex items-center gap-1.5 text-sm font-medium text-amber-700 dark:text-amber-200">
          <AlertTriangle className="size-4" />
          No login to reuse was found on {machine.host || here}: choose how this agent logs in.
        </p>
      )}
      <RadioGroup value={radio} onValueChange={(v) => onChange(dec(v) === "" ? reuseValue : dec(v))} aria-label="Login" className="grid gap-1.5">
        <Card
          row
          value=""
          icon={Repeat}
          label={`Reuse ${machine.host ? "its" : "this machine's"} login`}
          badge={login && login.known && !login.here && !login.forwarding ? undefined : "default"}
          detail={
            login && login.known && !login.here
              ? login.forwarding
                ? `The short-lived token ${login.forward_from} forwards to ${machine.host || "it"}, as every agent there gets it.`
                : "There's none to reuse yet: it would fail until you log in on this machine."
              : "The login already on the machine it runs on. Nothing is copied."
          }
        />
        <Card
          row
          value="forward"
          icon={Send}
          label={`Short-lived token from ${from}`}
          disabled={!login?.can_forward && value !== "forward"}
          tip={fwdTip}
          detail={
            <>
              Only the access token, never the refresh token. Stored on that machine, it works while {from} is connected and expires within hours.
              {!login?.can_forward && <span className="mt-0.5 block text-amber-700 dark:text-amber-200/80">{fwdShort}</span>}
            </>
          }
        />
        <Card
          row
          value="login"
          icon={LoginIcon}
          label="Log in once in its window"
          disabled={noOwnLogin && value !== "login"}
          tip={noOwnLogin ? NO_SANDBOX_LOGIN : undefined}
          detail={
            <>
              It shows the harness's own login the first time; that login stays with the agent for later starts.
              {noOwnLogin && <span className="mt-0.5 block text-amber-700 dark:text-amber-200/80">{NO_SANDBOX_LOGIN}</span>}
            </>
          }
        />
        {onApiKey && <Card row value="api_key" icon={CredentialsIcon} label="API key" detail="Billed to an API key of its model's provider, read from where you keep it each start." />}
      </RadioGroup>
      {value === "api_key" && onApiKey && (
        <div className="space-y-1">
          <Input
            value={apiKey ?? ""}
            onChange={(e) => onApiKey(e.target.value)}
            placeholder="keychain:anthropic-key"
            className="font-mono text-xs"
            aria-label="Where the API key is kept"
            aria-invalid={!!keyRefProblem(apiKey ?? "")}
            autoComplete="off"
            spellCheck={false}
          />
          <p className={cn("text-xs", keyRefProblem(apiKey ?? "") ? "text-red-600 dark:text-red-300" : "text-muted-foreground")}>
            {keyRefProblem(apiKey ?? "") || "Where the key is kept: keychain:<service>, env:<VAR> or file:<path>. The key itself never goes here or in mesh.yaml."}
          </p>
        </div>
      )}
    </div>
  );
}

// keyRefProblem says why an API key reference won't do ("" = it will).
export function keyRefProblem(s: string): string {
  const v = s.trim();
  if (!v) return "Say where the key is kept, such as keychain:anthropic-key.";
  if (/^sk-/i.test(v) || (!v.includes(":") && v.length > 30)) return "That looks like the key itself: write where it's kept instead, such as keychain:anthropic-key.";
  if (!/^(keychain|env|file):.+/.test(v)) return "Write keychain:<service>, env:<VAR> or file:<path>.";
  return "";
}

function LoginStatus({ login, harness, machine }: { login?: Login; harness: string; machine: Machine }) {
  const name = (machine.harnesses ?? []).find((h) => h.id === harnessOf(harness, machine))?.label ?? harnessOf(harness, machine);
  if (!login)
    return (
      <p className="flex items-center gap-2 text-xs text-muted-foreground">
        <CircleHelp className="size-4 shrink-0" /> agentyard doesn't check {name}'s login on {machine.host || here}.
      </p>
    );
  return (
    <div
      className={cn(
        "flex items-start gap-2 rounded-lg border px-2.5 py-2 text-xs",
        login.here ? "border-emerald-500/30 bg-emerald-500/5" : !login.known ? "border-border bg-muted/40" : "border-amber-500/40 bg-amber-500/10",
      )}
    >
      {login.here ? (
        <CheckCircle2 className="size-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
      ) : !login.known ? (
        <CircleHelp className="size-4 shrink-0 text-muted-foreground" />
      ) : (
        <AlertTriangle className="size-4 shrink-0 text-amber-600 dark:text-amber-300" />
      )}
      <span className="select-text">
        <span className="font-medium">{name}:</span> {login.detail || (login.here ? "a login agents reuse" : "no login yet")}
      </span>
    </div>
  );
}

// HarnessSelect chooses the coding agent: the machine's harnesses, those
// it can't run disabled with why.
export function HarnessSelect({ machine, value, onChange }: { machine: Machine; value: string; onChange: (v: string) => void }) {
  const hs = machine.harnesses ?? [];
  const def = hs.find((h) => h.id === machine.default_harness)?.label ?? "Claude Code";
  const opts: Opt[] = [
    { value: "", label: "Default", detail: `the project's or mesh's choice, else ${def}`, icon: Sparkles },
    ...hs.map((h) => ({ value: h.id, label: h.label, detail: h.detail, icon: HarnessIcon, disabled: !h.available && h.id !== value, why: h.why })),
  ];
  return <OptionSelect value={value} onChange={onChange} options={opts} label="Agent" />;
}

// ModelPicker chooses the model: the harness's own default, or another.
// Its last choice asks the harness on the agent's machine which models it
// can use, now, with the login there (so one made since shows); any other
// ID can be typed.
export function ModelPicker({ host, machine, harness, value, onChange }: { host: string; machine: Machine; harness: string; value: string; onChange: (v: string) => void }) {
  const h = harnessOf(harness, machine);
  const name = machine.harnesses?.find((x) => x.id === h)?.label ?? "the agent";
  const [asked, setAsked] = useState<{ key: string; models: Choice[] } | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<{ key: string; text: string } | null>(null);
  const key = host + "\u0000" + h;
  const models = asked?.key === key ? asked.models : null;
  const ask = () => {
    setBusy(true);
    setErr(null);
    Svc.Models(host, h)
      .then((ms) => setAsked({ key, models: ms ?? [] }))
      .catch((e) => setErr({ key, text: errText(e) }))
      .finally(() => setBusy(false));
  };
  const opts: Opt[] = [{ value: "", label: "Default", detail: `${name}'s own default` }, ...(models ?? []).map((c) => ({ value: c.id, label: c.label, detail: c.detail }))];
  const where = host ? `on ${host}` : "on this machine";
  const action: ComboAction = {
    label: busy ? `Asking ${name}…` : models ? `Ask ${name} again` : "Choose another model…",
    detail: models ? `${models.length} listed by ${name} ${where}, with its login there` : `lists the models ${name} ${where} can use with its login`,
    busy,
    error: err?.key === key ? err.text : undefined,
    icon: models ? RotateCw : ListPlus,
    onSelect: ask,
  };
  return <Combo value={value} onChange={onChange} options={opts} mono search="Search, or type a model ID…" label="Model" action={action} check={(v) => (/\s/.test(v) ? "A model ID has no spaces." : "")} />;
}

// HarnessNeedsVM warns when the harness can't run without isolation.
export function harnessNeedsVM(m: Machine, harness: string, iso: string): string {
  const eff = isolationOf(m, iso);
  if ((eff !== "none" && eff !== "devcontainer" && eff !== "gvisor") || (m.runs?.[harnessOf(harness, m)] ?? []).includes(eff)) return "";
  const h = (m.harnesses ?? []).find((x) => x.id === harnessOf(harness, m));
  const how = eff === "none" ? "with no isolation" : eff === "gvisor" ? "in a gVisor sandbox" : "in a dev container";
  return `${h?.label ?? harness} runs only in a microVM so far: ${how} it won't start.`;
}

function cap(s: string): string {
  return s ? s[0].toUpperCase() + s.slice(1) : s;
}
