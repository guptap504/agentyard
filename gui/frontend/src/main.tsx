import React from "react";
import ReactDOM from "react-dom/client";
import "@fontsource-variable/geist-mono";
import "./index.css";
import App from "./App";
import { Svc, isMac } from "./lib/api";

if (import.meta.env.MODE !== "production") import("./debug");

// Dark by default: the terminal is dark either way (see term/widget.ts).
document.documentElement.classList.add("dark");
// The platform, for CSS: macOS's top bar lines up with its window buttons.
document.documentElement.dataset.platform = isMac ? "mac" : "other";
// A double-click on the top bar (index.html catches it): what macOS's
// title bar setting says, Fill included.
window.addEventListener("titlebar-dblclick", () => void Svc.TitleBarDoubleClick().catch(() => {}));

ReactDOM.createRoot(document.getElementById("root") as HTMLElement, {
  // Boundary (components/Boundary.tsx) catches a part's crash; this is
  // for one outside every boundary.
  onUncaughtError: (e: any, info) => {
    console.error(e, info.componentStack);
    ((window as any).__smErrors ??= []).push(String(e?.message ?? e) + "\n" + String(e?.stack ?? "") + "\n" + info.componentStack);
  },
}).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
