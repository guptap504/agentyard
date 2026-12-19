import { Checkbox } from "@/components/ui/checkbox";
import { cn } from "@/lib/utils";

// TOOLCHAINS are the ones an agent can be given (internal/detect
// Toolchains): each a shared tool layer or a Debian package, at the
// version the folder's files name, else agentyard's pinned one.
export const TOOLCHAINS: { key: string; label: string; detail: string }[] = [
  { key: "go", label: "Go", detail: "go.mod's version, else the latest" },
  { key: "node", label: "Node.js", detail: "with the project's npm, pnpm, yarn or bun" },
  { key: "python", label: "Python", detail: "uv, pyenv or conda: choose below" },
  { key: "rust", label: "Rust", detail: "rustup, cargo, clippy, rustfmt" },
  { key: "ruby", label: "Ruby", detail: "Debian's, with bundler" },
  { key: "java", label: "Java", detail: "JDK 21, Maven for a pom.xml" },
  { key: "cmake", label: "CMake", detail: "CMake for C and C++" },
];

// ToolchainPicker is a box per toolchain. found marks the ones the folder's
// files call for (key → the file, such as go.mod).
export function ToolchainPicker({
  value,
  onChange,
  found,
  disabled,
}: {
  value: string[];
  onChange: (v: string[]) => void;
  found?: Record<string, string>;
  disabled?: boolean;
}) {
  const toggle = (k: string, on: boolean) => onChange(on ? [...value.filter((x) => x !== k), k] : value.filter((x) => x !== k));
  return (
    <div className="grid grid-cols-2 gap-1.5 pt-0.5 sm:grid-cols-3">
      {TOOLCHAINS.map((t) => {
        const on = value.includes(t.key);
        return (
          <label
            key={t.key}
            className={cn(
              "flex cursor-pointer items-start gap-2 rounded-md border px-2.5 py-2 text-sm transition-colors",
              on ? "border-sky-500/60 bg-sky-500/10" : "border-border hover:bg-muted/40",
              disabled && "pointer-events-none opacity-50",
            )}
          >
            <Checkbox checked={on} onCheckedChange={(c) => toggle(t.key, !!c)} disabled={disabled} className="mt-0.5" aria-label={t.label} />
            <span className="min-w-0">
              <span className="flex items-center gap-1.5 font-medium">
                {t.label}
                {found?.[t.key] && <span className="rounded bg-emerald-500/15 px-1 font-mono text-[10px] font-normal whitespace-nowrap text-emerald-700 dark:text-emerald-300">in {found[t.key]}</span>}
              </span>
              <span className="block text-xs text-muted-foreground">{t.detail}</span>
            </span>
          </label>
        );
      })}
    </div>
  );
}

// toolchainNames joins keys into "Go, Python".
export function toolchainNames(keys: string[] | null | undefined): string {
  const names = (keys ?? []).map((k) => TOOLCHAINS.find((t) => t.key === k)?.label ?? k);
  return names.length ? names.join(", ") : "none";
}
