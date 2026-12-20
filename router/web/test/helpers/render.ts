import type { ReactNode } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";

// React rendering for component tests: one root per container, drawn before render() returns, so a test reads the DOM
// on its next line. Later state changes render when React schedules them, as in the browser.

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
