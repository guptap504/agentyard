// The editor's languages, by a file's name: each loads when a file needs
// it (its own chunk), never before.
import type { Extension } from "@codemirror/state";
import { StreamLanguage } from "@codemirror/language"; // the editor's chunk has it anyway

type Load = () => Promise<Extension>;

const js = (o: { jsx?: boolean; typescript?: boolean }): Load => () => import("@codemirror/lang-javascript").then((m) => m.javascript(o));
const shell: Load = () => import("@codemirror/legacy-modes/mode/shell").then((m) => StreamLanguage.define(m.shell));
const cpp: Load = () => import("@codemirror/lang-cpp").then((m) => m.cpp());
// The C family's other members, in CodeMirror's legacy clike mode.
const clike = (k: "csharp" | "kotlin" | "scala" | "dart"): Load => () =>
  import("@codemirror/legacy-modes/mode/clike").then((m) => StreamLanguage.define(m[k]));
const toml: Load = () => import("@codemirror/legacy-modes/mode/toml").then((m) => StreamLanguage.define(m.toml));
const docker: Load = () => import("@codemirror/legacy-modes/mode/dockerfile").then((m) => StreamLanguage.define(m.dockerFile));
const ruby: Load = () => import("@codemirror/legacy-modes/mode/ruby").then((m) => StreamLanguage.define(m.ruby));
const swift: Load = () => import("@codemirror/legacy-modes/mode/swift").then((m) => StreamLanguage.define(m.swift));
const lua: Load = () => import("@codemirror/legacy-modes/mode/lua").then((m) => StreamLanguage.define(m.lua));
const powershell: Load = () => import("@codemirror/legacy-modes/mode/powershell").then((m) => StreamLanguage.define(m.powerShell));
const ini: Load = () => import("@codemirror/legacy-modes/mode/properties").then((m) => StreamLanguage.define(m.properties));
const diff: Load = () => import("@codemirror/legacy-modes/mode/diff").then((m) => StreamLanguage.define(m.diff));
const proto: Load = () => import("@codemirror/legacy-modes/mode/protobuf").then((m) => StreamLanguage.define(m.protobuf));
const cmake: Load = () => import("@codemirror/legacy-modes/mode/cmake").then((m) => StreamLanguage.define(m.cmake));
const xml: Load = () => import("@codemirror/legacy-modes/mode/xml").then((m) => StreamLanguage.define(m.xml));
const scss: Load = () => import("@codemirror/legacy-modes/mode/css").then((m) => StreamLanguage.define(m.sCSS));
const less: Load = () => import("@codemirror/legacy-modes/mode/css").then((m) => StreamLanguage.define(m.less));
const perl: Load = () => import("@codemirror/legacy-modes/mode/perl").then((m) => StreamLanguage.define(m.perl));
const r: Load = () => import("@codemirror/legacy-modes/mode/r").then((m) => StreamLanguage.define(m.r));
const groovy: Load = () => import("@codemirror/legacy-modes/mode/groovy").then((m) => StreamLanguage.define(m.groovy));
const php: Load = () => import("@codemirror/lang-php").then((m) => m.php());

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
  cs: { name: "C#", load: clike("csharp") },
  kt: { name: "Kotlin", load: clike("kotlin") },
  kts: { name: "Kotlin", load: clike("kotlin") },
  scala: { name: "Scala", load: clike("scala") },
  dart: { name: "Dart", load: clike("dart") },
  swift: { name: "Swift", load: swift },
  rb: { name: "Ruby", load: ruby },
  rake: { name: "Ruby", load: ruby },
  gemspec: { name: "Ruby", load: ruby },
  php: { name: "PHP", load: php },
  lua: { name: "Lua", load: lua },
  pl: { name: "Perl", load: perl },
  pm: { name: "Perl", load: perl },
  r: { name: "R", load: r },
  groovy: { name: "Groovy", load: groovy },
  gradle: { name: "Groovy", load: groovy },
  ps1: { name: "PowerShell", load: powershell },
  psm1: { name: "PowerShell", load: powershell },
  psd1: { name: "PowerShell", load: powershell },
  toml: { name: "TOML", load: toml },
  dockerfile: { name: "Dockerfile", load: docker },
  ini: { name: "INI", load: ini },
  cfg: { name: "INI", load: ini },
  properties: { name: "Properties", load: ini },
  env: { name: "Env", load: ini },
  xml: { name: "XML", load: xml },
  svg: { name: "XML", load: xml },
  plist: { name: "XML", load: xml },
  xsd: { name: "XML", load: xml },
  xsl: { name: "XML", load: xml },
  csproj: { name: "XML", load: xml },
  scss: { name: "SCSS", load: scss },
  less: { name: "Less", load: less },
  diff: { name: "Diff", load: diff },
  patch: { name: "Diff", load: diff },
  proto: { name: "Protocol Buffers", load: proto },
  cmake: { name: "CMake", load: cmake },
};

// Files known by their whole name, as the extension whose language they
// have.
const byName: Record<string, string> = {
  ".bashrc": "sh", ".bash_profile": "sh", ".zshrc": "sh", ".profile": "sh", ".envrc": "sh",
  Dockerfile: "dockerfile", Containerfile: "dockerfile",
  Gemfile: "rb", Rakefile: "rb", Podfile: "rb", Vagrantfile: "rb",
  "CMakeLists.txt": "cmake", ".env": "env", ".editorconfig": "ini", ".gitconfig": "ini",
  Jenkinsfile: "groovy",
};

// languageOf is a file's language: its name, and how to load it (none:
// plain text).
export function languageOf(path: string): { name: string; load?: Load } {
  const base = path.slice(Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\")) + 1);
  const dot = base.lastIndexOf(".");
  let ext = byName[base] ?? (dot > 0 ? base.slice(dot + 1).toLowerCase() : "");
  // Dockerfile.dev, .env.local: the name says it before the extension does.
  if (/^(Dockerfile|Containerfile)\./.test(base)) ext = "dockerfile";
  else if (/^\.env\./.test(base)) ext = "env";
  return byExt[ext] ?? { name: "Plain text" };
}
