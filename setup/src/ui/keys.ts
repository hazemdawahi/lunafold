// The keys of the person at the terminal while something runs. While somebody listens, or a wait stands on the screen,
// the terminal is raw: nothing that is typed or pasted shows up, or is left over for the next question.
import { overFor } from "../io/over.ts";
import type { Key, Keys } from "../io/types.ts";
import { onWindows } from "../lib/windows.ts";
import { bottomOf } from "./wait.ts";

export interface Terminal {
  input: NodeJS.ReadStream;
  output: NodeJS.WriteStream;
}

const KEYS: Record<string, Key> = { "\r": "enter", "\n": "enter", f: "f", F: "f", k: "k", K: "k" };
const CTRL_C = "\u0003";
const CTRL_Z = "\u001a";
/** The two pieces of a cut escape sequence come closer together than this; Escape alone is a key of its own. */
const ESCAPE_MS = 500;
/** A signal of ours has done its work by then: the run is over, or it has stopped and `fg` woke it. */
const SIGNAL_MS = 50;

/** What a raw terminal sends without its escape sequences (arrow keys, the marks of a paste), also when one is cut in two. */
export function withoutEscapes(): (text: string) => string {
  let inside: "" | "start" | "csi" | "ss3" = "";
  let at = 0;
  return (text) => {
    if (Date.now() - at > ESCAPE_MS) inside = "";
    at = Date.now();
    let rest = "";
    for (const c of text) {
      // ESC [ parameters and a last character, or ESC O and one character. A control character is never part of one.
      if (c === "\u001b") inside = "start";
      else if (c < " " || inside === "") {
        inside = "";
        rest += c;
      } else if (inside === "start") inside = c === "[" ? "csi" : c === "O" ? "ss3" : "";
      else if (inside === "ss3" || (c >= "@" && c <= "~")) inside = "";
    }
    return rest;
  };
}

export function terminalKeys({ input, output }: Terminal): Keys {
  const bottom = bottomOf(output);
  const listeners: Parameters<Keys["listen"]>[0][] = [];
  /** How many have the terminal instead of the keys: a question, a program, or a shell after Ctrl-Z. */
  let lent = 0;
  let closed = false;
  let ended = false;
  let giveBack: (() => void) | undefined;

  const tell = (key: Key) => void listeners.findLast((listener) => listener(key) !== false);
  const take = () => {
    const typed = withoutEscapes();
    // What was typed before was not meant for whoever listens now.
    let fresh = false;
    const heard = (chunk: Buffer | string) => {
      const text = chunk.toString();
      const rest = typed(text);
      if (rest.includes(CTRL_C)) {
        tell("interrupt");
        return raise("SIGINT", process.pid);
      }
      // All of the job, npx too, or the shell would not come back.
      if (rest.includes(CTRL_Z)) return onWindows() ? undefined : raise("SIGTSTP", 0); // no shell of Windows stops a program
      // One key, or one that is held down. Anything else was pasted.
      const key = KEYS[rest[0] ?? ""];
      if (fresh && key !== undefined && rest === text && [...rest].every((c) => KEYS[c] === key)) tell(key);
    };
    input.setRawMode(true);
    input.on("data", heard);
    input.resume();
    // Twice: the first may come before the terminal was read at all.
    setImmediate(() => setImmediate(() => (fresh = true)));
    return () => {
      input.off("data", heard);
      input.pause();
      input.setRawMode(false);
    };
  };
  const settle = () => {
    const wanted = input.isTTY === true && !closed && !ended && lent === 0 && (listeners.length > 0 || bottom.waits());
    if (wanted) giveBack ??= take();
    else {
      giveBack?.();
      giveBack = undefined;
    }
  };
  /** Leaves the terminal in its normal state until the function is called; `back` gives the bottom of the screen back. */
  const leave = (back: () => void) => {
    lent++;
    settle();
    return () => {
      lent--;
      if (closed) return;
      back();
      settle();
    };
  };
  const close = () => {
    if (!closed) bottom.close();
    closed = true;
    listeners.length = 0;
    settle();
    // A question that hides what is typed may have the terminal right now.
    if (input.isTTY === true) input.setRawMode(false);
  };
  /**
   * Raises a signal, with the terminal in its normal state. Whoever still runs then goes on: after `fg`, or when the
   * Ctrl-C was meant for a program that had just ended. The timer also keeps the process until the signal has come:
   * without the keys, nothing else may.
   */
  const raise = (signal: NodeJS.Signals, pid: number) => {
    const over = overFor();
    const back = leave(bottom.leave());
    // On Windows `kill` ends the process at once and tells it nothing.
    if (onWindows()) process.emit("SIGINT", "SIGINT");
    else process.kill(pid, signal);
    setTimeout(() => {
      if (over()) return;
      // The window may have another size by now.
      if (!onWindows()) process.kill(process.pid, "SIGWINCH");
      back();
    }, SIGNAL_MS);
  };

  if (input.isTTY === true) {
    const end = () => {
      if (ended) return;
      ended = true;
      settle();
      tell("end");
    };
    input.on("end", end);
    // A terminal that was closed.
    input.on("error", end);
    bottom.watch(settle);
  }
  return {
    listen(listener) {
      if (closed) return () => undefined;
      listeners.push(listener);
      settle();
      if (ended && input.isTTY === true) queueMicrotask(() => tell("end"));
      return () => {
        const i = listeners.indexOf(listener);
        if (i >= 0) listeners.splice(i, 1);
        settle();
      };
    },
    async lend(work, waits = false) {
      const back = leave(waits ? () => undefined : bottom.leave(true));
      try {
        return await work();
      } finally {
        back();
      }
    },
    close,
  };
}
