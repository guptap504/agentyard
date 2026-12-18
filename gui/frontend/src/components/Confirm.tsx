import { useSyncExternalStore } from "react";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";

export interface ConfirmOpts {
  title: string;
  body: string;
  action: string;
  danger?: boolean;
  run: () => void;
}

let pending: ConfirmOpts | null = null;
const subs = new Set<() => void>();
const notify = () => subs.forEach((f) => f());

// confirmAction asks before doing something that can't be undone.
export function confirmAction(o: ConfirmOpts) {
  pending = o;
  notify();
}

export function ConfirmHost() {
  const o = useSyncExternalStore(
    (f) => (subs.add(f), () => subs.delete(f)),
    () => pending,
  );
  const close = () => {
    pending = null;
    notify();
  };
  return (
    <AlertDialog open={!!o} onOpenChange={(v) => !v && close()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{o?.title}</AlertDialogTitle>
          <AlertDialogDescription>{o?.body}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant={o?.danger ? "destructive" : "default"}
            onClick={() => {
              const run = o?.run;
              close();
              run?.();
            }}
          >
            {o?.action}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
