// The editor's languages, by a file's name: each loads when a file needs
// it (its own chunk), never before.
import type { Extension } from "@codemirror/state";
import { StreamLanguage } from "@codemirror/language"; // the editor's chunk has it anyway

type Load = () => Promise<Extension>;

const js = (o: { jsx?: boolean; typescript?: boolean }): Load => () => import("@codemirror/lang-javascript").then((m) => m.javascript(o));
const shell: Load = () => import("@codemirror/legacy-modes/mode/shell").then((m) => StreamLanguage.define(m.shell));
const cpp: Load = () => import("@codemirror/lang-cpp").then((m) => m.cpp());

const byExt: Record<string, { name: string; load: Load }> = {
  go: { name: "Go", load: () => import("@codemirror/lang-go").then((m) => m.go()) },
  js: { name: "JavaScript", load: js({}) },
  mjs: { name: "JavaScript", load: js({}) },
  cjs: { name: "JavaScript", load: js({}) },
  jsx: { name: "JSX", load: js({ jsx: true }) },
  ts: { name: "TypeScript", load: js({ typescript: true }) },
  mts: { name: "TypeScript", load: js({ typescript: true }) },
  cts: { name: "TypeScript", load: js({ typescript: true }) },
  tsx: { name: "TSX", load: js({ jsx: true, typescript: true }) },
  py: { name: "Python", load: () => import("@codemirror/lang-python").then((m) => m.python()) },
  pyi: { name: "Python", load: () => import("@codemirror/lang-python").then((m) => m.python()) },
  rs: { name: "Rust", load: () => import("@codemirror/lang-rust").then((m) => m.rust()) },
  json: { name: "JSON", load: () => import("@codemirror/lang-json").then((m) => m.json()) },
  yaml: { name: "YAML", load: () => import("@codemirror/lang-yaml").then((m) => m.yaml()) },
  yml: { name: "YAML", load: () => import("@codemirror/lang-yaml").then((m) => m.yaml()) },
  md: { name: "Markdown", load: () => import("@codemirror/lang-markdown").then((m) => m.markdown()) },
  markdown: { name: "Markdown", load: () => import("@codemirror/lang-markdown").then((m) => m.markdown()) },
  html: { name: "HTML", load: () => import("@codemirror/lang-html").then((m) => m.html()) },
  htm: { name: "HTML", load: () => import("@codemirror/lang-html").then((m) => m.html()) },
  css: { name: "CSS", load: () => import("@codemirror/lang-css").then((m) => m.css()) },
  sql: { name: "SQL", load: () => import("@codemirror/lang-sql").then((m) => m.sql()) },
  java: { name: "Java", load: () => import("@codemirror/lang-java").then((m) => m.java()) },
  c: { name: "C", load: cpp },
  h: { name: "C", load: cpp },
  cc: { name: "C++", load: cpp },
  cpp: { name: "C++", load: cpp },
  cxx: { name: "C++", load: cpp },
  hpp: { name: "C++", load: cpp },
  hh: { name: "C++", load: cpp },
  hxx: { name: "C++", load: cpp },
  sh: { name: "Shell", load: shell },
  bash: { name: "Shell", load: shell },
  zsh: { name: "Shell", load: shell },
};

// Shell files known by their whole name.
const byName: Record<string, string> = { ".bashrc": "sh", ".bash_profile": "sh", ".zshrc": "sh", ".profile": "sh", ".envrc": "sh" };

// languageOf is a file's language: its name, and how to load it (none:
// plain text).
export function languageOf(path: string): { name: string; load?: Load } {
  const base = path.slice(path.lastIndexOf("/") + 1);
  const dot = base.lastIndexOf(".");
  const ext = byName[base] ?? (dot > 0 ? base.slice(dot + 1).toLowerCase() : "");
  return byExt[ext] ?? { name: "Plain text" };
}
