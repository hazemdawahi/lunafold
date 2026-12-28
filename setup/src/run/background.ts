// Work that goes on behind the screen while setup signs in and waits for the dashboard: the program, an agent's part, the size
// of a folder. It prints nothing and asks nothing. What went wrong is told where its answer is needed, or at the end.
import { AsyncLocalStorage } from "node:async_hooks";
import type { Ctx } from "../context.ts";
import { ApiError, GOES_ON, plainly, SetupError } from "../errors.ts";
import { freeFs, never } from "../io/over.ts";
import type { CodeWait, Fs, Io, Output, Wait } from "../io/types.ts";
import { backoffMs } from "../lib/retry.ts";
import { cleaned } from "../ui/look.ts";

export interface Job<T> {
  readonly name: string;
  state(): "runs" | "done" | "failed";
  /** What the work answered, or a `SetupError` after the second try. After a stop it does not come back. */
  result(): Promise<T>;
}
export interface Background {
  /**
   * Starts `work` at once and, when it fails, once more; a second start of the same name is the job that is there. `name`
   * stands in "Finishing: ...", `failed` says in a sentence what did not work. `work` gets a `Ctx` of its own: its screen
   * and its keys are not the person's, and after a stop none of its calls is made or answered, but for those that clean up.
   * It waits for its own calls and for other jobs alone: a stop answers when it has ended.
   */
  start<T>(name: string, failed: string, work: (ctx: Ctx) => Promise<T>): Job<T>;
  /** The names of the jobs that run. */
  left(): string[];
  /** Waits for them and says so, then tells the errors that nobody asked for. true: there was none. */
  finish(): Promise<boolean>;
  /** Ends every program that setup started, with its children, and all work here. It answers when they are gone. */
  stopAll(): Promise<void>;
}

/** The error of a job: what did not work, why, and one way on. A step's own error says that already. */
function told(failed: string, e: unknown, now: number): SetupError {
  if (e instanceof SetupError && e.hint !== undefined) return e;
  const plain = plainly(e, now);
  const why = plain?.what ?? cleaned(e instanceof Error ? e.message : String(e)).split("\n")[0];
  return new SetupError("background_failed", failed, plain?.fix ?? GOES_ON, { why, cause: e });
}

/** What a job says goes to `--verbose` alone. */
function silent(io: Io, name: string): Output {
  const say = (text: string) => io.out.program(name, text);
  const wait: CodeWait = {
    say,
    done: say,
    warn: say,
    fail: ({ what }) => say(what),
    clear: () => undefined,
    renew: () => undefined,
    bare: () => undefined,
  };
  return {
    title: () => undefined,
    step: say,
    info: say,
    warn: say,
    success: say,
    fail: wait.fail,
    block: say,
    raw: say,
    wait: (words) => (say(words), wait),
    code: (_, words) => (say(words), wait),
    finish: (_, line) => say(line),
    program: (from, text) => io.out.program(from, text),
  };
}

export const listed = (items: Iterable<string>): string => new Intl.ListFormat("en-GB").format(items);

export function background(ctx: Ctx): Background {
  const { io } = ctx;
  const jobs = new Map<string, { job: Job<unknown>; ended: Promise<void>; untold: () => SetupError | undefined }>();
  const running = () => [...jobs.values()].filter(({ job }) => job.state() === "runs");
  const behind = new AsyncLocalStorage<true>();
  let stopped = false;
  let release = (): void => undefined;
  /** Fails when a stop has ended the programs: it is the answer of every call that was still waiting then. */
  const over = new Promise<never>((_, reject) => (release = () => reject(new Error("setup was stopped"))));
  over.catch(() => undefined);

  const held = <P extends object>(part: P): P =>
    new Proxy(part, {
      get(target, key) {
        const member: unknown = Reflect.get(target, key);
        if (typeof member !== "function") return member;
        return (...args: unknown[]): unknown => {
          if (stopped) throw new Error("setup was stopped");
          const answer: unknown = member.apply(target, args);
          return answer instanceof Promise ? Promise.race([answer.finally(() => (stopped ? over : undefined)), over]) : answer;
        };
      },
    });
  /** Files for a job. A flush of a tree can take a minute, and nobody needs one that was stopped: a stop does not wait for it. */
  const filesOf = (fs: Fs): Fs =>
    new Proxy(fs, {
      get(target, key) {
        if (key === "syncTree") return (path: string) => Promise.race([target.syncTree(path), over]);
        const member: unknown = Reflect.get(target, key);
        return typeof member === "function" ? (...args: unknown[]): unknown => member.apply(target, args) : member;
      },
    });
  /** `io` for a job. Its other calls to files stay as they are: work that was stopped still takes its folders away. */
  const ioFor = (name: string): Io => {
    const parts = Object.entries(io).map(([key, part]) => {
      if (key === "fs") return [key, filesOf(freeFs(io.fs))];
      if (key === "random" || key === "sys") return [key, part];
      return [key, typeof part === "function" ? (...args: unknown[]) => held(part(...args)) : held(part)];
    });
    const asked = () => Promise.reject(new Error(`"${name}" asked a question behind the screen`));
    return {
      ...(Object.fromEntries(parts) as Io),
      // A dry run is there to show what each step would do.
      out: ctx.dryRun ? io.out : silent(io, name),
      prompt: { interactive: false, text: asked, secret: asked, confirm: asked, select: asked, pause: asked },
      keys: { listen: () => () => undefined, lend: (work) => work(), close: () => undefined },
    };
  };

  const all: Background = {
    start<T>(name: string, failed: string, work: (ctx: Ctx) => Promise<T>): Job<T> {
      const there = jobs.get(name);
      if (there !== undefined) return there.job as Job<T>;
      // At each start again, because the newest exit work is done first: a job ends before what it uses, such as a sign-in.
      ctx.exit?.add(all.stopAll);

      let state: ReturnType<Job<T>["state"]> = "runs";
      let error: SetupError | undefined;
      let asked = false;
      const own: Ctx = { ...ctx, io: ioFor(name) };
      const twice = async (): Promise<T> => {
        if (stopped) throw new Error("setup was stopped");
        try {
          return await work(own);
        } catch (e) {
          // A service that did not answer was asked several times by the step itself (lib/retry.ts).
          if (e instanceof ApiError) throw e;
          await own.io.clock.sleep(backoffMs(1));
          return work(own);
        }
      };
      const answer = behind.run(true, twice).then(
        (value) => {
          state = "done";
          return value;
        },
        (e: unknown) => {
          state = "failed";
          error = told(failed, e, io.clock.now());
          if (!stopped) io.out.program(name, e instanceof Error ? (e.stack ?? e.message) : String(e));
          throw error;
        },
      );
      const ended = answer.then(
        () => undefined,
        () => undefined,
      );
      const job: Job<T> = {
        name,
        state: () => state,
        result() {
          asked = true;
          const fromJob = behind.getStore() === true;
          // After a stop the run stands still (io/over.ts), but other work here ends.
          const given = answer.finally(() => (stopped && !fromJob ? never<void>() : undefined));
          // Whoever asked may look at it later: until then an error is no crash.
          given.catch(() => undefined);
          return given;
        },
      };
      jobs.set(name, { job, ended, untold: () => (asked ? undefined : error) });
      return job;
    },
    left: () => running().map(({ job }) => job.name),
    async finish() {
      let wait: Wait | undefined;
      for (let left = running(); left.length > 0; left = running()) {
        const words = `Finishing: ${listed(all.left())}`;
        if (wait === undefined) wait = io.out.wait(words);
        else wait.say(words);
        await Promise.race(left.map(({ ended }) => ended));
      }
      if (stopped) return never();
      wait?.clear();
      const errors = new Set([...jobs.values()].flatMap(({ untold }) => untold() ?? []));
      for (const { message, why, hint } of errors) {
        io.out.fail({ what: message, ...(why === undefined ? {} : { why }), ...(hint === undefined ? {} : { fix: hint }) });
      }
      return errors.size === 0;
    },
    async stopAll() {
      stopped = true;
      await io.exec.stopAll();
      release();
      await Promise.all([...jobs.values()].map(({ ended }) => ended));
    },
  };
  return all;
}
