// Setup's screen: every line of it goes through here. Results that need a look go to stderr, all others to stdout.
import type { FitCode } from "../lib/qr.ts";
import { codeLines } from "../ui/code.ts";
import { bold, cleaned, forHere, lay, lookOf, marked, paint, plain, problemLines, type Sign } from "../ui/look.ts";
import { moons, phase } from "../ui/moon.ts";
import { bottomOf, lineEnd, linesTo, type Live } from "../ui/wait.ts";
import type { CodeWait, Output, Problem, Wait } from "./types.ts";

export interface ScreenOptions {
  /** `--verbose`: `program` prints. */
  verbose?: boolean;
  /**
   * `fitCode` of lib/qr.ts; without it `code` shows the link alone. It is handed in, because the tests of the server
   * image run this file where setup's own packages are not installed.
   */
  fitCode?: FitCode;
}

export function consoleOutput(stdout: NodeJS.WriteStream, stderr: NodeJS.WriteStream, { verbose = false, fitCode }: ScreenOptions = {}): Output {
  const look = lookOf(stdout);
  const errors = lookOf(stderr);
  const bottom = bottomOf(stdout);
  /** The steps of this run, for the row of the last line; what follows that line stands at the margin. */
  let steps = 0;
  let indent = 4;

  let last: string | undefined;
  /** An empty line parts two pieces, and one is enough. */
  const print = (lines: string[], to = stdout) =>
    bottom.above(() => {
      to.write(linesTo(to, last === "" && lines[0] === "" ? lines.slice(1) : lines));
      last = lines.at(-1);
    });
  const info = (message: string) => print(lay(look, message, { indent }));
  const warn = (message: string) => print(marked(errors, "look", message), stderr);
  const success = (message: string) => print(marked(look, "done", message));
  const fail = (problem: Problem) => print(problemLines(errors, problem), stderr);
  const waiting = (live: Live): Wait => {
    let open = true;
    const end = (last?: () => void) => {
      if (!open) return;
      open = false;
      bottom.end(live);
      last?.();
    };
    bottom.show(live);
    return {
      say(words) {
        live.words = words;
        if (open) bottom.changed(live);
      },
      done: (line) => end(() => success(line)),
      warn: (line) => end(() => warn(line)),
      fail: (problem) => end(() => fail(problem)),
      clear: () => end(),
    };
  };
  return {
    title(version) {
      const moon = look.unicode ? `${paint(look, "gold", "☾")} ` : "";
      print(["", `  ${moon}${bold(look, paint(look, "violet", "Lunafold"))} ${paint(look, "grey", plain(version))}`, ""]);
    },
    step(title, at) {
      let sign: Sign | undefined;
      if (at !== undefined) {
        steps = at.of;
        const place = look.unicode ? `${at.n} of ${at.of} ` : `[${at.n}/${at.of}]`;
        const moon = look.unicode ? `${phase(at.n, at.of)} ` : "";
        sign = { text: moon + place, painted: paint(look, "gold", moon) + paint(look, "grey", place) };
      }
      print(["", ...lay(look, title, { sign, indent: 2, paint: (text) => bold(look, text) })]);
    },
    info,
    warn,
    success,
    fail,
    block: (text) => print(plain(forHere(text)).split("\n")),
    raw(text, screen = false) {
      last = undefined;
      bottom.raw(screen ? text : plain(text).replaceAll("\n", lineEnd(stdout)));
    },
    wait: (words) => waiting({ words, since: Date.now(), head: () => [] }),
    code(link, words, over): CodeWait {
      let now = link;
      let fit = fitCode;
      const live: Live = { words, since: Date.now(), head: () => codeLines(look, now, fit, over, live.words) };
      return {
        ...waiting(live),
        renew(next) {
          now = next;
          bottom.changed(live);
        },
        bare() {
          fit = undefined;
          bottom.changed(live);
        },
      };
    },
    finish(full, line) {
      const row = `${moons(steps, full)} `;
      const sign = look.unicode ? { text: row, painted: paint(look, "gold", row) } : undefined;
      print(["", ...lay(look, `${full ? "Full moon" : "Almost full"}: ${line}`, { sign, indent: 2, paint: (text) => bold(look, text) })]);
      indent = 2;
    },
    program(name, text) {
      if (!verbose) return;
      const lines = cleaned(text).split("\n").filter((line) => line.trim() !== "");
      if (lines.length > 0) print(lines.map((line) => `    ${paint(look, "grey", `${name}:`)} ${line}`));
    },
  };
}
