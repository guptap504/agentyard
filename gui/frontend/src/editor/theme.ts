// The editor's look: the app's own colours (its CSS variables, so it
// can't drift from the rest of the app), and the terminal's palette for
// the syntax, so code reads the same here as in a shell. Both are CSS
// variables the theme sets (lib/theme.ts: --ansi-* is the palette for the
// app's light or dark), so a theme change restyles every editor at once;
// only CodeMirror's own light or dark base is reconfigured.
import { Compartment, type Extension } from "@codemirror/state";
import { EditorView, ViewPlugin } from "@codemirror/view";
import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { tags as t } from "@lezer/highlight";
import { isDark, onTheme } from "@/lib/theme";

// term is the palette, by its names in term/theme.json.
const term = new Proxy({} as Record<string, string>, { get: (_, k) => `var(--ansi-${String(k)})` });

const chrome = EditorView.theme(
  {
    "&": { color: "var(--foreground)", backgroundColor: "var(--background)", height: "100%", fontSize: "12.5px" },
    ".cm-scroller": { fontFamily: "'Geist Mono Variable', ui-monospace, SFMono-Regular, Menlo, monospace", lineHeight: "1.55" },
    ".cm-content": { caretColor: term.cursor },
    ".cm-cursor, .cm-dropCursor": { borderLeftColor: term.cursor },
    "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection": {
      backgroundColor: term.selectionBackground,
    },
    ".cm-activeLine": { backgroundColor: "color-mix(in oklch, var(--accent) 45%, transparent)" },
    ".cm-activeLineGutter": { backgroundColor: "color-mix(in oklch, var(--accent) 45%, transparent)", color: "var(--foreground)" },
    ".cm-gutters": { backgroundColor: "var(--background)", color: "color-mix(in oklch, var(--muted-foreground) 70%, transparent)", border: "none" },
    ".cm-lineNumbers .cm-gutterElement": { padding: "0 8px 0 12px" },
    ".cm-foldPlaceholder": { backgroundColor: "var(--muted)", border: "none", color: "var(--muted-foreground)" },
    ".cm-selectionMatch": { backgroundColor: "color-mix(in oklch, " + term.blue + " 25%, transparent)" },
    "&.cm-focused .cm-matchingBracket": { backgroundColor: "color-mix(in oklch, " + term.green + " 25%, transparent)", outline: "none" },
    "&.cm-focused .cm-nonmatchingBracket": { backgroundColor: "color-mix(in oklch, " + term.red + " 30%, transparent)" },
    ".cm-searchMatch": { backgroundColor: "color-mix(in oklch, " + term.yellow + " 25%, transparent)", outline: "1px solid color-mix(in oklch, " + term.yellow + " 50%, transparent)" },
    ".cm-searchMatch.cm-searchMatch-selected": { backgroundColor: "color-mix(in oklch, " + term.yellow + " 45%, transparent)" },
    ".cm-panels": { backgroundColor: "var(--card)", color: "var(--card-foreground)" },
    ".cm-panels.cm-panels-top": { borderBottom: "1px solid var(--border)" },
    ".cm-panels.cm-panels-bottom": { borderTop: "1px solid var(--border)" },
    ".cm-panel.cm-search": { padding: "6px 8px", fontFamily: "var(--font-sans)", fontSize: "12px" },
    ".cm-panel.cm-search label": { color: "var(--muted-foreground)" },
    ".cm-textfield": {
      backgroundColor: "var(--background)",
      border: "1px solid var(--input)",
      borderRadius: "5px",
      color: "var(--foreground)",
      padding: "2px 6px",
      fontSize: "12px",
    },
    ".cm-textfield:focus": { outline: "1px solid var(--ring)" },
    ".cm-button": {
      backgroundImage: "none",
      backgroundColor: "var(--secondary)",
      color: "var(--secondary-foreground)",
      border: "1px solid var(--border)",
      borderRadius: "5px",
      padding: "2px 8px",
      fontSize: "12px",
    },
    ".cm-button:active": { backgroundImage: "none", backgroundColor: "var(--accent)" },
    ".cm-panel button[name=close]": { color: "var(--muted-foreground)" },
    ".cm-tooltip": { backgroundColor: "var(--popover)", color: "var(--popover-foreground)", border: "1px solid var(--border)", borderRadius: "6px" },
    ".cm-tooltip-autocomplete > ul > li[aria-selected]": { backgroundColor: "var(--accent)", color: "var(--accent-foreground)" },
    ".cm-tooltip .cm-tooltip-arrow:before": { borderTopColor: "var(--border)", borderBottomColor: "var(--border)" },
    ".cm-tooltip .cm-tooltip-arrow:after": { borderTopColor: "var(--popover)", borderBottomColor: "var(--popover)" },
    // The merge view: theirs and yours.
    ".cm-changedLine": { backgroundColor: "color-mix(in oklch, " + term.blue + " 12%, transparent)" },
    "&.cm-merge-a .cm-changedLine, .cm-deletedChunk": { backgroundColor: "color-mix(in oklch, " + term.red + " 12%, transparent)" },
    "&.cm-merge-b .cm-changedLine": { backgroundColor: "color-mix(in oklch, " + term.green + " 12%, transparent)" },
    "&.cm-merge-a .cm-changedText, .cm-deletedChunk .cm-deletedText": { background: "color-mix(in oklch, " + term.red + " 35%, transparent)" },
    "&.cm-merge-b .cm-changedText": { background: "color-mix(in oklch, " + term.green + " 35%, transparent)" },
    ".cm-changeGutter": { width: "3px", paddingLeft: "0" },
    "&.cm-merge-a .cm-changedLineGutter": { background: term.red },
    "&.cm-merge-b .cm-changedLineGutter": { background: term.green },
  },
);

const syntax = HighlightStyle.define(
  [
    { tag: [t.keyword, t.modifier, t.controlKeyword, t.operatorKeyword, t.definitionKeyword, t.moduleKeyword], color: term.magenta },
    { tag: [t.string, t.special(t.string), t.regexp, t.character], color: term.green },
    { tag: [t.number, t.bool, t.null, t.atom, t.literal], color: term.yellow },
    { tag: [t.comment, t.lineComment, t.blockComment, t.docComment], color: term.brightBlack, fontStyle: "italic" },
    { tag: [t.function(t.variableName), t.function(t.propertyName), t.macroName], color: term.brightBlue },
    { tag: [t.typeName, t.className, t.namespace, t.standard(t.typeName)], color: term.cyan },
    { tag: [t.definition(t.variableName), t.definition(t.propertyName)], color: term.foreground },
    { tag: [t.propertyName, t.attributeName], color: term.blue },
    { tag: [t.tagName, t.angleBracket], color: term.red },
    { tag: [t.operator, t.punctuation, t.separator, t.bracket], color: "color-mix(in oklch, var(--foreground) 70%, transparent)" },
    { tag: [t.meta, t.processingInstruction, t.annotation], color: term.brightYellow },
    { tag: t.heading, color: term.brightBlue, fontWeight: "600" },
    { tag: [t.link, t.url], color: term.cyan, textDecoration: "underline" },
    { tag: t.emphasis, fontStyle: "italic" },
    { tag: t.strong, fontWeight: "600" },
    { tag: t.strikethrough, textDecoration: "line-through" },
    { tag: t.invalid, color: term.brightRed },
    { tag: [t.self, t.special(t.variableName)], color: term.red },
    { tag: t.escape, color: term.cyan },
  ],
);

// The views open now, for a theme change. A file's state is kept while
// another is shown (Editor.tsx), so one shown again after a change is
// brought up to date then.
const scheme = new Compartment();
const views = new Set<EditorView>();
const rescheme = (v: EditorView) => {
  if (v.state.facet(EditorView.darkTheme) !== isDark()) v.dispatch({ effects: scheme.reconfigure(EditorView.darkTheme.of(isDark())) });
};
const track = ViewPlugin.define((v) => {
  views.add(v);
  queueMicrotask(() => views.has(v) && rescheme(v)); // not while the view is being set up
  return { destroy: () => void views.delete(v) };
});
onTheme(() => views.forEach(rescheme));

// editorTheme is an editor's look, in the theme now.
export function editorTheme(): Extension {
  return [chrome, syntaxHighlighting(syntax), scheme.of(EditorView.darkTheme.of(isDark())), track];
}
