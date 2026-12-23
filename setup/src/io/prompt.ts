// Terminal prompts. Lines are read from stdin in cooked mode; secrets switch the TTY to raw mode so they are not
// echoed.
import { aborted } from "../errors.ts";
import { withoutEscapes } from "../ui/keys.ts";
import { lay, lookOf, marked, plain } from "../ui/look.ts";
import type { Choice, Keys, Prompter, TextOptions } from "./types.ts";

interface Streams {
  input: NodeJS.ReadStream;
  output: NodeJS.WriteStream;
  /** Who else reads this terminal: it stands back while a question is asked. */
  keys?: Keys;
}

export function ttyPrompter({ input, output, keys }: Streams): Prompter {
  const look = lookOf(output);
  const terminal = output.isTTY === true;
  let buffered = "";
  let ended = false;
  const say = (s: string) => void output.write(s);
  /** On a terminal a question stands under the text of the lines before it; in a pipe it is the bare text. */
  const shown = (text: string) => (terminal ? lay(look, text).join("\n") : plain(text));
  const wrong = (problem: string) => say(terminal ? `${marked(look, "failed", problem).join("\n")}\n` : `  ${problem}\n`);
  /** A question and its answer have the terminal for themselves. */
  const alone = <T>(work: () => Promise<T>): Promise<T> => (keys === undefined ? work() : keys.lend(work));

  function readLine(hidden: boolean): Promise<string> {
    return new Promise((resolve, reject) => {
      const raw = hidden && input.isTTY === true;
      const typed = withoutEscapes();
      let secret = "";
      const finish = (err: Error | null, value: string) => {
        input.off("data", onData);
        input.off("end", onEnd);
        input.off("error", onEnd);
        if (raw) input.setRawMode(false);
        input.pause();
        if (err) reject(err);
        else resolve(value);
      };
      const onEnd = () => {
        ended = true;
        // The cursor still stands behind the question.
        if (terminal) say("\n");
        finish(aborted("No more input."), "");
      };
      const onData = (chunk: Buffer | string) => {
        const text = chunk.toString();
        if (!raw) {
          buffered += text;
          const nl = buffered.indexOf("\n");
          if (nl >= 0) {
            const line = buffered.slice(0, nl).replace(/\r$/, "");
            buffered = buffered.slice(nl + 1);
            finish(null, line);
          }
          return;
        }
        for (const ch of typed(text)) {
          if (ch === "\r" || ch === "\n") {
            say("\n");
            finish(null, secret);
            return;
          }
          if (ch === "\u0003") {
            say("\n");
            finish(aborted(), "");
            return;
          }
          if (ch === "\u0004" && secret === "") {
            say("\n");
            finish(aborted("No more input."), "");
            return;
          }
          if (ch === "\u007f" || ch === "\b") secret = secret.slice(0, -1);
          else if (ch >= " ") secret += ch;
        }
      };
      if (!raw) {
        const nl = buffered.indexOf("\n");
        if (nl >= 0) {
          const line = buffered.slice(0, nl).replace(/\r$/, "");
          buffered = buffered.slice(nl + 1);
          resolve(line);
          return;
        }
      }
      if (ended) {
        reject(aborted("No more input."));
        return;
      }
      if (raw) input.setRawMode(true);
      input.on("data", onData);
      input.on("end", onEnd);
      // A terminal that was closed.
      input.on("error", onEnd);
      input.resume();
    });
  }

  async function ask(question: string, hidden: boolean, validate?: (s: string) => string | null, def?: string) {
    for (;;) {
      say(`${shown(`${question}${def !== undefined && def !== "" ? ` [${def}]` : ""}:`)} `);
      let answer = (await readLine(hidden)).trim();
      if (answer === "" && def !== undefined) answer = def;
      const err = validate ? validate(answer) : answer === "" ? "an answer is needed" : null;
      if (err === null) return answer;
      wrong(err);
    }
  }

  return {
    interactive: input.isTTY === true,
    text: (q: string, opts: TextOptions = {}) => alone(() => ask(q, false, opts.validate, opts.default)),
    secret: (q, opts = {}) => alone(() => ask(q, true, opts.validate)),
    confirm: (q, def) =>
      alone(async () => {
        for (;;) {
          const a = (await ask(`${q} (${def ? "Y/n" : "y/N"})`, false, () => null, "")).toLowerCase();
          if (a === "") return def;
          if (a === "y" || a === "yes") return true;
          if (a === "n" || a === "no") return false;
          wrong("please answer y or n");
        }
      }),
    select: <T extends string>(q: string, choices: readonly Choice<T>[], def?: T): Promise<T> =>
      alone(async () => {
        say(`${shown(q)}\n`);
        choices.forEach((c, i) => say(`${shown(`  ${i + 1}) ${c.label}`)}\n`));
        const defIndex = def === undefined ? -1 : choices.findIndex((c) => c.value === def);
        const answer = await ask(
          "Choose",
          false,
          (s) => {
            const n = Number(s);
            return Number.isInteger(n) && n >= 1 && n <= choices.length ? null : `enter 1–${choices.length}`;
          },
          defIndex >= 0 ? String(defIndex + 1) : undefined,
        );
        const choice = choices[Number(answer) - 1];
        if (choice === undefined) throw aborted();
        return choice.value;
      }),
    pause: (message) =>
      alone(async () => {
        say(`${shown(message)} `);
        await readLine(false);
      }),
  };
}
