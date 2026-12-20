// act runs a service call for a button. Only its failure is a toast, in
// words: what it did shows where it happened (the agent's state, the
// list) and in Activity. done is kept for callers' wording, unused here.
import { toast } from "sonner";
import { errText } from "./api";

// Notifications are for what needs you: an error, an agent that's
// blocked or failed, a task held for your approval. Everything else is
// in Activity.
export async function act<T>(what: string, fn: () => Promise<T>, _done?: (r: T) => string | void): Promise<T | undefined> {
  const id = "act:" + what;
  try {
    return await fn();
  } catch (e) {
    const text = errText(e);
    // An error stays until closed, its text can be selected, and Copy
    // takes all of it (to paste into an issue or a terminal).
    toast.error(what + " failed", {
      id,
      description: text,
      duration: Infinity,
      action: { label: "Copy", onClick: (ev) => (ev.preventDefault(), copyText(`${what} failed: ${text}`)) },
    });
    return undefined;
  }
}

// copyText puts text on the clipboard: the Clipboard API, or the older
// copy command where the webview doesn't allow it.
export async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    document.execCommand("copy");
    ta.remove();
  }
}
