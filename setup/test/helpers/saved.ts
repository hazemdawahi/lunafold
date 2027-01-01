// A run as main.ts does it, in a terminal of a given width, with all that the person sees as one text; and those texts as
// files: test/e2e/texts/<name>-<columns>.txt.
import { expect, vi } from "vitest";
import { parseOptions } from "../../src/args.ts";
import type { Ctx } from "../../src/context.ts";
import { consoleOutput } from "../../src/io/output.ts";
import type { CodeWait, Io, Output, Wait } from "../../src/io/types.ts";
import { ending, heldFs, isEnding, never } from "../../src/io/over.ts";
import { closeRun, sayCut, stopRun } from "../../src/open-run.ts";
import { runInit } from "../../src/steps/init.ts";
import { runUninstall } from "../../src/steps/uninstall.ts";
import { ACCOUNT_ID } from "./fake-cloud.ts";
import { HOME, World } from "./world.ts";

const heldBy = (over: () => boolean, part: object): object =>
  new Proxy(part, {
    get(target, key) {
      const member: unknown = Reflect.get(target, key);
      if (typeof member !== "function") return member;
      return (...args: unknown[]): unknown => {
        if (over()) return never();
        const answer: unknown = member.apply(target, args);
        return answer instanceof Promise ? answer.finally(() => (over() ? never() : undefined)) : answer;
      };
    },
  });

/** A world with a screen of `columns`. */
export class Terminal extends World {
  /** What stands on the screen now. The waits are not in it, and a code is one line. */
  text = "";
  /** The run that goes now, for a test that cuts it. */
  private running: Ctx | undefined;
  /** Of the newest run. A signal came: whatever that run asks is not answered any more, but for what its end asks (io/over.ts). */
  private signal = { came: false };

  constructor(readonly columns: number) {
    super();
  }

  readonly write = (s: string): void => {
    this.text += s.replaceAll("\r\n", "\n");
  };

  override io(): Io {
    const io = super.io();
    const signal = { came: false };
    this.signal = signal;
    const over = () => signal.came && !isEnding();
    const held = (part: object) => heldBy(over, part);
    const fs = heldFs(io.fs, async (call) => {
      if (over()) return never();
      const answer = await call();
      return over() ? never() : answer;
    });
    const parts = Object.entries({ ...io, out: this.both(io.out) }).map(([name, part]) => [
      name,
      ["sys", "keys"].includes(name) ? part : typeof part === "function" ? (...args: unknown[]) => held((part as (...a: unknown[]) => object)(...args)) : held(part),
    ]);
    return { ...(Object.fromEntries(parts) as Io), fs };
  }

  /** The lines that tests look for, and the real screen. */
  private both(lines: Output): Output {
    const stream = { isTTY: true, columns: this.columns, rows: 24, on: () => stream, write: (s: string) => (this.write(s), true) };
    const terminal = stream as unknown as NodeJS.WriteStream;
    const real = consoleOutput(terminal, terminal, {
      fitCode: () => ({ lines: this.screen.codeFits ? ["[the code to scan]"] : null, need: { columns: 47, rows: 23 } }),
    });
    const waiting = <W extends Wait>(wait: W, end: Partial<W>): W => {
      let open = true;
      const last = (say: () => void) => {
        if (open) say();
        open = false;
      };
      return {
        ...wait,
        done: (line) => (wait.done(line), last(() => real.success(line))),
        warn: (line) => (wait.warn(line), last(() => real.warn(line))),
        fail: (problem) => (wait.fail(problem), last(() => real.fail(problem))),
        clear: () => (wait.clear(), last(() => undefined)),
        ...end,
      };
    };
    const code = (over?: Parameters<Output["code"]>[2]) => {
      const before = this.text;
      this.text = "";
      real.code("https://code", "[waits]", over).clear();
      // The words of the wait stand under the code only while it waits.
      this.text = before + this.text.replace(/^ *\[waits\]\n/m, "");
    };
    const calls = (["title", "step", "info", "warn", "success", "fail", "block", "raw", "finish", "program"] as const).map((name) => [
      name,
      (...args: never[]) => {
        (lines[name] as (...a: never[]) => void)(...args);
        (real[name] as (...a: never[]) => void)(...args);
      },
    ]);
    return {
      ...(Object.fromEntries(calls) as Output),
      wait: (words) => waiting(lines.wait(words), {}),
      code: (link, words, over): CodeWait => {
        const wait = lines.code(link, words, over);
        code(over);
        return waiting(wait, { renew: (next) => (wait.renew(next), code(over)) });
      },
    };
  }

  /** `npx lunafold <args>` from its first line to its last. Answers the exit status. */
  async run(...args: string[]): Promise<number> {
    const [command = "init", ...flags] = args;
    const ctx = await this.ctx(command === "init" ? flags : []);
    if (command === "uninstall") ctx.opts = parseOptions(args);
    this.running = ctx;
    this.text = "";
    try {
      let status = 0;
      if (command === "uninstall") await runUninstall(ctx);
      else status = await runInit(ctx);
      await closeRun(ctx);
      return status;
    } catch (e) {
      await stopRun(ctx, e, this);
      return 1;
    }
  }

  /**
   * Ctrl-C when the wait `words` stands there, or while the person reads the recovery code: the run stands still, and setup
   * ends. The process itself: main.test.ts.
   */
  async cut(words: RegExp | "at the code", ...args: string[]): Promise<void> {
    await new Promise<void>((resolve) => {
      this.onCode = () => {
        if (words !== "at the code") return;
        this.signal.came = true;
        resolve();
        throw new Error("the program was cut too");
      };
      this.screen.onWait = (now) => {
        if (words === "at the code" || !words.test(now)) return;
        this.signal.came = true;
        resolve();
      };
      void this.run(...args);
    });
    const ctx = this.running;
    if (ctx === undefined) throw new Error("no run");
    sayCut(ctx.io, ctx, this);
    await ending(async () => ctx.exit?.run());
    this.screen.onWait = () => undefined;
    this.onCode = () => undefined;
  }
}

/** The next 00:00 UTC: where Cloudflare's day ends. */
export const midnight = (now: number): number => (Math.floor(now / 86_400_000) + 1) * 86_400_000;

/** A run that ends with the day: one sentence, the time once, and no wait that goes on. */
export function endsWithTheDay(t: Terminal): void {
  const words = t.text.replace(/\s+/g, " ");
  expect(words.match(/Your hub rests: Cloudflare's limit for today is reached\./g)).toHaveLength(1);
  expect(words.match(/\d\d:\d\d/g)).toEqual(["00:00"]);
  expect(words).toContain("after 00:00 tomorrow, run the same command again.");
  t.screen.check();
}

/** Sam's Mac: signed in to Claude Code, with 12 projects in ~/dev. */
function sam(t: Terminal): Terminal {
  t.publish("0.4.0");
  t.env.SHELL = "/bin/zsh";
  t.cwd = `${HOME}/dev`;
  t.fs.mkdirSync(`${HOME}/dev/app`);
  t.cf.accounts = [{ id: ACCOUNT_ID, name: "Sam's Account" }];
  t.cf.subdomain = "you";
  t.firstLook = {
    complete: true,
    agents: [{ kind: "claude", name: "Claude Code", command: "claude", version: "2.1.327", state: "signed_in" }],
    folders: [{ path: `${HOME}/dev`, why: "here", projects: 12, lastProject: `${HOME}/dev/app` }],
  };
  return t;
}

/** Runs `scene` on Sam's Mac in a terminal of 80 and of 50 columns, and compares what stands there at its end with the saved text. */
export async function saved(name: string, scene: (t: Terminal) => Promise<unknown>): Promise<void> {
  const { isTTY, columns } = process.stderr;
  vi.stubEnv("NO_COLOR", "1").stubEnv("TERM", "xterm").stubEnv("LC_ALL", "en_US.UTF-8");
  try {
    for (const width of [80, 50]) {
      Object.assign(process.stderr, { isTTY: true, columns: width });
      const terminal = sam(new Terminal(width));
      await scene(terminal);
      // The sum of deploy/install.sh changes with each change of that file, and says nothing of setup's words.
      const text = terminal.text.replace(/(?<== ")[0-9a-f]{64}(?=")/g, "<sha256 of install.sh>").replace(/(?<=\/setup#code=)lfs_\w+/g, "<code>");
      await expect(text).toMatchFileSnapshot(`../e2e/texts/${name}-${width}.txt`);
    }
  } finally {
    Object.assign(process.stderr, { isTTY, columns });
    vi.unstubAllEnvs();
  }
}
