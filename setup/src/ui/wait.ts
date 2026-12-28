// The bottom of the screen: a line that says what goes on, alone or under a code to scan. It is the only part that
// changes, and every other line stands above it. A terminal has one, whoever writes to it: the output draws there, and the
// keys take it away while a question or another program has the terminal.
import { lay, type Look, lookOf, paint, plain, styled, widthOf } from "./look.ts";

const FRAMES = ["⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"];
const ASCII_FRAMES = ["-", "\\", "|", "/"];
const FRAME_MS = 80;
/** A window that is pulled to another size changes many times: the bottom is drawn again when it rests. */
const REST_MS = 100;
/** The seconds are told from here on: a short wait needs none. */
const TOLD_MS = 3_000;

const HIDE_CURSOR = "\u001b[?25l";
const SHOW_CURSOR = "\u001b[?25h";

/** A wait that has not ended. */
export interface Live {
  words: string;
  since: number;
  /** What stands over its line, for the window as it is now. */
  head: () => string[];
}
export interface Bottom {
  show(live: Live): void;
  /** Its words or its head are others now. */
  changed(live: Live): void;
  end(live: Live): void;
  /** Prints lines over it. While a question or another program has the terminal they wait until its end. */
  above(print: () => void): void;
  /** Writes another program's text. While its line has no end, such as a question's, nothing is drawn behind it. */
  raw(text: string): void;
  /**
   * Leaves the terminal to something else, with its cursor, until the function is called. `writes`: a question or a
   * program, whose text and answer no line of ours may cut.
   */
  leave(writes?: boolean): () => void;
  /** The end of the run: lines that waited are printed now, and nothing is drawn any more. */
  close(): void;
  waits(): boolean;
  /** `told` hears when the first wait starts and the last one ends. */
  watch(told: () => void): void;
}

/** At a terminal the way back to the left too: a program that has it can have turned that off, as `ssh -t` does. */
export const lineEnd = (stream: NodeJS.WriteStream): string => (stream.isTTY ? "\r\n" : "\n");
export const linesTo = (stream: NodeJS.WriteStream, lines: string[]): string => lines.map((line) => line + lineEnd(stream)).join("");

/**
 * The line of a wait in one row. In a small window its last sentences are left out, but one that no-break spaces hold
 * together goes last of all: it names a key. Then a size at its end goes, then its words are cut.
 */
export function waitLine(look: Look, words: string, ms: number): string {
  const s = Math.floor(ms / 1000);
  const time = ms < TOLD_MS ? "" : ` (${s < 60 ? "" : `${Math.floor(s / 60)} min `}${s % 60} s)`;
  /** The seconds stand at the end of the first sentence. */
  const timed = (line: string) => line.replace(/(?=\.(?: |$))|$/, time);
  const fits = (line: string) => widthOf(timed(line)) <= look.columns() - 5;
  const sentences = plain(words).replaceAll("\n", " ").split(/(?<=[.?!]) /);
  while (sentences.length > 1 && !fits(sentences.join(" "))) sentences.splice(sentences.findLastIndex((sentence) => !sentence.includes("\u00a0")), 1);
  const all = sentences.join(" ");
  const line = [...(fits(all) ? all : all.replace(/ \([^()]*\)(?=\.?$)/, ""))];
  while (line.length > 0 && !fits(line.join(""))) line.pop();
  const frames = look.unicode ? FRAMES : ASCII_FRAMES;
  const frame = frames[Math.floor(ms / FRAME_MS) % frames.length] ?? "";
  return `  ${paint(look, "violet", frame)} ${styled(look, timed(line.join("")), (text) => paint(look, "grey", text))}`;
}

/** `print` for lines that wait while something else has the terminal: they would land in what the person types there. */
function patient(print: (lines: () => void) => void) {
  const waiting: (() => void)[] = [];
  let lent = 0;
  const release = () => waiting.splice(0).forEach(print);
  return {
    print: (lines: () => void): void => {
      if (lent > 0) waiting.push(lines);
      else print(lines);
    },
    lend: () => void lent++,
    giveBack: () => {
      if (--lent === 0) release();
    },
    close: () => {
      lent = Number.NEGATIVE_INFINITY;
      release();
    },
  };
}

const bottoms = new WeakMap<NodeJS.WriteStream, Bottom>();
export function bottomOf(stream: NodeJS.WriteStream): Bottom {
  const found = bottoms.get(stream);
  if (found !== undefined) return found;
  const look = lookOf(stream);
  // A terminal that was closed answers with an error: the signal that comes with it ends the run.
  if (stream.isTTY) stream.on("error", () => undefined);
  const made = look.color ? moving(stream, look) : printed(stream, look);
  bottoms.set(stream, made);
  return made;
}

/** Calls `redraw` when the window has another size and rests. */
function onResize(stream: NodeJS.WriteStream, pulled: () => void, redraw: () => void): void {
  let timer: NodeJS.Timeout | undefined;
  stream.on("resize", () => {
    pulled();
    clearTimeout(timer);
    timer = setTimeout(redraw, REST_MS).unref();
  });
}

/** Where lines can change. */
function moving(stream: NodeJS.WriteStream, look: Look): Bottom {
  const lives: Live[] = [];
  /** There when the keys are heard: they give the cursor back at Ctrl-Z. Without them it stays visible. */
  let told: (() => void) | undefined;
  /**
   * What stands there; nothing is below it. The cursor waits at the start of its last line: a terminal that breaks its
   * lines anew for a smaller window moves the text behind the cursor, or cuts it, but not the cursor.
   */
  let drawn: string[] = [];
  /** The widths of lines of it that left a window which became too small: they come back when it grows. */
  let gone: number[] = [];
  let left = 0;
  /** The cursor stands behind a text that is not ours. */
  let behind = false;
  let pulled = false;
  let timer: NodeJS.Timeout | undefined;

  const write = (s: string) => void stream.write(s);
  const line = (live: Live) => waitLine(look, live.words, Date.now() - live.since);
  const erase = () => {
    if (drawn.length === 0) return;
    // A line that is wider than the window now takes more than one row.
    const rowsOf = (width: number) => Math.max(1, Math.ceil(width / look.columns()));
    const widths = [...gone, ...drawn.slice(0, -1).map(widthOf)];
    const rows = widths.reduce((n, width) => n + rowsOf(width), 0);
    write(`${rows > 0 ? `\u001b[${rows}A` : ""}\r\u001b[J`);
    drawn = [];
    gone = [];
    for (let over = rows + 1 - look.rows(); over > 0; ) {
      const width = Math.min(widths.shift() ?? 0, over * look.columns());
      gone.push(width);
      over -= rowsOf(width);
    }
  };
  const giveCursor = () => {
    erase();
    write(SHOW_CURSOR);
  };
  /** Draws the newest wait, or gives the cursor back when there is none, or one without words. */
  const draw = () => {
    const live = left === 0 && !behind ? lives.at(-1) : undefined;
    if (live === undefined || live.words === "") {
      gone = [];
      if (timer === undefined) return;
      clearInterval(timer);
      timer = undefined;
      process.off("exit", giveCursor);
      giveCursor();
      return;
    }
    if (timer === undefined) {
      if (told !== undefined) write(HIDE_CURSOR);
      // The last net: also a run that ends in the middle of a wait leaves a terminal with a cursor.
      process.once("exit", giveCursor);
      timer = setInterval(tick, FRAME_MS).unref();
    }
    if (pulled) return;
    drawn = [...live.head(), line(live)];
    write(`${drawn.join(lineEnd(stream))}\r`);
  };
  const tick = () => {
    const live = lives.at(-1);
    if (live === undefined || drawn.length === 0 || pulled) return;
    const next = line(live);
    drawn[drawn.length - 1] = next;
    write(`${next}\u001b[K\r`);
  };
  const redraw = () => {
    erase();
    draw();
  };

  const lines = patient((print) => {
    erase();
    if (behind) write(lineEnd(stream));
    behind = false;
    print();
    gone = [];
    draw();
  });

  onResize(
    stream,
    () => (pulled = true),
    () => {
      pulled = false;
      redraw();
    },
  );
  return {
    show(live) {
      lives.push(live);
      redraw();
      told?.();
    },
    changed: redraw,
    end(live) {
      lives.splice(lives.indexOf(live), 1);
      redraw();
      told?.();
    },
    above: lines.print,
    raw(text) {
      erase();
      write(text);
      behind = !text.endsWith("\n");
      gone = [];
      draw();
    },
    leave(writes = false) {
      left++;
      if (writes) lines.lend();
      behind ||= writes;
      redraw();
      return () => {
        left--;
        behind = false;
        if (writes) lines.giveBack();
        redraw();
      };
    },
    close() {
      left++;
      erase();
      if (behind) write(lineEnd(stream));
      behind = false;
      lines.close();
      redraw();
    },
    waits: () => lives.length > 0,
    watch: (listener) => void (told = listener),
  };
}

/** Where nothing can change (a pipe, NO_COLOR, TERM=dumb): the words once, and once more when they are others. */
function printed(stream: NodeJS.WriteStream, look: Look): Bottom {
  const lives = new Map<Live, { head: string; words: string }>();
  let told = (): void => undefined;
  let behind = false;
  const lines = patient((text) => {
    if (behind) stream.write(lineEnd(stream));
    behind = false;
    text();
  });
  const print = (live: Live) => {
    const before = lives.get(live);
    const now = { head: linesTo(stream, live.head()), words: live.words };
    lives.set(live, now);
    if (now.words === "") return;
    // The words stand under the head, so a new head brings them along.
    const head = now.head === before?.head ? "" : now.head;
    if (head !== "" || now.words !== before?.words) lines.print(() => void stream.write(head + linesTo(stream, lay(look, now.words))));
  };
  onResize(
    stream,
    () => undefined,
    () => [...lives.keys()].forEach(print),
  );
  return {
    show(live) {
      print(live);
      told();
    },
    changed: print,
    end(live) {
      lives.delete(live);
      told();
    },
    above: lines.print,
    raw(text) {
      stream.write(text);
      behind = !text.endsWith("\n");
    },
    leave(writes = false) {
      if (writes) lines.lend();
      behind ||= writes;
      return () => {
        behind = false;
        if (writes) lines.giveBack();
      };
    },
    close() {
      if (behind) stream.write(lineEnd(stream));
      behind = false;
      lines.close();
    },
    waits: () => lives.size > 0,
    watch: (listener) => void (told = listener),
  };
}
