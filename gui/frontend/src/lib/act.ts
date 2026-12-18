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
    toast.error(what + " failed", { id, description: errText(e), duration: 10000 });
    return undefined;
  }
}
