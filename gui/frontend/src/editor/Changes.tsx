// The editor's git pane: the project's changes beside its files, a diff
// of each, staging, commits, branches and sync. Git runs on the machine
// the project's folder is on, through the daemon (Svc.Git*), never in the
// agent's sandbox; nothing the repo's own config names runs, and commits
// and pushes are yours (your git name, email and login there).
//
// Reads are always there. A change (stage, commit, switch, sync) waits
// while the agent is in a turn: the daemon says so in the status's why,
// and git's own lock covers anything else using the repo.
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { EditorView, lineNumbers } from "@codemirror/view";
import { EditorState, type Extension } from "@codemirror/state";
import { ArrowDown, ArrowUp, Check, ChevronDown, ChevronRight, FileText, GitBranch, Loader2, Lock, Minus, Plus, RefreshCw, TriangleExclamationPoint, Undo2, X } from "lucide-react";
import { toast } from "sonner";
import { Svc, errText, type GitDiff, type GitDoParams, type GitFile, type GitStatus } from "@/lib/api";
import { confirmAction } from "@/components/Confirm";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";
import { isMac } from "@/lib/platform";
import { editorTheme } from "./theme";
import { languageOf } from "./languages";

const POLL_MS = 3000;

// A file's diff on screen: staged (HEAD to the index) or not.
export interface DiffSel {
  path: string;
  orig?: string;
  staged: boolean;
}

interface Git {
  st?: GitStatus;
  err?: string;
  busy?: string; // the write under way
  msg: string; // the commit message being written
  amend: boolean;
  v: number;
}

const gits = new Map<string, Git>();
const subs = new Set<() => void>();

function git(agent: string): Git {
  let g = gits.get(agent);
  if (!g) {
    g = { msg: "", amend: false, v: 0 };
    gits.set(agent, g);
  }
  return g;
}

function bump(g: Git) {
  g.v++;
  subs.forEach((f) => f());
}

export function useGit(agent: string): Git {
  useSyncExternalStore(
    (f) => (subs.add(f), () => subs.delete(f)),
    () => git(agent).v,
  );
  return git(agent);
}

// forget drops what's kept for agent (its editor tab closed).
export function forgetGit(agent: string) {
  gits.delete(agent);
}

const inflight = new Set<string>();

export async function refreshGit(agent: string) {
  if (inflight.has(agent)) return;
  inflight.add(agent);
  const g = git(agent);
  try {
    g.st = await Svc.GitStatus(agent);
    g.err = undefined;
  } catch (e) {
    g.err = errText(e);
  } finally {
    inflight.delete(agent);
    bump(g);
  }
}

// usePollGit keeps agent's repo fresh while the editor's on screen.
export function usePollGit(agent: string) {
  useEffect(() => {
    void refreshGit(agent);
    const t = window.setInterval(() => void refreshGit(agent), POLL_MS);
    return () => window.clearInterval(t);
  }, [agent]);
}

async function run(agent: string, p: Omit<GitDoParams, "agent">, done?: string): Promise<boolean> {
  const g = git(agent);
  if (g.busy) return false;
  g.busy = p.op;
  bump(g);
  try {
    g.st = await Svc.GitDo(agent, { agent, ...p });
    g.err = undefined;
    if (done) toast.success(done);
    return true;
  } catch (e) {
    toast.error(opTitle(p.op), { description: errText(e) });
    void refreshGit(agent);
    return false;
  } finally {
    g.busy = undefined;
    bump(g);
  }
}

function opTitle(op: string): string {
  return (
    {
      stage: "Not staged",
      unstage: "Not unstaged",
      discard: "Not discarded",
      commit: "Not committed",
      switch: "The branch didn't change",
      fetch: "Fetch failed",
      pull: "Pull failed",
      push: "Push failed",
      unlock: "The lock wasn't removed",
    }[op] ?? "git failed"
  );
}

// The pane's sections.
export const conflicts = (st?: GitStatus) => (st?.files ?? []).filter((f) => f.conflict);
export const staged = (st?: GitStatus) => (st?.files ?? []).filter((f) => !f.conflict && f.index !== " " && f.index !== "?");
export const unstaged = (st?: GitStatus) => (st?.files ?? []).filter((f) => !f.conflict && f.work !== " ");

// changeCount is the number on the Changes tab.
export function changeCount(st?: GitStatus): number {
  return new Set((st?.files ?? []).map((f) => f.path)).size;
}

const baseName = (p: string) => p.slice(p.lastIndexOf("/") + 1);
const dirName = (p: string) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "");

// letter is how a change shows: git's letter, U for untracked as VS Code
// has it, ! for a conflict.
function letter(f: GitFile, side: "index" | "work"): { ch: string; tone: string; word: string } {
  if (f.conflict) return { ch: "!", tone: "text-red-700 dark:text-red-300", word: "a merge conflict" };
  const c = side === "index" ? f.index : f.work;
  switch (c) {
    case "?":
      return { ch: "U", tone: "text-emerald-700 dark:text-emerald-300", word: "untracked" };
    case "A":
      return { ch: "A", tone: "text-emerald-700 dark:text-emerald-300", word: "added" };
    case "D":
      return { ch: "D", tone: "text-red-700 dark:text-red-300", word: "deleted" };
    case "R":
      return { ch: "R", tone: "text-sky-700 dark:text-sky-300", word: f.orig ? `renamed from ${f.orig}` : "renamed" };
    case "C":
      return { ch: "C", tone: "text-sky-700 dark:text-sky-300", word: "copied" };
    case "T":
      return { ch: "T", tone: "text-amber-700 dark:text-amber-300", word: "type changed" };
    default:
      return { ch: "M", tone: "text-amber-700 dark:text-amber-300", word: "modified" };
  }
}

const where = (agent: string) => (agent.includes("@") ? `on ${agent.slice(agent.indexOf("@") + 1)}` : "on this computer");

export function ChangesPanel({ agent, diff, onDiff, onOpen }: { agent: string; diff?: DiffSel; onDiff: (d: DiffSel) => void; onOpen: (path: string) => void }) {
  const g = useGit(agent);
  const st = g.st;
  const [branchInput, setBranchInput] = useState<string | null>(null);
  const [open, setOpen] = useState({ conflicts: true, staged: true, changes: true });
  if (!st && !g.err) {
    return (
      <div className="flex items-center gap-1.5 px-3 py-2 text-xs text-muted-foreground">
        <Loader2 className="size-3 animate-spin" /> reading the repo…
      </div>
    );
  }
  if (g.err && !st) return <div className="px-3 py-2 text-xs text-red-700 dark:text-red-300 select-text">{g.err}</div>;
  if (!st?.repo) {
    return <div className="px-3 py-2 text-xs text-muted-foreground">This folder isn't in a git repository.</div>;
  }
  const can = st.writable && !g.busy;
  const cs = conflicts(st),
    ss = staged(st),
    us = unstaged(st);
  const commit = () => {
    if (!can || (!g.msg.trim() && !g.amend)) return;
    void run(agent, { op: "commit", message: g.msg, amend: g.amend }).then((ok) => {
      if (ok) {
        g.msg = "";
        g.amend = false;
        bump(g);
      }
    });
  };
  const push = () => {
    const to = st.upstream ? st.upstream : `${st.remote}/${st.branch}`;
    confirmAction({
      title: `Push ${st.branch} to ${to}?`,
      body: `To ${st.push_url || st.remote}, with your own git login ${where(agent)}.`,
      action: "Push",
      run: () => void run(agent, { op: "push" }, `Pushed ${st.branch}`),
    });
  };
  const discard = (fs: GitFile[]) => {
    const untracked = fs.filter((f) => f.work === "?").length;
    confirmAction({
      title: fs.length === 1 ? `Discard the changes to ${baseName(fs[0].path)}?` : `Discard ${fs.length} files' changes?`,
      body:
        (untracked ? (untracked === fs.length ? "Untracked files are deleted. " : `${untracked} untracked ${untracked === 1 ? "file is" : "files are"} deleted. `) : "") +
        "Unstaged changes go back to what's staged or committed. This can't be undone.",
      action: "Discard",
      danger: true,
      run: () => void run(agent, { op: "discard", paths: fs.map((f) => f.path) }),
    });
  };
  const switchTo = (b: string, create = false) => void run(agent, { op: "switch", branch: b, create }, create ? `Made ${b}` : `On ${b}`);
  const hasStaged = ss.length > 0;

  return (
    <div className="flex min-h-0 flex-1 flex-col text-xs" data-git-pane>
      <div className="flex h-8 shrink-0 items-center gap-0.5 border-b border-border/60 pr-1 pl-2">
        <DropdownMenu>
          <DropdownMenuTrigger
            render={<button className="flex min-w-0 items-center gap-1 rounded px-1 py-0.5 hover:bg-accent/50 disabled:opacity-60" title="Switch branch" disabled={!can} />}
          >
            <GitBranch className="size-3.5 shrink-0" />
            <span className="truncate font-medium">{st.branch || `detached at ${st.head}`}</span>
            <ChevronDown className="size-3 shrink-0 opacity-60" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="max-h-80 min-w-48 overflow-auto">
            {(st.branches ?? []).map((b) => (
              <DropdownMenuItem key={b} disabled={b === st.branch} onClick={() => switchTo(b)}>
                {b === st.branch ? <Check className="size-3.5" /> : <span className="size-3.5" />}
                {b}
              </DropdownMenuItem>
            ))}
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={() => setBranchInput("")}>
              <Plus className="size-3.5" /> New branch…
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <span className="flex-1" />
        {(st.ahead ?? 0) > 0 && <span title={`${st.ahead} to push`} className="tabular-nums text-muted-foreground">↑{st.ahead}</span>}
        {(st.behind ?? 0) > 0 && <span title={`${st.behind} to pull`} className="pl-1 tabular-nums text-muted-foreground">↓{st.behind}</span>}
        <Button variant="ghost" size="icon-xs" title={`Fetch (with your git login ${where(agent)})`} disabled={!can || !st.remote} onClick={() => void run(agent, { op: "fetch" })}>
          {g.busy === "fetch" ? <Loader2 className="animate-spin" /> : <RefreshCw />}
        </Button>
        <Button variant="ghost" size="icon-xs" title={st.upstream ? `Pull from ${st.upstream}` : "Pull: the branch has no upstream"} disabled={!can || !st.upstream} onClick={() => void run(agent, { op: "pull" }, "Pulled")}>
          {g.busy === "pull" ? <Loader2 className="animate-spin" /> : <ArrowDown />}
        </Button>
        <Button variant="ghost" size="icon-xs" title={st.remote ? `Push to ${st.upstream || st.remote}` : "Push: the repo has no remote"} disabled={!can || !st.remote || !st.branch} onClick={push}>
          {g.busy === "push" ? <Loader2 className="animate-spin" /> : <ArrowUp />}
        </Button>
      </div>

      {branchInput !== null && (
        <form
          className="flex shrink-0 items-center gap-1 border-b border-border/60 px-2 py-1.5"
          onSubmit={(e) => {
            e.preventDefault();
            const b = branchInput.trim();
            if (b) switchTo(b, true);
            setBranchInput(null);
          }}
        >
          <input
            autoFocus
            className="h-6 min-w-0 flex-1 rounded border border-border bg-background px-1.5 outline-none focus:border-ring"
            placeholder="new branch, from here"
            value={branchInput}
            onChange={(e) => setBranchInput(e.target.value)}
            onKeyDown={(e) => e.key === "Escape" && setBranchInput(null)}
          />
          <Button size="xs" type="submit" disabled={!branchInput.trim()}>
            Make
          </Button>
        </form>
      )}

      {!st.writable && st.why && (
        <Note tone="sky">
          <span>{st.why}.</span>
        </Note>
      )}
      {st.locked && (
        <Note tone="amber">
          <Lock className="mt-0.5 size-3 shrink-0" />
          <span className="min-w-0 flex-1">
            Another git is using the repo (it has an index.lock).{" "}
            {st.writable && (
              <button
                className="underline underline-offset-2"
                onClick={() =>
                  confirmAction({
                    title: "Remove the repo's index.lock?",
                    body: "Only if no git is running there: a git that crashed leaves it behind, and while it's there nothing can change the repo. Removing it from under a git that's running can damage the index.",
                    action: "Remove the lock",
                    danger: true,
                    run: () => void run(agent, { op: "unlock" }),
                  })
                }
              >
                Remove it…
              </button>
            )}
          </span>
        </Note>
      )}
      {st.op && (
        <Note tone="amber">
          <TriangleExclamationPoint className="mt-0.5 size-3 shrink-0" />
          <span>
            {st.op === "merge"
              ? "A merge is in progress: fix the conflicts, stage them and commit, or abort it in a terminal (git merge --abort)."
              : `A ${st.op} is in progress: finish it or abort it in a terminal there.`}
          </span>
        </Note>
      )}

      <div className="shrink-0 space-y-1.5 border-b border-border/60 p-2">
        <Textarea
          className="min-h-14 resize-y text-xs"
          placeholder={hasStaged ? `Message (${isMac ? "⌘↵" : "Ctrl+Enter"} to commit)` : "Stage changes to commit them"}
          value={g.msg}
          disabled={!st.writable}
          onChange={(e) => ((g.msg = e.target.value), bump(g))}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              commit();
            }
          }}
          data-git-message
        />
        <div className="flex items-center gap-2">
          <label className="flex items-center gap-1.5 text-muted-foreground" title="Replace the last commit with what's staged (and this message, if you give one)">
            <input type="checkbox" checked={g.amend} disabled={!st.head} onChange={(e) => ((g.amend = e.target.checked), bump(g))} /> Amend
          </label>
          <span className="flex-1" />
          <Button size="xs" disabled={!can || (!hasStaged && !g.amend) || (!g.msg.trim() && !g.amend)} onClick={commit} data-git-commit>
            {g.busy === "commit" ? <Loader2 className="animate-spin" /> : <Check />}
            {g.amend ? "Amend" : "Commit"}
          </Button>
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-auto py-1">
        {!cs.length && !ss.length && !us.length && <div className="px-3 py-1 text-muted-foreground">No changes.</div>}
        {cs.length > 0 && (
          <Section title="Merge conflicts" n={cs.length} open={open.conflicts} toggle={() => setOpen({ ...open, conflicts: !open.conflicts })}
            actions={<Act title="Stage them all (marks them resolved)" disabled={!can} onClick={() => void run(agent, { op: "stage", paths: cs.map((f) => f.path) })} icon={<Plus />} />}
          >
            {cs.map((f) => (
              <Row key={f.path} f={f} side="work" selected={diff?.path === f.path && !diff.staged} onClick={() => onDiff({ path: f.path, staged: false })}>
                <Act title="Open the file" onClick={() => onOpen(f.path)} icon={<FileText />} />
                <Act title="Stage it (marks it resolved)" disabled={!can} onClick={() => void run(agent, { op: "stage", paths: [f.path] })} icon={<Plus />} />
              </Row>
            ))}
          </Section>
        )}
        {ss.length > 0 && (
          <Section title="Staged" n={ss.length} open={open.staged} toggle={() => setOpen({ ...open, staged: !open.staged })}
            actions={<Act title="Unstage them all" disabled={!can} onClick={() => void run(agent, { op: "unstage", paths: ss.flatMap((f) => (f.orig ? [f.path, f.orig] : [f.path])) })} icon={<Minus />} />}
          >
            {ss.map((f) => (
              <Row key={f.path} f={f} side="index" selected={diff?.path === f.path && diff.staged} onClick={() => onDiff({ path: f.path, orig: f.orig, staged: true })}>
                <Act title="Open the file" onClick={() => onOpen(f.path)} icon={<FileText />} />
                <Act title="Unstage it" disabled={!can} onClick={() => void run(agent, { op: "unstage", paths: f.orig ? [f.path, f.orig] : [f.path] })} icon={<Minus />} />
              </Row>
            ))}
          </Section>
        )}
        {us.length > 0 && (
          <Section title="Changes" n={us.length} open={open.changes} toggle={() => setOpen({ ...open, changes: !open.changes })}
            actions={
              <>
                <Act title="Discard them all…" disabled={!can} onClick={() => discard(us)} icon={<Undo2 />} />
                <Act title="Stage them all" disabled={!can} onClick={() => void run(agent, { op: "stage", paths: us.map((f) => f.path) })} icon={<Plus />} />
              </>
            }
          >
            {us.map((f) => (
              <Row key={f.path} f={f} side="work" selected={diff?.path === f.path && !diff.staged} onClick={() => onDiff({ path: f.path, staged: false })}>
                {f.work !== "D" && <Act title="Open the file" onClick={() => onOpen(f.path)} icon={<FileText />} />}
                <Act title={f.work === "?" ? "Delete it…" : "Discard the changes…"} disabled={!can} onClick={() => discard([f])} icon={<Undo2 />} />
                <Act title="Stage it" disabled={!can} onClick={() => void run(agent, { op: "stage", paths: [f.path] })} icon={<Plus />} />
              </Row>
            ))}
          </Section>
        )}
        {st.truncated && <div className="px-3 py-1 text-muted-foreground">… and more: only the first 5000 changed files are listed.</div>}
      </div>
      {g.err && <div className="shrink-0 border-t border-border/60 px-3 py-1 text-red-700 dark:text-red-300 select-text">{g.err}</div>}
    </div>
  );
}

function Note({ tone, children }: { tone: "amber" | "sky"; children: React.ReactNode }) {
  return (
    <div
      className={cn(
        "flex shrink-0 gap-1.5 border-b px-3 py-1.5",
        tone === "amber" ? "border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-100" : "border-sky-500/20 bg-sky-500/10 text-sky-800 dark:text-sky-100",
      )}
    >
      {children}
    </div>
  );
}

function Section({ title, n, open, toggle, actions, children }: { title: string; n: number; open: boolean; toggle: () => void; actions: React.ReactNode; children: React.ReactNode }) {
  return (
    <div>
      <div className="group/sec flex h-6 items-center gap-1 pr-1.5 pl-1 hover:bg-accent/30">
        <button className="flex min-w-0 flex-1 items-center gap-1 text-left font-medium text-muted-foreground" onClick={toggle}>
          {open ? <ChevronDown className="size-3 shrink-0" /> : <ChevronRight className="size-3 shrink-0" />}
          <span className="truncate">{title}</span>
          <span className="rounded bg-muted px-1 text-[10px] tabular-nums">{n}</span>
        </button>
        <span className="hidden items-center group-hover/sec:flex">{actions}</span>
      </div>
      {open && children}
    </div>
  );
}

function Row({ f, side, selected, onClick, children }: { f: GitFile; side: "index" | "work"; selected: boolean; onClick: () => void; children: React.ReactNode }) {
  const l = letter(f, side);
  const dir = dirName(f.path);
  return (
    <div className={cn("group/row flex h-6 items-center gap-1.5 pr-1.5 pl-5 hover:bg-accent/50", selected && "bg-accent text-accent-foreground")} data-git-file={f.path}>
      <button className="flex min-w-0 flex-1 items-center gap-1.5 text-left" title={`${f.path}: ${l.word}`} onClick={onClick}>
        <span className={cn("truncate", (f.work === "D" || (side === "index" && f.index === "D")) && "line-through opacity-70")}>{baseName(f.path)}</span>
        {dir && <span className="truncate text-[11px] text-muted-foreground">{dir}</span>}
      </button>
      <span className="hidden items-center group-hover/row:flex">{children}</span>
      <span className={cn("w-3 shrink-0 text-center font-mono font-semibold", l.tone)} title={l.word}>
        {l.ch}
      </span>
    </div>
  );
}

function Act({ title, icon, onClick, disabled }: { title: string; icon: React.ReactNode; onClick: () => void; disabled?: boolean }) {
  return (
    <Button
      variant="ghost"
      size="icon-xs"
      title={title}
      aria-label={title}
      disabled={disabled}
      onClick={(e) => {
        e.stopPropagation();
        onClick();
      }}
    >
      {icon}
    </Button>
  );
}

// DiffView is a file's change, side by side: before on the left, after on
// the right, both read-only (open the file to edit it).
export function DiffView({ agent, sel, onClose, onOpen }: { agent: string; sel: DiffSel; onClose: () => void; onOpen: (path: string) => void }) {
  const g = useGit(agent);
  const ref = useRef<HTMLDivElement>(null);
  const [d, setD] = useState<GitDiff | null>(null);
  const [err, setErr] = useState("");
  const [lang, setLang] = useState<Extension>([]);
  const f = (g.st?.files ?? []).find((x) => x.path === sel.path);
  const can = !!g.st?.writable && !g.busy;

  // The diff, again on each status poll: shown anew only when it changed.
  useEffect(() => {
    let live = true;
    Svc.GitDiff(agent, sel.path, sel.orig ?? "", sel.staged).then(
      (x) => {
        if (!live) return;
        setErr("");
        setD((old) => (old && old.original === x.original && old.modified === x.modified && old.binary === x.binary && old.note === x.note ? old : x));
      },
      (e) => live && setErr(errText(e)),
    );
    return () => {
      live = false;
    };
  }, [agent, sel.path, sel.orig, sel.staged, g.v]);

  useEffect(() => {
    const L = languageOf(sel.path);
    let live = true;
    setLang([]);
    L.load?.().then((x) => live && setLang(x), () => {});
    return () => {
      live = false;
    };
  }, [sel.path]);

  useEffect(() => {
    const parent = ref.current;
    if (!parent || !d || d.binary || d.note) return;
    let mv: { destroy(): void } | null = null;
    let live = true;
    const ro = [lineNumbers(), editorTheme(), lang, EditorState.readOnly.of(true), EditorView.editable.of(false)];
    import("@codemirror/merge").then(
      ({ MergeView }) => {
        if (!live) return;
        mv = new MergeView({ parent, collapseUnchanged: { margin: 3, minSize: 6 }, a: { doc: d.original, extensions: ro }, b: { doc: d.modified, extensions: ro } });
      },
      (e) => live && setErr(errText(e)),
    );
    return () => {
      live = false;
      mv?.destroy();
    };
  }, [d, lang]);

  const before = sel.staged
    ? sel.orig
      ? `HEAD (${sel.orig})`
      : f?.index === "A"
        ? "nothing: a new file"
        : "HEAD"
    : f?.work === "?"
      ? "nothing: an untracked file"
      : f?.conflict
        ? "HEAD"
        : f && f.index !== " "
          ? "staged"
          : "HEAD";
  const after = sel.staged ? "staged" : "the file now";
  return (
    <div className="absolute inset-0 flex flex-col" data-git-diff={sel.path}>
      <div className="flex h-8 shrink-0 items-center gap-2 border-b border-border/60 px-3 text-xs">
        <span className="min-w-0 truncate font-mono">{sel.path}</span>
        <span className="shrink-0 text-muted-foreground">{sel.staged ? "staged change" : f?.conflict ? "conflict" : "unstaged change"}</span>
        <span className="flex-1" />
        {!sel.staged || f?.work !== "D" ? (
          <Button size="xs" variant="ghost" onClick={() => onOpen(sel.path)}>
            <FileText /> Open
          </Button>
        ) : null}
        {f && (
          <Button size="xs" variant="outline" disabled={!can} onClick={() => void run(agent, sel.staged ? { op: "unstage", paths: sel.orig ? [sel.path, sel.orig] : [sel.path] } : { op: "stage", paths: [sel.path] })}>
            {sel.staged ? <Minus /> : <Plus />} {sel.staged ? "Unstage" : "Stage"}
          </Button>
        )}
        <Button variant="ghost" size="icon-xs" aria-label="Close the diff" onClick={onClose}>
          <X />
        </Button>
      </div>
      <div className="flex shrink-0 text-[11px] text-muted-foreground">
        <div className="flex-1 border-r border-border/60 px-3 py-1">{before}</div>
        <div className="flex-1 px-3 py-1">{after}</div>
      </div>
      {err && <div className="p-3 text-xs text-red-700 dark:text-red-300 select-text">{err}</div>}
      {!f && d && <div className="px-3 py-1.5 text-xs text-muted-foreground">It's no longer changed{sel.staged ? " in what's staged" : ""}.</div>}
      {d?.binary && <div className="p-6 text-center text-sm text-muted-foreground">It's a binary file, so the diff isn't shown.</div>}
      {d?.note && <div className="p-6 text-center text-sm text-muted-foreground">The diff isn't shown: {d.note}.</div>}
      {!d && !err && (
        <div className="flex items-center gap-1.5 p-3 text-xs text-muted-foreground">
          <Loader2 className="size-3 animate-spin" /> reading…
        </div>
      )}
      <div ref={ref} className={cn("editor-merge min-h-0 flex-1 overflow-auto", (!d || d.binary || d.note) && "hidden")} data-git-merge />
    </div>
  );
}
