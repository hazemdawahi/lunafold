import { byFinger } from "./device.ts";

// The phone's keyboard (contracts/DECISIONS.md D-411). Safari and Chrome shrink only the visual viewport when it opens:
// the page keeps its height, and what stands at its foot is under the keyboard. While a field has the focus, the height
// and the top of what is really in view go to CSS as `--app-height` and `--app-top`; the shell and the sheets end there
// (`100dvh` and `0` without them). `data-keyboard="open"` on <html> says that the keyboard itself is up.

/** Under this the view shrank by something else: a bar over the keys, the browser's own toolbar. */
const KEYBOARD_MIN_PX = 150;

export interface View {
  width: number;
  height: number;
  top: number;
  /** Above 1 the page is zoomed: the view is small because it is close, not because something covers it. */
  scale: number;
}

export interface Fit {
  height: number;
  top: number;
  keyboard: boolean;
}

/**
 * What the page has to fit in: null while nothing is typed in, or while the page is zoomed. `tallest` is the most the
 * view has had at this width, so that a phone turned on its side is measured against itself.
 */
export function fitTo(view: View, tallest: number, typing: boolean): Fit | null {
  if (!typing || view.scale > 1.01) return null;
  return { height: Math.round(view.height), top: Math.max(0, Math.round(view.top)), keyboard: tallest - view.height >= KEYBOARD_MIN_PX };
}

/** Whether `el` raises a keyboard. */
export function takesText(el: Element | null): boolean {
  if (el instanceof HTMLTextAreaElement) return !el.readOnly && !el.disabled;
  if (el instanceof HTMLInputElement) return !el.readOnly && !el.disabled && !/^(button|checkbox|color|file|image|radio|range|reset|submit)$/.test(el.type);
  return el instanceof HTMLElement && el.isContentEditable;
}

/** Called once (main.tsx). Returns what takes it away again, for a test. */
export function installKeyboard(): () => void {
  const vv = window.visualViewport;
  if (!vv) return () => undefined;
  const root = document.documentElement;
  const tallest = new Map<number, number>();
  let frame = 0;
  const apply = () => {
    frame = 0;
    const view = { width: Math.round(vv.width), height: vv.height, top: vv.offsetTop, scale: vv.scale };
    if (view.scale <= 1.01) tallest.set(view.width, Math.max(tallest.get(view.width) ?? 0, view.height));
    const field = document.activeElement;
    // With a mouse there is no keyboard on the screen, and the window's own height is right without us.
    const fit = fitTo(view, tallest.get(view.width) ?? view.height, takesText(field) && byFinger());
    if (!fit) {
      root.style.removeProperty("--app-height");
      root.style.removeProperty("--app-top");
      delete root.dataset.keyboard;
      return;
    }
    const opened = fit.keyboard && root.dataset.keyboard !== "open";
    root.style.setProperty("--app-height", `${fit.height}px`);
    root.style.setProperty("--app-top", `${fit.top}px`);
    if (fit.keyboard) root.dataset.keyboard = "open";
    else delete root.dataset.keyboard;
    // The browser moved the field into view before the page got lower; now the page scrolls it there itself.
    if (opened) field?.scrollIntoView({ block: "nearest" });
  };
  const soon = () => {
    if (frame === 0) frame = requestAnimationFrame(apply);
  };
  vv.addEventListener("resize", soon);
  vv.addEventListener("scroll", soon);
  document.addEventListener("focusin", soon);
  document.addEventListener("focusout", soon);
  apply();
  return () => {
    vv.removeEventListener("resize", soon);
    vv.removeEventListener("scroll", soon);
    document.removeEventListener("focusin", soon);
    document.removeEventListener("focusout", soon);
    if (frame !== 0) cancelAnimationFrame(frame);
  };
}
