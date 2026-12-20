import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { bracketMatching, HighlightStyle, indentOnInput, syntaxHighlighting } from "@codemirror/language";
import { getOriginalDoc, unifiedMergeView } from "@codemirror/merge";
import { Compartment, EditorState, type Extension } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLine, highlightActiveLineGutter, highlightSpecialChars, keymap, lineNumbers } from "@codemirror/view";
import { tags as t } from "@lezer/highlight";

// CodeMirror 6, loaded only when the editor opens. Special characters (bidi controls, zero-width) are drawn as
// placeholders by highlightSpecialChars, so hidden text cannot hide in a file being edited.
//
// The look is on the page's tokens (src/index.css): the editor is a card, its text, lines and marks take the theme's
// colors, and these follow the light and the dark theme by themselves. CodeMirror also has colors of its own for the
// two (matching brackets, the merge view), which it picks by a flag: createEditor keeps that flag on the page's
// theme, also when the theme changes while the editor is open.

/** Numbers and type names: the brand's gold, darkened where it stands on a light card. */
const NUMBER = "var(--cm-number)";

const highlight = HighlightStyle.define([
  { tag: [t.keyword, t.modifier, t.operatorKeyword], color: "var(--lf-link)", fontWeight: "600" },
  { tag: [t.string, t.special(t.string), t.regexp], color: "var(--chart-4)" },
  { tag: [t.number, t.bool, t.null, t.atom], color: NUMBER },
  { tag: [t.comment, t.lineComment, t.blockComment], color: "var(--muted-foreground)", fontStyle: "italic" },
  { tag: [t.heading], fontWeight: "700" },
  { tag: [t.emphasis], fontStyle: "italic" },
  { tag: [t.strong], fontWeight: "700" },
  { tag: [t.link, t.url], color: "var(--lf-link)", textDecoration: "underline" },
  { tag: [t.propertyName, t.attributeName], color: "var(--destructive)" },
  { tag: [t.typeName, t.className], color: NUMBER },
]);

/** The one color that no token gives for both themes. */
const palette = EditorView.baseTheme({
  "&light": { "--cm-number": "color-mix(in oklab, var(--chart-3) 55%, black)" },
  "&dark": { "--cm-number": "var(--chart-3)" },
});

const RING_SOFT = "color-mix(in oklab, var(--ring) 9%, transparent)";
const RING_MARK = "color-mix(in oklab, var(--ring) 30%, transparent)";

const theme = EditorView.theme({
  "&": { backgroundColor: "var(--card)", color: "var(--card-foreground)", height: "100%" },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": { fontFamily: "var(--font-mono)", lineHeight: "1.6", overscrollBehavior: "contain" },
  ".cm-content": { caretColor: "var(--ring)", padding: "12px 0 calc(env(safe-area-inset-bottom) + 24px)" },
  ".cm-line": { padding: "0 16px 0 10px" },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--ring)", borderLeftWidth: "2px" },
  ".cm-gutters": { backgroundColor: "var(--card)", color: "var(--muted-foreground)", border: "none", borderRight: "1px solid var(--border)" },
  ".cm-lineNumbers .cm-gutterElement": { padding: "0 10px 0 12px", minWidth: "2.75em" },
  ".cm-activeLine": { backgroundColor: RING_SOFT },
  ".cm-activeLineGutter": { backgroundColor: RING_SOFT, color: "var(--card-foreground)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection": { backgroundColor: RING_MARK },
  "&.cm-focused .cm-matchingBracket": { backgroundColor: RING_MARK },
  ".cm-specialChar": { color: "var(--destructive)" },
  // The merge view (a save that met someone else's change): their text as a marked block with its two buttons.
  ".cm-deletedChunk": { backgroundColor: "color-mix(in oklab, var(--destructive) 8%, transparent)", paddingLeft: "10px" },
  ".cm-deletedChunk .cm-chunkButtons": { insetInlineEnd: "8px" },
  ".cm-deletedChunk button": {
    font: "600 12px/1.2 var(--font-sans)",
    padding: "4px 10px",
    margin: "0 0 0 6px",
    border: "1px solid transparent",
    borderRadius: "999px",
    cursor: "pointer",
  },
  ".cm-deletedChunk button[name=accept]": { background: "var(--primary)", color: "var(--primary-foreground)" },
  ".cm-deletedChunk button[name=reject]": { background: "var(--card)", color: "var(--destructive)", borderColor: "color-mix(in oklab, var(--destructive) 45%, transparent)" },
  ".cm-deletedChunk button:focus-visible": { outline: "3px solid color-mix(in oklab, var(--ring) 50%, transparent)", outlineOffset: "0" },
  ".cm-collapsedLines": { color: "var(--muted-foreground)", background: "var(--muted)", fontFamily: "var(--font-sans)", fontSize: "12px" },
});

/** Whether the page shows its dark theme: the owner's choice (`data-theme` on the root, ui/App.tsx), else the system's. */
export function pageIsDark(root: Pick<Element, "getAttribute">, systemIsDark: boolean): boolean {
  const chosen = root.getAttribute("data-theme");
  return chosen === "dark" || (chosen !== "light" && systemIsDark);
}

/** Calls `onChange` with the page's theme now, and again whenever the choice or the system's setting changes. */
function followPageTheme(onChange: (dark: boolean) => void): () => void {
  const root = document.documentElement;
  const system = typeof window.matchMedia === "function" ? window.matchMedia("(prefers-color-scheme: dark)") : null;
  const tell = () => onChange(pageIsDark(root, system?.matches ?? false));
  const choice = new MutationObserver(tell);
  choice.observe(root, { attributes: true, attributeFilter: ["data-theme"] });
  system?.addEventListener("change", tell);
  tell();
  return () => {
    choice.disconnect();
    system?.removeEventListener("change", tell);
  };
}

export async function languageFor(name: string): Promise<Extension> {
  const ext = name.toLowerCase().split(".").pop() ?? "";
  switch (ext) {
    case "js":
    case "mjs":
    case "cjs":
    case "jsx":
      return (await import("@codemirror/lang-javascript")).javascript({ jsx: ext === "jsx" });
    case "ts":
    case "tsx":
      return (await import("@codemirror/lang-javascript")).javascript({ typescript: true, jsx: ext === "tsx" });
    case "json":
      return (await import("@codemirror/lang-json")).json();
    case "md":
      return (await import("@codemirror/lang-markdown")).markdown();
    case "py":
      return (await import("@codemirror/lang-python")).python();
    case "go":
      return (await import("@codemirror/lang-go")).go();
    case "rs":
      return (await import("@codemirror/lang-rust")).rust();
    case "css":
      return (await import("@codemirror/lang-css")).css();
    case "html":
    case "htm":
      return (await import("@codemirror/lang-html")).html();
    case "yaml":
    case "yml":
      return (await import("@codemirror/lang-yaml")).yaml();
    default:
      return [];
  }
}

export interface EditorHandle {
  getText(): string;
  setText(text: string): void;
  /** Shows `original` as a unified diff with accept/reject controls (conflict merge, files-api.md §11.2). */
  showMerge(original: string): void;
  hideMerge(): void;
  mergeOriginal(): string | null;
  setReadOnly(readOnly: boolean): void;
  focus(): void;
  destroy(): void;
}

export interface EditorOptions {
  doc: string;
  language: Extension;
  readOnly: boolean;
  onChange(text: string): void;
}

export function createEditor(parent: HTMLElement, opts: EditorOptions): EditorHandle {
  const merge = new Compartment();
  const readOnly = new Compartment();
  const dark = new Compartment();
  let merging = false;
  const view = new EditorView({
    parent,
    state: EditorState.create({
      doc: opts.doc,
      extensions: [
        lineNumbers(),
        highlightSpecialChars(),
        history(),
        drawSelection(),
        indentOnInput(),
        bracketMatching(),
        highlightActiveLine(),
        highlightActiveLineGutter(),
        syntaxHighlighting(highlight),
        keymap.of([...defaultKeymap, ...historyKeymap, indentWithTab]),
        EditorView.lineWrapping,
        EditorView.contentAttributes.of({ "aria-label": "File content" }),
        palette,
        theme,
        dark.of(EditorView.darkTheme.of(false)),
        opts.language,
        readOnly.of([EditorState.readOnly.of(opts.readOnly), EditorView.editable.of(!opts.readOnly)]),
        merge.of([]),
        EditorView.updateListener.of((u) => {
          if (u.docChanged) opts.onChange(u.state.doc.toString());
        }),
      ],
    }),
  });
  const stopFollowing = followPageTheme((isDark) => {
    if (view.state.facet(EditorView.darkTheme) !== isDark) view.dispatch({ effects: dark.reconfigure(EditorView.darkTheme.of(isDark)) });
  });
  return {
    getText: () => view.state.doc.toString(),
    setText(text) {
      view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text } });
    },
    showMerge(original) {
      merging = true;
      view.dispatch({ effects: merge.reconfigure(unifiedMergeView({ original, mergeControls: true, collapseUnchanged: { margin: 3, minSize: 6 } })) });
    },
    hideMerge() {
      merging = false;
      view.dispatch({ effects: merge.reconfigure([]) });
    },
    mergeOriginal: () => (merging ? getOriginalDoc(view.state).toString() : null),
    setReadOnly(ro) {
      view.dispatch({ effects: readOnly.reconfigure([EditorState.readOnly.of(ro), EditorView.editable.of(!ro)]) });
    },
    focus: () => view.focus(),
    destroy() {
      stopFollowing();
      view.destroy();
    },
  };
}
