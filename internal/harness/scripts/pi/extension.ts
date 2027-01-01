// agentyard's extension for pi, written by agentyard at every start (edits
// here are overwritten). It does three things and nothing else:
//
//   - reports pi's events to agentyard, each as one
//     `agentyard guest hook --harness pi <event>` run, in order;
//   - adds agentyard's brief (who this agent is, its peers) to the
//     conversation with the next prompt, as context the user doesn't see;
//   - when the agent's permissions say so, asks before a tool runs (pi has
//     no permission prompts of its own), or only before it edits a file
//     outside the project.
//
// Its timers never keep pi alive, and a hook that hangs is killed.
import { spawn } from "node:child_process";
import { homedir, tmpdir } from "node:os";
import { isAbsolute, join, relative, resolve } from "node:path";

const AGENTYARD: string = __AGENTYARD__;
const ASK: boolean = __ASK__;
const AUTO: boolean = __AUTO__; // ask only about edits elsewhere
const ALLOW: string[] = __ALLOW__;

// Tools that only read: never asked about.
const READS = new Set(["read", "grep", "find", "ls"]);
const EDITS = new Set(["edit", "write"]);
const HOOK_MS = 5000; // a hook run that takes longer is killed
const START_MS = 30000; // session_start's: a busy machine is slowest then, and nothing else says it
const BRIEF_MS = 3000; // how long a prompt waits for the brief

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => {
    const t: any = setTimeout(resolve, ms);
    t.unref?.();
  });
}

function glob(pattern: string, s: string): boolean {
  const re = pattern.replace(/[.+^${}()|[\]\\]/g, "\\$&").replace(/\*/g, ".*").replace(/\?/g, ".");
  return new RegExp("^" + re + "$", "s").test(s);
}

// allowed reports whether the spec's allow list lets a tool call run
// without asking: "Name" allows every call of the tool, "Name(pattern)"
// those whose command (bash) or path matches the pattern.
function allowed(name: string, input: any): boolean {
  for (const entry of ALLOW) {
    const m = entry.match(/^([^(]+)(?:\((.*)\))?$/);
    if (!m || m[1].trim().toLowerCase() !== name.toLowerCase()) continue;
    if (m[2] === undefined || m[2] === "*") return true;
    const what = String(input?.command ?? input?.path ?? input?.file_path ?? "");
    if (glob(m[2], what)) return true;
  }
  return false;
}

// elsewhere reports whether an edit is to a file outside the project (and the
// temporary folders): a help against mistakes, not a wall, as a command may
// write anywhere.
function elsewhere(name: string, input: any, project: string): boolean {
  if (!EDITS.has(name.toLowerCase())) return false;
  let to = String(input?.path ?? input?.file_path ?? "").replace(/^@/, "");
  if (to === "~" || /^~[\\/]/.test(to)) to = join(homedir(), to.slice(1));
  to = resolve(project, to);
  return ![project, tmpdir(), "/tmp"].some((dir) => {
    const rel = relative(dir, to);
    return rel !== ".." && !/^\.\.[\\/]/.test(rel) && !isAbsolute(rel);
  });
}

function summary(input: any): string {
  const s = input?.command ?? input?.path ?? input?.file_path ?? JSON.stringify(input ?? {});
  const t = String(s);
  return t.length > 300 ? t.slice(0, 300) + "…" : t;
}

export default function agentyard(pi: any) {
  let queue: Promise<unknown> = Promise.resolve();
  let brief = "";
  let outcome = "completed";
  let error = "";

  // hook runs one agentyard hook after every earlier one, so agentyard sees
  // them in order; reply gets what it printed.
  function hook(event: string, input: Record<string, unknown> = {}, reply?: (out: string) => void): Promise<void> {
    const run = queue.then(
      () =>
        new Promise<void>((resolve) => {
          let out = "";
          let done = false;
          let child: any;
          let timer: any;
          const finish = () => {
            if (done) return;
            done = true;
            clearTimeout(timer);
            if (reply && out.trim()) reply(out.trim());
            resolve();
          };
          try {
            child = spawn(AGENTYARD, ["guest", "hook", "--harness", "pi", event], { stdio: ["pipe", "pipe", "ignore"], windowsHide: true });
          } catch {
            resolve();
            return;
          }
          timer = setTimeout(() => {
            try {
              child.kill();
            } catch {}
            finish();
          }, event === "session_start" ? START_MS : HOOK_MS);
          timer.unref?.();
          child.stdout?.on("data", (d: any) => {
            out += d;
          });
          child.on("error", finish);
          child.on("close", finish);
          child.stdin?.on("error", () => {});
          child.stdin?.end(JSON.stringify({ hook_event_name: event, ...input }));
        }),
    );
    queue = run.catch(() => {});
    return run;
  }
  const takeBrief = (out: string) => {
    brief = out;
  };

  pi.on("session_start", (ev: any) => {
    brief = "";
    hook("session_start", { reason: ev?.reason ?? "" }, takeBrief);
  });
  pi.on("input", (ev: any) => {
    // A changed brief (the peers changed) comes back with the prompt.
    hook("input", { text: ev?.text ?? "", source: ev?.source ?? "", streaming: ev?.streamingBehavior ?? "" }, takeBrief);
  });
  pi.on("before_agent_start", async () => {
    await Promise.race([queue, sleep(BRIEF_MS)]);
    if (!brief) return;
    const content = brief;
    brief = "";
    return { message: { customType: "agentyard-brief", content, display: false } };
  });
  pi.on("agent_start", () => {
    outcome = "completed";
    error = "";
    hook("agent_start");
  });
  pi.on("turn_end", (ev: any) => {
    if (ev?.outcome === "error" || ev?.outcome === "aborted") {
      outcome = ev.outcome;
      error = String(ev?.message?.errorMessage ?? "");
    }
  });
  pi.on("agent_settled", (ev: any) => {
    hook("agent_settled", { aborted: !!ev?.aborted, outcome, error });
  });
  pi.on("tool_execution_start", (ev: any) => {
    hook("tool_execution_start", { toolName: ev?.toolName ?? "", toolCallId: ev?.toolCallId ?? "", nested: !!ev?.parentToolCallId });
  });
  pi.on("tool_execution_end", (ev: any) => {
    hook("tool_execution_end", { toolName: ev?.toolName ?? "", toolCallId: ev?.toolCallId ?? "", isError: !!ev?.isError, nested: !!ev?.parentToolCallId });
  });
  pi.on("ui_prompt_start", (ev: any) => {
    hook("ui_prompt_start", { kind: ev?.kind ?? "", title: ev?.title ?? "" });
  });
  pi.on("ui_prompt_end", () => {
    hook("ui_prompt_end");
  });
  pi.on("session_compact", (ev: any) => {
    hook("session_compact", { reason: ev?.reason ?? "" });
  });
  pi.on("session_shutdown", async (ev: any) => {
    await Promise.race([hook("session_shutdown", { reason: ev?.reason ?? "" }), sleep(1500)]);
  });

  if (ASK) {
    pi.on("tool_call", async (ev: any, ctx: any) => {
      const name = String(ev?.toolName ?? "");
      if (READS.has(name.toLowerCase()) || name.startsWith("mcp__agentyard__") || allowed(name, ev?.input)) return;
      if (AUTO && !elsewhere(name, ev?.input, String(ctx?.cwd ?? process.cwd()))) return;
      if (!ctx?.hasUI) return { block: true, reason: "agentyard: this agent asks before tools run, and there is no one to ask" };
      const ok = await ctx.ui.confirm(`Allow ${name}?`, summary(ev?.input));
      if (!ok) return { block: true, reason: "denied by the user" };
    });
  }
}
