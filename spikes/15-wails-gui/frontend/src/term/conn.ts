// A TermConn ties one widget to one Rex window through the Go service, by
// either transport: Wails events (base64 in evaluateJavaScript, input by
// bound calls) or a Wails Stream (binary frames over the asset server,
// input on the same stream).
import { Events, Stream } from "@wailsio/runtime";
import * as Mesh from "../../bindings/github.com/guptap504/agentyard/spikes/wailsgui/mesh";
import type { TermWidget } from "./widget";

export type Transport = "stream" | "events";

const enc = new TextEncoder();

export interface ConnHooks {
  onBytes?: (b: Uint8Array, t: number) => void; // every chunk as it arrives
  onParsed?: (b: Uint8Array, t: number) => void; // after the widget parsed it
  onEnd?: (reason: string) => void;
}

export class TermConn {
  id = "";
  ended = false;
  bytes = 0;
  firstPaintMs = 0; // from start() to the first chunk parsed
  private stream?: any;
  private offEvents?: () => void;
  private offEnd?: () => void;
  private queue = "";
  private inFlight = false;
  private ro?: ResizeObserver;
  private started = 0;

  constructor(
    public widget: TermWidget,
    public sid: string,
    public window: string,
    public transport: Transport,
    public hooks: ConnHooks = {},
  ) {}

  async start(el: HTMLElement, clear: boolean) {
    this.started = performance.now();
    this.widget.fit();
    const { cols, rows } = this.widget.size();
    this.id = await Mesh.Open(this.sid, this.window, cols, rows, this.transport, clear);
    this.offEnd = Events.On("term-end", (ev: any) => {
      if (ev.data?.id === this.id) {
        this.ended = true;
        this.hooks.onEnd?.(ev.data.reason);
      }
    });
    const deliver = (b: Uint8Array) => {
      const t = performance.now();
      this.bytes += b.length;
      this.hooks.onBytes?.(b, t);
      this.widget.write(b, () => {
        if (!this.firstPaintMs) this.firstPaintMs = performance.now() - this.started;
        this.hooks.onParsed?.(b, performance.now());
      });
    };
    if (this.transport === "stream") {
      const s = Stream("term");
      this.stream = s;
      s.binaryType = "arraybuffer";
      s.onopen = () => s.send(JSON.stringify({ id: this.id }));
      s.onmessage = (ev: MessageEvent) => deliver(new Uint8Array(ev.data as ArrayBuffer));
    } else {
      this.offEvents = Events.On(("term:" + this.id) as any, (ev: any) => deliver(b64(ev.data as string)));
      Mesh.Ready(this.id);
    }
    this.widget.onData((d) => this.send(d));
    this.widget.onResize((c, r) => Mesh.Resize(this.id, c, r));
    this.ro = new ResizeObserver(() => this.widget.fit());
    this.ro.observe(el);
  }

  // send types into the window. On events, one bound call at a time, so
  // keys never overtake each other (each call runs on its own goroutine).
  send(d: string) {
    (window as any).__p15?.keys.push(JSON.stringify(d));
    if (!this.id || this.ended) return;
    if (this.transport === "stream") {
      if (this.stream?.readyState === 1) this.stream.send(enc.encode(d));
      return;
    }
    this.queue += d;
    this.pump();
  }

  private async pump() {
    if (this.inFlight || !this.queue) return;
    this.inFlight = true;
    const d = this.queue;
    this.queue = "";
    try {
      await Mesh.Input(this.id, d);
    } finally {
      this.inFlight = false;
      if (this.queue) this.pump();
    }
  }

  close() {
    this.ro?.disconnect();
    this.offEvents?.();
    this.offEnd?.();
    try { this.stream?.close(); } catch { /* gone */ }
    if (this.id) Mesh.Close(this.id);
    this.ended = true;
  }
}

function b64(s: string): Uint8Array {
  // Uint8Array.fromBase64 where WebKit has it; atob otherwise.
  const f = (Uint8Array as any).fromBase64;
  if (f) return f(s);
  const bin = atob(s);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}
