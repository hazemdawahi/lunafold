// What the owner's device is like, for what a script decides; the styles ask the same with @media. The width of a window
// says nothing about it: one gets narrow on a laptop too.

const matches = (query: string, unknown = false): boolean => (typeof window.matchMedia === "function" ? window.matchMedia(query).matches : unknown);

/** A finger points at the page: a field that takes the focus raises a keyboard over it, and what moves gets no taps. */
export const byFinger = (): boolean => matches("(pointer: coarse)");

/** A mouse does, and with it comes a keyboard that covers no part of the page. */
export const hasMouse = (): boolean => matches("(hover: hover) and (pointer: fine)", true);

/** It asks for less motion. */
export const lessMotion = (): boolean => matches("(prefers-reduced-motion: reduce)");
