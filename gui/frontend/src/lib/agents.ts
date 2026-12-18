// How agents look: state colours and words, grouping by host, ordering.
import type { Agent } from "./api";

export type Tone = "blocked" | "working" | "idle" | "starting" | "error" | "stopped" | "unknown";

export function tone(a: Agent): Tone {
  switch (a.state) {
    case "blocked":
      return "blocked";
    case "working":
    case "waiting": // background tasks will start a turn by themselves
      return "working";
    case "idle":
      return "idle";
    case "starting":
    case "building":
      return "starting";
    case "error":
      return "error";
    case "stopped":
      return "stopped";
    default:
      return "unknown";
  }
}

// dot is the Tailwind classes of an agent's state dot.
export const dot: Record<Tone, string> = {
  blocked: "bg-amber-400 shadow-[0_0_0_3px] shadow-amber-400/20 animate-pulse",
  working: "bg-emerald-400 shadow-[0_0_0_3px] shadow-emerald-400/20",
  idle: "bg-zinc-400",
  starting: "bg-sky-400 animate-pulse",
  error: "bg-red-500",
  stopped: "border border-zinc-500 bg-transparent",
  unknown: "bg-zinc-600",
};

export const toneText: Record<Tone, string> = {
  blocked: "text-amber-400",
  working: "text-emerald-400",
  idle: "text-muted-foreground",
  starting: "text-sky-400",
  error: "text-red-400",
  stopped: "text-muted-foreground",
  unknown: "text-muted-foreground",
};

// status is the short word beside an agent's name.
export function status(a: Agent): string {
  if (a.state === "blocked" && a.state_reason) return reasonWord(a.state_reason);
  return a.state;
}

function reasonWord(r: string): string {
  switch (r) {
    case "start_dialog":
      return "a dialog";
    case "no_input_box":
      return "no input box";
    default:
      return "blocked";
  }
}

export function inboxCount(a: Agent): number {
  const i = a.inbox;
  return i ? i.queued + i.awaiting_accept + i.awaiting_approval : 0;
}

// needsYou is whether an agent waits for you: blocked, or holding tasks
// for your accept or approval.
export function needsYou(a: Agent): boolean {
  return a.attention !== "";
}

export function hostOf(a: Agent): string {
  return a.host ?? "";
}

// groups splits agents by host, this machine first, mesh order within.
export function groups(agents: Agent[]): { host: string; agents: Agent[] }[] {
  const by = new Map<string, Agent[]>();
  for (const a of agents) {
    if (a.kind === "worker") continue; // workers live in their project's session
    const h = hostOf(a);
    if (!by.has(h)) by.set(h, []);
    by.get(h)!.push(a);
  }
  const out = [...by.entries()].map(([host, agents]) => ({ host, agents }));
  out.sort((x, y) => (x.host === "" ? -1 : y.host === "" ? 1 : x.host.localeCompare(y.host)));
  return out;
}

// local agents the app can show terminals for.
export function local(a: Agent): boolean {
  return hostOf(a) === "" && a.kind !== "worker";
}
