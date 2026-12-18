// Small form pieces shared by the add and settings forms.
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

export function Row({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <label className="grid grid-cols-[8.5rem_1fr] items-start gap-x-4 gap-y-1">
      <span className="pt-1.5 text-sm text-muted-foreground">{label}</span>
      <span className="flex min-w-0 flex-col gap-1">
        {children}
        {hint && <span className="text-xs text-muted-foreground/80">{hint}</span>}
      </span>
    </label>
  );
}

// Choice is a native select dressed like the inputs ("" shows as its
// default text: the key stays unset).
export function Choice(p: { value: string; onChange: (v: string) => void; options: string[]; unset?: string }) {
  return (
    <select
      value={p.value}
      onChange={(e) => p.onChange(e.target.value)}
      className={cn(
        "h-8 w-full rounded-lg border border-input bg-transparent px-2 text-sm outline-none",
        "focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 dark:bg-input/30",
      )}
    >
      {p.options.map((o) => (
        <option key={o} value={o}>
          {o === "" ? (p.unset ?? "(default)") : o}
        </option>
      ))}
    </select>
  );
}
