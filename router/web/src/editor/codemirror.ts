import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { bracketMatching, HighlightStyle, indentOnInput, syntaxHighlighting } from "@codemirror/language";
import { getOriginalDoc, unifiedMergeView } from "@codemirror/merge";
import { Compartment, EditorState, Transaction, type Extension } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLine, highlightActiveLineGutter, highlightSpecialChars, keymap, lineNumbers } from "@codemirror/view";
import { tags as t } from "@lezer/highlight";
import { difference } from "../files/editorDoc.ts";

// CodeMirror 6, loaded only when the editor opens. Special characters (bidi controls, zero-width) are drawn as
// placeholders by highlightSpecialChars, so hidden text cannot hide in a file being edited.
//
// The look is on the page's tokens (src/index.css): the text stands on the page itself, at the place where the file's
// own page shows it, in the colors of the app's other code. They follow the light and the dark theme by themselves.
// CodeMirror also has colors of its own for the two (matching brackets, the merge view), which it picks by a flag:
// createEditor keeps that flag on the page's theme, also when the theme changes while the editor is open.

const NAME = "var(--code-name)";

/**
 * The colours of code, as a message, a diff and the file's own page have them (src/render/highlight.ts): the same word
 * is the same colour there and here. test/editorLook.test.ts holds the two together.
 */
export const codeLook = HighlightStyle.define([
  { tag: [t.keyword, t.controlKeyword, t.definitionKeyword, t.moduleKeyword, t.operatorKeyword, t.modifier, t.self, t.null, t.bool, t.atom], color: "var(--code-keyword)" },
  { tag: [t.string, t.special(t.string), t.regexp, t.character, t.attributeValue, t.escape], color: "var(--code-string)" },
  { tag: [t.number, t.integer, t.float, t.unit, t.color], color: "var(--code-number)" },
  { tag: [t.function(t.variableName), t.function(t.definition(t.variableName)), t.function(t.propertyName), t.function(t.definition(t.propertyName)), t.macroName, t.labelName], color: NAME },
  { tag: [t.typeName, t.className, t.namespace, t.tagName, t.annotation, t.standard(t.typeName), t.attributeName], color: "var(--code-tag)" },
  { tag: [t.comment, t.lineComment, t.blockComment, t.docComment, t.processingInstruction, t.meta], color: "var(--code-comment)" },
]);

/** In data and styles the names are what one looks for; in a program a property is one word of many. */
export const nameLook = HighlightStyle.define([{ tag: [t.propertyName, t.definition(t.propertyName)], color: NAME }]);

/** A Markdown file as it is written: everywhere else it shows as a page. */
const markdownLook = HighlightStyle.define([
  { tag: [t.heading, t.strong], fontWeight: "700" },
  { tag: [t.emphasis], fontStyle: "italic" },
  { tag: [t.link, t.url], color: "var(--lf-link)", textDecoration: "underline" },
]);

const RING_SOFT = "color-mix(in oklab, var(--ring) 9%, transparent)";
const RING_MARK = "color-mix(in oklab, var(--ring) 30%, transparent)";

const theme = EditorView.theme({
  "&": { backgroundColor: "transparent", color: "var(--foreground)", height: "100%" },
  "&.cm-focused": { outline: "none" },
  // One column of 760 px in the middle of the page, while the whole page scrolls it. The numbers, of two digits, begin at
  // its edge: what the gutter has to their left hangs out of it (`--editor-hang`).
  ".cm-scroller": {
    fontFamily: "var(--font-mono)",
    fontFeatureSettings: '"calt" 0',
    lineHeight: "inherit",
    overscrollBehavior: "contain",
    paddingInline: "calc(max(var(--gutter, 0px), (100% - var(--column, 760px)) / 2) - var(--editor-hang, 0px))",
  },
  ".cm-content": { caretColor: "var(--ring)", padding: "8px 0 calc(env(safe-area-inset-bottom) + 32px)" },
  ".cm-line": { padding: "0 10px" },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--ring)", borderLeftWidth: "2px" },
  ".cm-gutters": { backgroundColor: "transparent", color: "var(--muted-foreground)", border: "none" },
  ".cm-lineNumbers .cm-gutterElement": { padding: "0 8px 0 4px", minWidth: "2.5em" },
  ".cm-activeLine": { backgroundColor: RING_SOFT, borderRadius: "0 8px 8px 0" },
  ".cm-activeLineGutter": { backgroundColor: RING_SOFT, color: "var(--foreground)", borderRadius: "8px 0 0 8px" },
  // The line one is at, once one is in the text.
  "&:not(.cm-focused) .cm-activeLine, &:not(.cm-focused) .cm-activeLineGutter": { backgroundColor: "transparent" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection": { backgroundColor: RING_MARK },
  "&.cm-focused .cm-matchingBracket": { backgroundColor: RING_MARK },
  ".cm-specialChar": { color: "var(--destructive)" },
  // The merge view (a save that met someone else's change): their lines as a marked block with its two buttons.
  "&.cm-merge-b .cm-changedLine, .cm-inlineChangedLine": { backgroundColor: "color-mix(in oklab, var(--foreground) 5%, transparent)" },
  "&.cm-merge-b .cm-changedText, &.cm-merge-b .cm-deletedChunk .cm-deletedText": { background: "color-mix(in oklab, var(--ring) 28%, transparent)", borderRadius: "3px" },
  ".cm-deletedChunk": { backgroundColor: "color-mix(in oklab, var(--ring) 14%, transparent)", padding: "6px 10px", borderRadius: "12px" },
  ".cm-deletedChunk .cm-chunkButtons": { position: "static", display: "flex", gap: "6px", marginBottom: "4px" },
  ".cm-deletedChunk button": {
    font: "600 13px/1.2 var(--font-sans)",
    minHeight: "32px",
    padding: "0 14px",
    margin: "0",
    border: "none",
    borderRadius: "999px",
    cursor: "pointer",
  },
  "@media (pointer: coarse)": { ".cm-deletedChunk button": { minHeight: "44px" } },
  ".cm-deletedChunk button[name=accept], .cm-deletedChunk button[name=reject]": { background: "var(--background)", color: "var(--foreground)", boxShadow: "inset 0 0 0 1px var(--input)" },
  ".cm-deletedChunk button:focus-visible": { outline: "3px solid var(--ring)", outlineOffset: "0" },
  ".cm-collapsedLines": { color: "var(--muted-foreground)", background: "none", fontFamily: "var(--font-sans)", fontSize: "13px" },
});

/**
 * In each marked block of the merge view. CodeMirror's own two answer a mouse alone; these take the keyboard too, and
 * then the focus goes on in the text (`toText`), since the button goes with its block.
 */
const mergeButton = (toText: () => void) => (type: "accept" | "reject", choose: (e: MouseEvent) => void) => {
  const b = document.createElement("button");
  b.type = "button";
  b.name = type;
  b.textContent = type === "accept" ? "Keep yours" : "Use theirs";
  // A mouse leaves the focus where it is in the text, and a finger does not open the keyboard.
  b.onmousedown = (e) => e.preventDefault();
  b.onclick = (e) => {
    choose(e);
    if (e.detail === 0) toText();
  };
  return b;
};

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
      return [(await import("@codemirror/lang-json")).json(), syntaxHighlighting(nameLook)];
    case "md":
      return [(await import("@codemirror/lang-markdown")).markdown(), syntaxHighlighting(markdownLook)];
    case "py":
      return (await import("@codemirror/lang-python")).python();
    case "go":
      return (await import("@codemirror/lang-go")).go();
    case "rs":
      return (await import("@codemirror/lang-rust")).rust();
    case "css":
      return [(await import("@codemirror/lang-css")).css(), syntaxHighlighting(nameLook)];
    case "html":
    case "htm":
      return (await import("@codemirror/lang-html")).html();
    case "yaml":
    case "yml":
      return [(await import("@codemirror/lang-yaml")).yaml(), syntaxHighlighting(nameLook)];
    default:
      return [];
  }
}

export interface EditorHandle {
  getText(): string;
  /** Another text, by the one stretch that differs: the lines around it stay where they are, and so does the cursor. */
  setText(text: string): void;
  /** The same for a change that came from another machine: undo leaves it alone. */
  follow(text: string): void;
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
  /** The id of the words that say how the keyboard leaves the text: Tab stays in it. */
  describedBy: string;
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
        syntaxHighlighting(codeLook),
        keymap.of([...defaultKeymap, ...historyKeymap, indentWithTab]),
        EditorView.lineWrapping,
        EditorView.contentAttributes.of({ "aria-label": "File content", "aria-describedby": opts.describedBy }),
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
      view.dispatch({ changes: difference(view.state.doc.toString(), text) });
    },
    follow(text) {
      view.dispatch({ changes: difference(view.state.doc.toString(), text), annotations: Transaction.addToHistory.of(false) });
    },
    showMerge(original) {
      merging = true;
      view.dispatch({ effects: merge.reconfigure(unifiedMergeView({ original, mergeControls: mergeButton(() => view.focus()), gutter: false, collapseUnchanged: { margin: 3, minSize: 6 } })) });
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
