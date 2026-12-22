// A download's progress, as the daemon's ticks report it (internal/progress
// Counter: ProgressEvent.bytes on an "info" event, a few a second at most).
import type { ProgressEvent } from "./api";

export interface Bytes {
  done: number;
  total: number; // 0: not known (an indeterminate bar, never a guessed percentage)
}

// isTick says whether e is a download's progress rather than a step.
export function isTick(e: ProgressEvent): boolean {
  return !!e.bytes && e.status === "info";
}

// percent is how far b is, 0–100, or null when its size isn't known.
export function percent(b: Bytes | null | undefined): number | null {
  if (!b || b.total <= 0) return null;
  return Math.min(100, (Math.min(b.done, b.total) * 100) / b.total);
}

// size is a byte count for people, as internal/progress.Size says it.
export function size(n: number): string {
  if (n < 1e3) return `${n} B`;
  if (n < 1e6) return `${Math.round(n / 1e3)} kB`;
  if (n < 1e9) return `${(n / 1e6).toFixed(1)} MB`;
  return `${(n / 1e9).toFixed(2)} GB`;
}

function short(s: number): string {
  if (s < 10) return `${s.toFixed(1)}s`;
  if (s < 60) return `${Math.round(s)}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m${String(Math.round(s) % 60).padStart(2, "0")}s`;
  return `${Math.floor(s / 3600)}h${String(Math.round(s / 60) % 60).padStart(2, "0")}m`;
}

// bytesLine is "34.2 MB of 61.0 MB · 4.1 MB/s · 7s left", or with no
// total "34.2 MB · 4.1 MB/s" (rate in bytes a second, 0: not yet known).
export function bytesLine(b: Bytes, rate = 0): string {
  let s = size(b.done);
  if (b.total > 0) s += ` of ${size(b.total)}`;
  if (rate > 0) {
    s += ` · ${size(Math.round(rate))}/s`;
    if (b.total > b.done) s += ` · ${short((b.total - b.done) / rate)} left`;
  }
  return s;
}

// Rate is a download's speed over its last few seconds of ticks
// (internal/progress.Rate).
export class Rate {
  private samples: { t: number; done: number }[] = [];
  add(t: number, done: number): number {
    const n = this.samples.length;
    if (n > 0 && done < this.samples[n - 1].done) this.samples = [];
    this.samples.push({ t, done });
    while (this.samples.length > 2 && t - this.samples[1].t >= 5000) this.samples.shift();
    const first = this.samples[0];
    const dt = (t - first.t) / 1000;
    return dt < 1 ? 0 : (done - first.done) / dt;
  }
}

// rates are the downloads' speeds by agent and step, for the events the
// store keeps.
const rates = new Map<string, Rate>();

// withRate is tick e with its download's rate worked out (e.rate); a step
// event forgets its step's.
export function withRate(e: ProgressEvent): ProgressEvent {
  const k = `${e.agent}\u0000${e.step}`;
  if (!isTick(e)) {
    rates.delete(k);
    return e;
  }
  let r = rates.get(k);
  if (!r) rates.set(k, (r = new Rate()));
  return { ...e, rate: r.add(new Date(e.time).getTime(), e.bytes!.done) };
}
