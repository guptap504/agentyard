// MacPermissions: how to let an agent without isolation record the screen
// or control other apps (computer use, screenshots) on this Mac.
//
// macOS gives these to the app responsible for a process. A terminal app
// like kitty vouches for everything run in it; Rex doesn't, so macOS
// judges each program in a Rex session by itself, and never asks for these
// two on its own. The grant has to go to the program: the agent's harness,
// added by hand. Nothing can read back whether it's on (that's macOS's
// private list), so this says how, not whether.
import { useEffect, useState } from "react";
import { ChevronDown, Copy, ExternalLink, FolderSearch, ShieldAlert } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Svc, errText, isMac } from "@/lib/api";
import { Note } from "./fields";

type Program = { harness: string; label: string; version?: string; path: string };

const LISTS = [
  { id: "screen-recording", label: "Screen Recording", what: "screenshots and recording the screen" },
  { id: "accessibility", label: "Accessibility", what: "clicking and typing in other apps (Device Control and Data Access on newer macOS)" },
];

// MacPermissions is a row of the machine card's facts (inside its <dl>):
// one line, and the how-to on hover.
export function MacPermissions() {
  const [ps, setPs] = useState<Program[] | null>(null);
  const [err, setErr] = useState("");
  const [copied, setCopied] = useState("");
  useEffect(() => {
    if (isMac)
      Svc.MacPrograms()
        .then((r) => setPs(r as Program[]))
        .catch((e) => setErr(errText(e)));
  }, []);
  if (!isMac || (ps && ps.length === 0 && !err)) return null;
  const fail = (e: unknown) => setErr(errText(e));
  return (
    <div className="contents">
      <dt className="text-muted-foreground">Permissions</dt>
      <dd className="min-w-0">
        <Popover>
          <PopoverTrigger
            openOnHover
            delay={150}
            className="inline-flex items-center gap-1.5 rounded-md text-left text-sm text-muted-foreground decoration-dotted underline-offset-4 outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring"
          >
            <ShieldAlert className="size-3.5 shrink-0 text-amber-500" />
            Screen Recording and Accessibility: added by hand, for agents without isolation
            <ChevronDown className="size-3 shrink-0 opacity-60" />
          </PopoverTrigger>
          <PopoverContent align="start" className="w-[30rem] max-w-[90vw] gap-2 p-3 text-xs">
            <p className="text-muted-foreground">
              For computer use or screenshots by an agent without isolation. In Rex, macOS judges each program by itself (a terminal app vouches for
              what runs in it; Rex doesn't), and never asks for these two on its own: add the agent's program to each list yourself. Agents in a
              sandbox run Linux and can't use them.
            </p>
            {err && <p className="mb-2 text-xs text-red-300 select-text">{err}</p>}
            {(ps ?? []).map((p) => (
              <div key={p.harness} className="space-y-2">
                <div className="flex items-center gap-2 text-sm text-foreground">
                  <span className="font-medium">{p.label}</span>
                  {p.version && <span className="text-xs text-muted-foreground">{p.version}</span>}
                  <span className="ml-auto flex gap-1">
                    <Button size="xs" variant="ghost" onClick={() => Svc.RevealInFinder(p.path).catch(fail)}>
                      <FolderSearch /> Show in Finder
                    </Button>
                    <Button size="xs" variant="ghost" onClick={() => navigator.clipboard.writeText(p.path).then(() => setCopied(p.harness), fail)}>
                      <Copy /> {copied === p.harness ? "Copied" : "Copy path"}
                    </Button>
                  </span>
                </div>
                <p className="font-mono text-xs break-all text-muted-foreground select-text">{p.path}</p>
                <ol className="list-decimal space-y-1.5 pl-4 text-xs text-muted-foreground">
                  {LISTS.map((l) => (
                    <li key={l.id}>
                      <button type="button" className="inline-flex items-center gap-1 text-foreground underline" onClick={() => Svc.OpenPrivacySettings(l.id).catch(fail)}>
                        <ExternalLink className="size-3" /> {l.label}
                      </button>
                      , for {l.what}: drag the file in from Finder (or click +, press ⌘⇧G and paste the path), and switch it on.
                    </li>
                  ))}
                </ol>
                <p className="text-xs text-muted-foreground">
                  A running agent gets it at its next restart. An update moves the file: add the new one then. What it starts itself (screencapture, a
                  script) is judged on its own too.
                </p>
              </div>
            ))}
            <Note tone="warn" icon={ShieldAlert} className="mt-1">
              <p>Once on, every agent without isolation that runs this program can see your screen or control your Mac.</p>
            </Note>
          </PopoverContent>
        </Popover>
      </dd>
    </div>
  );
}
