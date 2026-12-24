import type { ReactNode } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { Modal } from "../../src/ui/kit.tsx";
import { Question } from "../../src/ui/machines/questions.ts";

// React rendering for component tests: one root per container, drawn before render() returns, so a test reads the DOM
// on its next line. Later state changes render when React schedules them, as in the browser.

// Sheets and questions are a download of their own, which a page has once it is idle (ui/shell/screens.tsx `warm`). Here
// they are ready before a test begins, so that one shows in the render that asks for it.
Modal.preload();
await import("../../src/ui/kitDialogs.tsx");
// The questions of Machines and Settings are another such download (ui/machines/questions.ts).
Question.preload();
await import("../../src/ui/machines/QuestionDialog.tsx");
await new Promise((resolve) => setTimeout(resolve, 0));

const roots = new WeakMap<Element, Root>();

/** Renders `node` into `el`; `null` unmounts what was rendered there. */
export function render(node: ReactNode, el: Element): void {
  let root = roots.get(el);
  if (node === null) {
    root?.unmount();
    roots.delete(el);
    return;
  }
  if (!root) {
    root = createRoot(el);
    roots.set(el, root);
  }
  const r = root;
  flushSync(() => r.render(node));
}

/** Types into a field React controls: the value is set below React's own setter, then the input event bubbles to it. */
export function typeInto(el: HTMLInputElement, value: string): void {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}
