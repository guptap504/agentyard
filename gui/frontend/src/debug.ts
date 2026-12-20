// Test hooks, loaded only outside production builds (main.tsx): with
// gui/debug.go (go build -tags debug) a shell can evaluate JS in the
// window and read the app's state. See gui/README.md.
import { Events, Window } from "@wailsio/runtime";
import * as store from "./lib/store";
import { describeTerminals, termHost } from "./components/TermArea";
import { Svc } from "./lib/api";
import { act } from "./lib/act";
import * as widget from "./term/widget";

const w = window as any;
const errors: string[] = (w.__smErrors ??= []);
const focusLog: string[] = [];

w.__smReply = (id: string, value: string) => Events.Emit("debug-reply", { id, value });
w.__sm = store;
w.__smTerms = describeTerminals;
w.__smHost = termHost;
w.__smSvc = Svc;
w.__smAct = act;
w.__smEvents = Events;
w.__smWindow = Window;
w.__smFocusLog = focusLog;
w.__smLostContexts = () => widget.lostContexts;

window.addEventListener("error", (e) => errors.push(e.message + "\n" + String(e.error?.stack ?? "")));
window.addEventListener("unhandledrejection", (e) => errors.push("rejection: " + String(e.reason?.stack ?? e.reason)));
document.addEventListener("focusin", (e) => {
  const t = e.target as HTMLElement;
  focusLog.push(t.tagName + "." + String(t.className || "").slice(0, 40));
  if (focusLog.length > 30) focusLog.shift();
});
