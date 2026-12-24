import { readAhead } from "../../files/listed.ts";
import { preloadFor } from "../shell/screens.tsx";

// Where a tap leads is loaded a moment before it: when a pointer, a finger or the focus comes to its button.

const at = (screen: string) => ({ parts: [screen], query: new URLSearchParams() });

/** A folder: the code of Files, and what is in it. */
export function warmFolder(ns: string, dir: string): void {
  preloadFor(at("files"), false);
  readAhead(ns, dir);
}

/** The editor, with CodeMirror. */
export function warmEditor(): void {
  preloadFor(at("edit"), false);
  void import("../../editor/codemirror.ts").catch(() => undefined);
}

/** For a link or a button: `run` once something comes to it. A finger enters it with its touch. */
export const onTheWay = (run: () => void) => ({ onPointerEnter: run, onFocus: run });
