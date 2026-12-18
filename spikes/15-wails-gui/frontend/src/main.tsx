import React from "react";
import ReactDOM from "react-dom/client";
import "./index.css";
import App from "./App";

const errors: string[] = [];
(window as any).__p15errors = errors;
window.addEventListener("error", (e) => errors.push(String(e.error?.stack ?? e.message)));
window.addEventListener("unhandledrejection", (e) => errors.push("rejection: " + String(e.reason?.stack ?? e.reason)));

ReactDOM.createRoot(document.getElementById("root") as HTMLElement, {
  onUncaughtError: (e: any, info) => errors.push(String(e?.stack ?? e) + "\n" + info.componentStack),
}).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
