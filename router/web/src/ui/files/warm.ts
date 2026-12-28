import { readAhead } from "../../files/listed.ts";
import { EditorScreen } from "../shell/screenParts.tsx";

// Where a tap leads is loaded a moment before it: when a pointer, a finger or the focus comes to its button.

/** A folder: the code of Files, and what is in it. Only the tabs of a project ask for it (projects/ProjectTabs.tsx). */
export function warmFolder(ns: string, dir: string): void {
  void import("../shell/parts/ours/files.ts").catch(() => undefined);
  readAhead(ns, dir);
}

/** The editor, with CodeMirror. */
export function warmEditor(): void {
  void EditorScreen.preload();
  void import("../../editor/codemirror.ts").catch(() => undefined);
}

/** For a link or a button: `run` once something comes to it. A finger enters it with its touch. */
export const onTheWay = (run: () => void) => ({ onPointerEnter: run, onFocus: run });
