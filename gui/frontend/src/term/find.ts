// FindBar is the terminal's find (⌘F): a field over the terminal on
// screen that highlights matches in its history and screen. Enter goes to
// the next match, Shift+Enter the previous, Esc closes it.
import type { TermWidget } from "./widget";

export class FindBar {
  private bar: HTMLDivElement;
  private input: HTMLInputElement;
  private count: HTMLSpanElement;
  private target: TermWidget | null = null;
  private hooked = new WeakSet<TermWidget>();

  constructor(
    root: HTMLElement,
    private current: () => TermWidget | null,
  ) {
    this.bar = document.createElement("div");
    this.bar.className = "term-find";
    this.bar.hidden = true;
    this.input = document.createElement("input");
    this.input.type = "search";
    this.input.placeholder = "Find";
    this.input.spellcheck = false;
    this.input.setAttribute("aria-label", "Find in the terminal");
    this.count = document.createElement("span");
    this.count.className = "term-find-count";
    const button = (text: string, title: string, run: () => void) => {
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = text;
      b.title = title;
      b.setAttribute("aria-label", title);
      b.addEventListener("mousedown", (e) => e.preventDefault()); // keep the field focused
      b.addEventListener("click", run);
      return b;
    };
    this.bar.append(
      this.input,
      this.count,
      button("↑", "Previous match (Shift+Enter)", () => this.target?.findPrevious()),
      button("↓", "Next match (Enter)", () => this.target?.findNext()),
      button("✕", "Close (Esc)", () => this.close(true)),
    );
    this.input.addEventListener("input", () => this.target?.find(this.input.value));
    this.input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        if (e.shiftKey) this.target?.findPrevious();
        else this.target?.findNext();
      } else if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        this.close(true);
      }
    });
    root.appendChild(this.bar);
  }

  open() {
    const w = this.current();
    if (!w) return;
    if (this.target !== w) {
      this.target?.find("");
      this.target = w;
      if (!this.hooked.has(w)) {
        this.hooked.add(w);
        w.onFind((n, i, searching) => {
          if (this.target === w) this.show(n, i, searching);
        });
      }
      if (this.input.value) w.find(this.input.value);
    }
    this.bar.hidden = false;
    this.input.focus();
    this.input.select();
  }

  // close hides the bar and clears the highlights; refocus puts the
  // keyboard back in the terminal.
  close(refocus: boolean) {
    if (this.bar.hidden) return;
    this.bar.hidden = true;
    this.target?.find("");
    const t = this.target;
    this.target = null;
    this.count.textContent = "";
    if (refocus) t?.focus();
  }

  private show(n: number, i: number, searching: boolean) {
    const of = `${i + 1} of ${n}${n >= 10000 ? "+" : searching ? "…" : ""}`;
    this.count.textContent = !this.input.value ? "" : n > 0 ? of : searching ? "Searching…" : "No matches";
  }

  dispose() {
    this.bar.remove();
  }
}
