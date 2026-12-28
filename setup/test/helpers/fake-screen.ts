// The screen and the keys of a fake run: every line a person would see, in order, and the keys that a test presses.
import { expect, vi } from "vitest";
import { consoleOutput } from "../../src/io/output.ts";
import type { CodeWait, Key, Keys, Output, Problem, Wait } from "../../src/io/types.ts";
import { widthOf } from "../../src/ui/look.ts";

/** Words of the code that no person sees, and signs that setup does not use. "To save space" is no workspace. */
const NOT_SAID = /\b(?:router|worker|bucket|daemon|adapter|token|chat|beta|planned|self-hosted|experimental)s?\b|(?<!To save )\bspaces?\b|[\u2013\u2014]|\p{Extended_Pictographic}/iu;
/** What the fakes give out as secrets. The code for the phone stands in its link alone. */
const SECRET = /lfa_|lfd_|lfm_|lfe_|cf-oauth|cfut_|FlyV1|sk-ant|(?<!\/setup#code=)lfs_/;

export class FakeScreen {
  private waits: { words: string }[] = [];
  /** The waits that have not ended. */
  get open(): number {
    return this.waits.length;
  }
  /** What turns at the bottom: the newest of them, or "" when nothing does. */
  get turns(): string {
    return this.waits.at(-1)?.words ?? "";
  }
  /** Every link that was shown as a code, renewed ones too. */
  codes: string[] = [];
  /** false: no code fits this window, so the bare link stands there. */
  codeFits = true;
  /** What other programs printed: it is no line of setup's. */
  programs: { name: string; text: string }[] = [];
  /** Called with the words of each wait as soon as it runs: where a test presses a key. */
  onWait: (words: string) => void = () => undefined;
  closed = 0;
  /** What was asked of the screen, to show it again on the real one. */
  private calls: ((out: Output) => void)[] = [];
  private listeners: Parameters<Keys["listen"]>[0][] = [];

  /** `lines`: `== step`, `ok done`, `! look at this`, `x failed`, `.. a wait`, and other lines as they are. */
  constructor(readonly lines: string[] = []) {}

  /** The newest listener that has a use for it hears it; false when there is none. */
  press(key: Key): boolean {
    return this.listeners.findLast((listener) => listener(key) !== false) !== undefined;
  }

  /** The same lines on the real screen, in a window without color that is `columns` wide. */
  shown(columns: number): string[] {
    const { NO_COLOR, TERM, LC_ALL } = process.env;
    vi.stubEnv("NO_COLOR", "1").stubEnv("TERM", "xterm").stubEnv("LC_ALL", "en_US.UTF-8");
    let text = "";
    const stream = { isTTY: true, columns, rows: 24, on: () => stream, write: (s: string) => ((text += s), true) };
    const out = consoleOutput(stream as unknown as NodeJS.WriteStream, stream as unknown as NodeJS.WriteStream);
    for (const call of this.calls) call(out);
    // As it was: a saved text (saved.ts) goes on in its own window without color.
    vi.stubEnv("NO_COLOR", NO_COLOR).stubEnv("TERM", TERM).stubEnv("LC_ALL", LC_ALL);
    return text.split("\r\n");
  }

  /**
   * Every line so far fits a window of 80 and of 50 columns, but for a link or a command that is longer, holds no word that
   * only the code uses, and no secret.
   */
  check(): void {
    for (const line of this.lines) {
      expect(line.replace(/https:\/\/\S+|--[a-z-]+/g, "")).not.toMatch(NOT_SAID);
      expect(line).not.toMatch(SECRET);
    }
    for (const columns of [80, 50]) {
      const tooWide = this.shown(columns).filter((line) => widthOf(line) > Math.min(columns, 68) - 2 && /[^ ] /.test(line.trim().replace(/`[^`]*`/g, "x")));
      expect(tooWide).toEqual([]);
    }
  }

  keys(): Keys {
    return {
      listen: (listener) => {
        this.listeners.push(listener);
        return () => {
          this.listeners = this.listeners.filter((l) => l !== listener);
        };
      },
      lend: async (work) => {
        const kept = this.listeners;
        this.listeners = [];
        try {
          return await work();
        } finally {
          this.listeners = kept;
        }
      },
      close: () => {
        this.closed++;
        this.listeners = [];
      },
    };
  }

  output(): Output {
    const line = (text: string) => void this.lines.push(text);
    const again = (call: (out: Output) => void) => void this.calls.push(call);
    const info = (text: string) => {
      line(text);
      again((out) => out.info(text));
    };
    const warn = (text: string) => {
      line(`! ${text}`);
      again((out) => out.warn(text));
    };
    const success = (text: string) => {
      line(`ok ${text}`);
      again((out) => out.success(text));
    };
    const fail = (problem: Problem) => {
      const { what, why, fix } = problem;
      line(`x ${what}`);
      if (why !== undefined) line(`Why: ${why}`);
      if (fix !== undefined) line(`Fix: ${fix}`);
      again((out) => out.fail(problem));
    };
    const wait = (words: string): Wait => {
      const live = { words };
      let ended = false;
      const end = (last: () => void) => {
        if (ended) return;
        ended = true;
        this.waits.splice(this.waits.indexOf(live), 1);
        last();
      };
      this.waits.push(live);
      if (words !== "") line(`.. ${words}`);
      const w: Wait = {
        say: (more) => {
          live.words = more;
          if (!ended) line(`.. ${more}`);
        },
        done: (text) => end(() => success(text)),
        warn: (text) => end(() => warn(text)),
        fail: (problem) => end(() => fail(problem)),
        clear: () => end(() => undefined),
      };
      queueMicrotask(() => this.onWait(words));
      return w;
    };
    return {
      title: (version) => line(`Lunafold ${version}`),
      step: (title, at) => line(at === undefined ? `== ${title}` : `== ${at.n} of ${at.of} ${title}`),
      info,
      warn,
      success,
      fail,
      block: line,
      raw: line,
      wait,
      code: (link, words, over): CodeWait => {
        let last = link;
        const show = (l: string) => {
          this.codes.push((last = l));
          line(l);
        };
        const said = this.codeFits ? over?.scan : over?.open;
        if (said !== undefined) line(said);
        // No code and no words for the link: it stands above already.
        if (this.codeFits || over === undefined || said !== undefined) show(link);
        again((out) => out.code(link, words, over).clear());
        const bare = () => {
          if (over?.open !== undefined) line(over.open);
          line(last);
        };
        return { ...wait(words), renew: show, bare };
      },
      finish: (full, text) => {
        line(`${full ? "(full)" : "(almost full)"} ${text}`);
        again((out) => out.finish(full, text));
      },
      program: (name, text) => void this.programs.push({ name, text }),
    };
  }
}
