// Small form pieces shared by the add and settings forms.
import { useState, type KeyboardEvent, type ReactNode } from "react";
import { Select as SelectPrimitive } from "@base-ui/react/select";
import { AlertCircle, Check, ChevronsUpDown, Copy, Loader2, PencilLine, Plus, X, type LucideIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Command, CommandGroup, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Select, SelectContent, SelectTrigger, SelectValue } from "@/components/ui/select";
import { copyText } from "@/lib/act";
import { cn } from "@/lib/utils";

// Row is a labelled field. group: its children hold several controls (a
// list with remove buttons, checkboxes), so it isn't one <label>, whose
// clicks would go to the first of them.
export function Row({
  label,
  icon: Icon,
  hint,
  group,
  disabled,
  children,
}: {
  label: string;
  icon?: LucideIcon;
  hint?: ReactNode;
  group?: boolean;
  disabled?: ReactNode; // why the field doesn't apply: it's dimmed, and this shows instead of the hint
  children: ReactNode;
}) {
  const Tag = group || disabled ? "div" : "label";
  return (
    <Tag
      className="grid grid-cols-[8.5rem_1fr] items-start gap-x-4 gap-y-1"
      role={group || disabled ? "group" : undefined}
      aria-label={group || disabled ? label : undefined}
    >
      <span className={cn("flex items-center gap-1.5 pt-1.5 text-sm text-muted-foreground", disabled && "opacity-60")}>
        {Icon && <Icon className="size-3.5 shrink-0" />}
        {label}
      </span>
      <span className="flex min-w-0 flex-col gap-1">
        <span className={cn("flex min-w-0 flex-col gap-1", disabled && "pointer-events-none opacity-50")} inert={disabled ? true : undefined}>
          {children}
        </span>
        {disabled ? (
          <span className="text-xs text-amber-700 dark:text-amber-200/80">{disabled}</span>
        ) : (
          hint && <span className="text-xs text-muted-foreground/80">{hint}</span>
        )}
      </span>
    </Tag>
  );
}

// Section is a titled block of a form, with an icon.
export function Section({
  icon: Icon,
  title,
  hint,
  attention,
  children,
  className,
}: {
  icon: LucideIcon;
  title: ReactNode;
  hint?: ReactNode;
  attention?: boolean; // it needs an answer: an amber outline
  children: ReactNode;
  className?: string;
}) {
  return (
    <section
      className={cn(
        "space-y-3 rounded-xl",
        attention && "-mx-2 bg-amber-500/5 p-2 ring-1 ring-amber-500/50",
        className,
      )}
    >
      <header className="space-y-0.5">
        <h3 className="flex items-center gap-2 text-sm font-medium">
          <Icon className="size-4 text-muted-foreground" />
          {title}
        </h3>
        {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
      </header>
      {children}
    </section>
  );
}

// Note is a tinted box: a warning, an error, or a word of information.
export function Note({ tone = "warn", icon: Icon, title, children, className }: { tone?: "warn" | "danger" | "info"; icon?: LucideIcon; title?: ReactNode; children?: ReactNode; className?: string }) {
  const tones = {
    warn: "border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-100",
    danger: "border-red-500/40 bg-red-500/10 text-red-800 dark:text-red-100",
    info: "border-sky-500/30 bg-sky-500/10 text-sky-900 dark:text-sky-100",
  };
  return (
    <div className={cn("flex gap-2 rounded-lg border p-2.5 text-xs", tones[tone], className)}>
      {Icon && <Icon className="mt-px size-4 shrink-0" />}
      <div className="min-w-0 flex-1 space-y-1">
        {title && <p className="text-sm font-medium">{title}</p>}
        {children && <div className="space-y-1 opacity-90">{children}</div>}
      </div>
    </div>
  );
}

// ErrorBox is an error you can select and copy.
export function ErrorBox({ text, className }: { text: string; className?: string }) {
  if (!text) return null;
  return (
    <div role="alert" className={cn("flex items-start gap-2 rounded-lg border border-red-500/40 bg-red-500/10 p-2.5 text-sm", className)}>
      <AlertCircle className="mt-0.5 size-4 shrink-0 text-red-600 dark:text-red-300" />
      <p className="min-w-0 flex-1 break-words whitespace-pre-wrap text-red-800 select-text dark:text-red-200">{text}</p>
      <Button type="button" variant="ghost" size="icon-xs" aria-label="Copy the error" title="Copy" onClick={() => copyText(text)}>
        <Copy />
      </Button>
    </div>
  );
}

// CodeBox is a command to copy and run elsewhere: Copy says when it's
// copied.
export function CodeBox({ code }: { code: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    await copyText(code);
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  };
  return (
    <div className="flex items-center gap-2 rounded-md border border-border/60 bg-background/70 py-1 pr-1 pl-2.5 text-foreground">
      <code className="min-w-0 flex-1 font-mono text-xs whitespace-pre-wrap select-text [overflow-wrap:anywhere]">{code}</code>
      <Button type="button" variant="ghost" size="xs" aria-label="Copy the command" title="Copy the command" onClick={copy}>
        {copied ? <Check className="text-emerald-600 dark:text-emerald-500" /> : <Copy />}
        {copied ? "Copied" : "Copy"}
      </Button>
    </div>
  );
}

// Opt is one choice of a dropdown: "" is the unset choice (the key stays
// unset, so the repo's .agentyard.yaml or the mesh defaults apply).
export interface Opt {
  value: string;
  label: string;
  detail?: string;
  icon?: LucideIcon;
  disabled?: boolean;
  why?: string; // why it's disabled
}

// Base UI's select and radio groups get this for "", which they'd read as
// no value.
export const UNSET = "\u0000unset";
export const enc = (v: string) => (v === "" ? UNSET : v);
export const dec = (v: unknown) => (v === UNSET || v == null ? "" : String(v));

// OptionSelect is a dropdown of options with icons and a line on each.
export function OptionSelect({ value, onChange, options, className, label }: { value: string; onChange: (v: string) => void; options: Opt[]; className?: string; label?: string }) {
  const cur = options.find((o) => o.value === value);
  const shown = (o: Opt | undefined, v: string) => {
    if (!o) return <span className="font-mono text-xs">{v}</span>;
    const I = o.icon;
    return (
      <>
        {I && <I className="text-muted-foreground" />}
        {o.label}
        {o.value === "" && o.detail && <span className="truncate text-xs text-muted-foreground">{o.detail}</span>}
      </>
    );
  };
  return (
    <Select value={enc(value)} onValueChange={(v) => onChange(dec(v))}>
      <SelectTrigger className={cn("w-full", className)} aria-label={label}>
        <SelectValue>{() => shown(cur, value)}</SelectValue>
      </SelectTrigger>
      <SelectContent alignItemWithTrigger={false} className="min-w-72">
        {!cur && value !== "" && <OptionItem o={{ value, label: value, detail: "set in mesh.yaml" }} />}
        {options.map((o) => (
          <OptionItem key={o.value} o={o} />
        ))}
      </SelectContent>
    </Select>
  );
}

function OptionItem({ o }: { o: Opt }) {
  const I = o.icon;
  return (
    <SelectPrimitive.Item
      value={enc(o.value)}
      disabled={o.disabled}
      className="relative flex w-full cursor-default items-start gap-2 rounded-md py-1.5 pr-8 pl-2 text-sm outline-hidden select-none data-disabled:opacity-50 data-highlighted:bg-accent data-highlighted:text-accent-foreground"
    >
      {I ? <I className="mt-0.5 size-4 shrink-0 text-muted-foreground" /> : <span className="size-4 shrink-0" />}
      <span className="flex min-w-0 flex-col">
        <SelectPrimitive.ItemText>{o.label}</SelectPrimitive.ItemText>
        {(o.disabled ? o.why || o.detail : o.detail) && (
          <span className="text-xs text-muted-foreground">{o.disabled ? o.why || o.detail : o.detail}</span>
        )}
      </span>
      <SelectPrimitive.ItemIndicator className="absolute top-2 right-2 flex size-4 items-center justify-center">
        <Check className="size-4" />
      </SelectPrimitive.ItemIndicator>
    </SelectPrimitive.Item>
  );
}

// ComboAction is a Combo's last item: not a value but something to do
// (ask for more choices), which keeps the dropdown open while it runs.
export interface ComboAction {
  label: string;
  detail?: string;
  busy?: boolean;
  error?: string; // what went wrong the last time
  icon?: LucideIcon;
  onSelect: () => void;
}

// Combo is a dropdown of suggestions that also takes any other value:
// type it in the search box and choose "Use …" (or press Enter).
export function Combo({
  value,
  onChange,
  options,
  search = "Search, or type another value…",
  mono,
  label,
  check,
  action,
}: {
  value: string;
  onChange: (v: string) => void;
  options: Opt[];
  search?: string;
  mono?: boolean; // custom values are IDs: monospace
  label?: string;
  check?: (v: string) => string; // why a typed value won't do ("" = it will)
  action?: ComboAction;
}) {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const cur = options.find((o) => o.value === value);
  const typed = text.trim();
  const bad = typed && check ? check(typed) : "";
  const pick = (v: string) => {
    onChange(v);
    setOpen(false);
    setText("");
  };
  const I = cur?.icon;
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="outline"
            aria-label={label}
            className="w-full justify-between px-2.5 font-normal dark:bg-input/30"
          />
        }
      >
        <span className="flex min-w-0 items-center gap-1.5">
          {I && <I className="text-muted-foreground" />}
          {cur ? (
            <>
              <span>{cur.label}</span>
              {cur.detail && <span className="truncate text-xs text-muted-foreground">{cur.detail}</span>}
            </>
          ) : (
            <>
              <PencilLine className="text-muted-foreground" />
              <span className={cn("truncate", mono && "font-mono text-xs")}>{value}</span>
              <span className="text-xs text-muted-foreground">custom</span>
            </>
          )}
        </span>
        <ChevronsUpDown className="text-muted-foreground" />
      </PopoverTrigger>
      <PopoverContent align="start" className="w-(--anchor-width) min-w-72 p-0">
        <Command>
          <CommandInput placeholder={search} value={text} onValueChange={setText} />
          <CommandList>
            <CommandGroup>
              {options.map((o) => {
                const OI = o.icon;
                return (
                  <CommandItem
                    key={o.value}
                    value={`${o.label} ${o.value} ${o.detail ?? ""}`}
                    disabled={o.disabled}
                    data-checked={o.value === value}
                    onSelect={() => pick(o.value)}
                  >
                    {OI && <OI />}
                    <span className="flex min-w-0 flex-col">
                      <span>
                        {o.label}
                        {o.value && o.value !== o.label.toLowerCase() && <span className="ml-1.5 font-mono text-xs text-muted-foreground">{o.value}</span>}
                      </span>
                      {(o.disabled ? o.why : o.detail) && <span className="text-xs text-muted-foreground">{o.disabled ? o.why : o.detail}</span>}
                    </span>
                  </CommandItem>
                );
              })}
            </CommandGroup>
            {typed && !options.some((o) => o.value === typed) && (
              <CommandGroup heading="Custom" forceMount>
                <CommandItem forceMount value={`\u0000custom ${typed}`} disabled={!!bad} onSelect={() => pick(typed)}>
                  <PencilLine />
                  <span className="flex min-w-0 flex-col">
                    <span>
                      Use <span className={cn(mono && "font-mono text-xs")}>{typed}</span>
                    </span>
                    {bad && <span className="text-xs text-red-600 dark:text-red-300">{bad}</span>}
                  </span>
                </CommandItem>
              </CommandGroup>
            )}
            {action && (
              <CommandGroup forceMount>
                <CommandItem forceMount value={`\u0000action ${action.label}`} disabled={action.busy} onSelect={action.onSelect}>
                  {action.busy ? <Loader2 className="animate-spin" /> : action.icon ? <action.icon /> : null}
                  <span className="flex min-w-0 flex-col">
                    <span>{action.label}</span>
                    {action.error ? (
                      <span className="text-xs text-red-600 dark:text-red-300">{action.error}</span>
                    ) : (
                      action.detail && <span className="text-xs text-muted-foreground">{action.detail}</span>
                    )}
                  </span>
                </CommandItem>
              </CommandGroup>
            )}
            {!typed && <p className="px-3 pt-1 pb-2 text-xs text-muted-foreground">Type to use any other value.</p>}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}

// Chips edits a list of short strings: Enter adds what's typed (and a comma
// or, unless spaces, a space splits it), × removes one, Backspace in an
// empty input removes the last. suggestions are one click to add.
export function Chips(p: {
  values: string[];
  onChange: (v: string[]) => void;
  placeholder?: string;
  spaces?: boolean;
  suggestions?: string[];
  check?: (v: string) => string; // why an entry won't do ("" = it will)
  label?: string;
}) {
  const [text, setText] = useState("");
  const [bad, setBad] = useState("");
  const add = (raw = text) => {
    const items = raw
      .split(p.spaces ? /,/ : /[,\s]+/)
      .map((x) => x.trim())
      .filter((x, i, all) => x && !p.values.includes(x) && all.indexOf(x) === i); // once each, "a,a" too
    const why = items.map((x) => p.check?.(x) ?? "").find(Boolean) ?? "";
    setBad(why);
    if (why) return;
    if (items.length) p.onChange([...p.values, ...items]);
    setText("");
  };
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Enter" || e.key === "," || (e.key === " " && !p.spaces)) {
      e.preventDefault();
      add();
    } else if (e.key === "Backspace" && !text && p.values.length) {
      p.onChange(p.values.slice(0, -1));
    }
  };
  const more = (p.suggestions ?? []).filter((s) => !p.values.includes(s));
  return (
    <div className="flex flex-col gap-1.5">
      <div
        className={cn(
          "flex min-h-8 flex-wrap items-center gap-1 rounded-lg border border-input px-1.5 py-1 focus-within:border-ring focus-within:ring-3 focus-within:ring-ring/50 dark:bg-input/30",
          bad && "border-destructive",
        )}
      >
        {p.values.map((v) => (
          <span key={v} className="flex items-center gap-1 rounded-md bg-muted px-1.5 py-0.5 font-mono text-xs">
            {v}
            <button
              type="button"
              aria-label={"Remove " + v}
              className="rounded-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
              onClick={() => p.onChange(p.values.filter((x) => x !== v))}
            >
              <X className="size-3" />
            </button>
          </span>
        ))}
        <input
          value={text}
          onChange={(e) => (setText(e.target.value), setBad(""))}
          onKeyDown={onKey}
          onBlur={() => add()}
          aria-label={p.label}
          placeholder={p.values.length ? "" : p.placeholder}
          className="min-w-28 flex-1 bg-transparent px-1 font-mono text-xs outline-none placeholder:text-muted-foreground"
        />
      </div>
      {bad && <span className="text-xs text-red-600 dark:text-red-300">{bad}</span>}
      {more.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {more.map((s) => (
            <button
              key={s}
              type="button"
              onClick={() => p.onChange([...p.values, s])}
              className="flex items-center gap-0.5 rounded-md border border-dashed border-border px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground outline-none hover:border-solid hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
            >
              <Plus className="size-3" />
              {s}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

// PickChips is a multi-select of a few named things: each one toggles.
export function PickChips({ options, values, onChange, empty }: { options: string[]; values: string[]; onChange: (v: string[]) => void; empty?: ReactNode }) {
  const all = [...new Set([...options, ...values])];
  if (all.length === 0) return <span className="pt-1.5 text-sm text-muted-foreground">{empty}</span>;
  return (
    <div className="flex flex-wrap gap-1.5 pt-0.5">
      {all.map((o) => {
        const on = values.includes(o);
        return (
          <button
            key={o}
            type="button"
            aria-pressed={on}
            onClick={() => onChange(on ? values.filter((x) => x !== o) : [...values, o])}
            className={cn(
              "flex h-7 items-center gap-1.5 rounded-full border px-2.5 text-xs outline-none focus-visible:ring-3 focus-visible:ring-ring/50",
              on ? "border-sky-500/60 bg-sky-500/15 text-foreground" : "border-border text-muted-foreground hover:text-foreground",
            )}
          >
            {on ? <Check className="size-3.5 text-sky-600 dark:text-sky-300" /> : <Plus className="size-3.5" />}
            {o}
          </button>
        );
      })}
    </div>
  );
}
