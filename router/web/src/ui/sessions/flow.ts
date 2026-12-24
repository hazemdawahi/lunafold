import { useEffect, useRef, useState } from "react";
import { lessMotion } from "../motion.ts";

// A reply comes in pieces of a few words. Shown as they come they push the text along in steps; let out a little with
// every frame, they read as one line that is being written. What is far behind (a page that was hidden, a reply that was
// opened in its middle) shows at once, and with less motion everything does.

/** More than this behind is not caught up with, but shown. */
const JUMP = 600;
/** The part of what is left that one 60th of a second lets out. */
const PART = 0.16;

/** Not between the two halves of a character. */
const whole = (text: string, n: number): number => (n < text.length && /[\ud800-\udbff]/.test(text[n - 1] ?? "") ? n + 1 : n);

/** As much of `text` as is let out by now. While `live` is false and nothing is left to let out, it is the text itself. */
export function useFlow(text: string, live: boolean): string {
  const [shown, setShown] = useState(text.length);
  const now = useRef({ text, shown: text.length, frame: 0, last: 0 });
  const s = now.current;
  // Other words in the place of these: a record that says it differently.
  if (!text.startsWith(s.text.slice(0, s.shown))) s.shown = text.length;
  s.text = text;
  if (text.length - s.shown > JUMP) s.shown = text.length;
  useEffect(() => {
    if (s.shown >= s.text.length) return;
    if (lessMotion() || document.visibilityState !== "visible") {
      s.shown = s.text.length;
      setShown(s.shown);
      return;
    }
    if (s.frame) return;
    s.last = performance.now();
    const step = (at: number) => {
      s.frame = 0;
      const left = s.text.length - s.shown;
      if (left <= 0) return;
      const frames = Math.min(6, Math.max(0.4, (at - s.last) / 16.7));
      s.last = at;
      // The last words of a reply that has ended come out faster.
      s.shown = whole(s.text, Math.min(s.text.length, s.shown + Math.ceil(Math.max(1.5 * frames, left * (1 - (1 - PART) ** frames)))));
      setShown(s.shown);
      if (s.shown < s.text.length) s.frame = requestAnimationFrame(step);
    };
    s.frame = requestAnimationFrame(step);
  }, [text, live, s]);
  useEffect(
    () => () => {
      cancelAnimationFrame(s.frame);
      s.frame = 0;
    },
    [s],
  );
  return Math.max(shown, s.shown) >= text.length ? text : text.slice(0, Math.max(shown, s.shown));
}
