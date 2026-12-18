// act runs a service call for a button: a toast while it runs if it's
// slow, its outcome, and its error in words.
import { toast } from "sonner";
import { errText } from "./api";

export async function act<T>(what: string, fn: () => Promise<T>, done?: (r: T) => string | void): Promise<T | undefined> {
  const id = toast.loading(what + "…");
  try {
    const r = await fn();
    const msg = done?.(r);
    if (msg) toast.success(msg, { id });
    else toast.dismiss(id);
    return r;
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
  toast.success("Copied", { duration: 1500 });
}
