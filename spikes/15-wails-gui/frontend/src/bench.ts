// The P15 bench, run in the real app window when WAILSGUI_BENCH is set.
// It needs a session "sm-p15-bench" with windows "echo" (raw cat), "sh"
// (a shell) and "w1", "w2" (shells with some output), and $P15_BIG (a file
// to cat) named in WAILSGUI_BENCH as "all:<path>".
import * as Mesh from "../bindings/github.com/guptap504/agentyard/spikes/wailsgui/mesh";
import type { Config } from "../bindings/github.com/guptap504/agentyard/spikes/wailsgui/models";
import { TermHost } from "@/term/host";
import { themes, type WidgetKind } from "@/term/widget";
import type { Transport } from "@/term/conn";

const raf = () => new Promise<number>((r) => requestAnimationFrame(r));
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const dec = new TextDecoder();

function pct(xs: number[], p: number) {
  const s = [...xs].sort((a, b) => a - b);
  return +s[Math.min(s.length - 1, Math.floor((p / 100) * s.length))].toFixed(2);
}
const summary = (xs: number[]) => ({ n: xs.length, p50: pct(xs, 50), p90: pct(xs, 90), p99: pct(xs, 99), max: pct(xs, 100) });

// probe watches a connection's bytes: arrival and parse.
class Probe {
  onBytes?: (s: string, t: number, n: number) => void;
  onParsed?: (s: string, t: number) => void;
  hooks = () => ({
    onBytes: (b: Uint8Array, t: number) => this.onBytes?.(dec.decode(b), t, b.length),
    onParsed: (b: Uint8Array, t: number) => this.onParsed?.(dec.decode(b), t),
  });
}

async function findSession() {
  const a = (await Mesh.Agents()) ?? [];
  const s = a.find((x) => x.label === "sm-p15-bench");
  if (!s) throw new Error("no sm-p15-bench session");
  const win = (l: string) => s.windows?.find((w) => w.label === l)?.id ?? "";
  return { sid: s.id, echo: win("echo"), sh: win("sh"), w1: win("w1"), w2: win("w2") };
}

async function latency(h: TermHost, p: Probe, sid: string, win: string, n: number) {
  await h.show(sid, win);
  await sleep(300);
  const recv: number[] = [], parsed: number[] = [], painted: number[] = [];
  const chars = "abcdefghijklmnopqrstuvwxyz";
  for (let i = 0; i < n; i++) {
    const c = chars[i % chars.length];
    const t0 = performance.now();
    const got = new Promise<void>((resolve) => {
      p.onBytes = (s, t) => { if (s.includes(c)) recv.push(t - t0); };
      p.onParsed = async (s, t) => {
        if (!s.includes(c)) return;
        parsed.push(t - t0);
        p.onParsed = undefined;
        await raf();
        painted.push(performance.now() - t0);
        resolve();
      };
    });
    h.send(c);
    await Promise.race([got, sleep(2000)]);
    await sleep(5);
  }
  p.onBytes = p.onParsed = undefined;
  return { recv: summary(recv), parsed: summary(parsed), painted: summary(painted) };
}

async function throughput(h: TermHost, p: Probe, sid: string, win: string, cmd: string) {
  await h.show(sid, win);
  await sleep(500);
  h.send("clear\r");
  await sleep(500);
  let bytes = 0, tail = "", t1 = 0;
  const t0 = performance.now();
  const done = new Promise<void>((resolve) => {
    p.onBytes = (_s, _t, n) => { bytes += n; };
    p.onParsed = (s, t) => {
      const x = tail + s;
      if (x.includes("__END__")) { t1 = t; resolve(); }
      tail = x.slice(-16);
    };
  });
  h.send(cmd + '; echo __EN""D__\r');
  await Promise.race([done, sleep(120000)]);
  p.onBytes = p.onParsed = undefined;
  const ms = (t1 || performance.now()) - t0;
  return { ms: +ms.toFixed(1), bytes, mb_s: +(bytes / 1e6 / (ms / 1000)).toFixed(2), timeout: !t1 };
}

async function switching(h: TermHost, sid: string, a: string, b: string, n: number) {
  const first = [(await h.show(sid, a)).ms, (await h.show(sid, b)).ms];
  const again: number[] = [];
  for (let i = 0; i < n; i++) {
    again.push((await h.show(sid, i % 2 ? b : a)).ms);
    await sleep(50);
  }
  return { first_open: first.map((x) => +x.toFixed(1)), switch: summary(again) };
}

export async function runBench(cfg: Config, appHost: TermHost, _set: any) {
  const [, big] = (cfg.bench || "").split(":");
  const root = appHost.root;
  appHost.dispose();
  await sleep(1500);
  const s = await findSession();
  const report = (r: object) => Mesh.Report(JSON.stringify(r));
  const only = (window as any).__p15only as string | undefined;
  for (const widget of ["ghostty", "xterm"] as WidgetKind[]) {
    for (const transport of ["stream", "events"] as Transport[]) {
      const tag = `${widget}/${transport}`;
      if (only && only !== tag) continue;
      const p = new Probe();
      const h = new TermHost(root, { kind: widget, transport, mode: "keep", theme: themes.dark, isAppKey: () => false, hooks: p.hooks });
      await report({ tag, step: "latency", ...(await latency(h, p, s.sid, s.echo, 200)) });
      if (big) await report({ tag, step: "cat-big", ...(await throughput(h, p, s.sid, s.sh, `cat ${big}`)) });
      await report({ tag, step: "yes-200k", ...(await throughput(h, p, s.sid, s.sh, "yes | head -n 200000")) });
      h.dispose();
      await sleep(500);
      for (const mode of ["keep", "repaint"] as const) {
        const hs = new TermHost(root, { kind: widget, transport, mode, theme: themes.dark, isAppKey: () => false });
        await report({ tag, step: `switch-${mode}`, ...(await switching(hs, s.sid, s.w1, s.w2, 20)) });
        hs.dispose();
        await sleep(500);
      }
    }
  }
  await report({ step: "done" });
  if (!(window as any).__p15stay) Mesh.Quit();
}
