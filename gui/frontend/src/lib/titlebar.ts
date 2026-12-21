// The room the window's own buttons take at the top of the page, as the
// window is now (gui/titlebar.go): macOS's, over the page, and none in
// full screen or under a system title bar. It's kept in CSS variables on
// the root, --titlebar-left, --titlebar-right and --titlebar-height, which
// index.css lays the top bar out with. The page asks on load and on every
// resize (its zoom changes its size, and the buttons' room in CSS pixels
// with it); the app pushes "titlebar" on full screen and the like.
import { useSyncExternalStore } from "react";
import { Svc, on } from "./api";

export interface TitleBar {
  left: number;
  right: number;
  height: number;
}

let now: TitleBar = { left: 0, right: 0, height: 0 };
const subs = new Set<() => void>();

function apply(t: TitleBar) {
  if (t.left === now.left && t.right === now.right && t.height === now.height) return;
  now = { left: t.left, right: t.right, height: t.height };
  const s = document.documentElement.style;
  s.setProperty("--titlebar-left", `${now.left}px`);
  s.setProperty("--titlebar-right", `${now.right}px`);
  s.setProperty("--titlebar-height", `${now.height}px`);
  subs.forEach((f) => f());
}

// watchTitleBar keeps the variables up to date. Its promise settles once
// the first answer is in (or after a second without one), so the first
// frame is laid out for the window as it is.
export function watchTitleBar(): Promise<void> {
  // A push is newer than any answer to a question asked before it.
  let pushes = 0;
  const ask = () => {
    const at = pushes;
    return Svc.TitleBar()
      .then((t) => {
        if (t && at === pushes) apply(t);
      })
      .catch(() => {});
  };
  on<TitleBar>("titlebar", (t) => {
    pushes++;
    apply(t);
  });
  let frame = 0;
  window.addEventListener("resize", () => {
    cancelAnimationFrame(frame);
    frame = requestAnimationFrame(() => void ask());
  });
  return Promise.race([ask(), new Promise<void>((r) => setTimeout(r, 1000))]);
}

// useTitleBar is the room the window's buttons take, for a layout that
// changes with it beyond what CSS does.
export function useTitleBar(): TitleBar {
  return useSyncExternalStore(
    (f) => {
      subs.add(f);
      return () => subs.delete(f);
    },
    () => now,
  );
}
