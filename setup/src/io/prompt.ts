// Terminal prompts. Lines are read from stdin in cooked mode; secrets switch the TTY to raw mode so they are not
// echoed.
import { aborted } from "../errors.ts";
import type { Choice, Prompter, TextOptions } from "./types.ts";

interface Streams {
  input: NodeJS.ReadStream;
  output: NodeJS.WriteStream;
}

export function ttyPrompter({ input, output }: Streams): Prompter {
  let buffered = "";
  let ended = false;
  const say = (s: string) => void output.write(s);

  function readLine(hidden: boolean): Promise<string> {
    return new Promise((resolve, reject) => {
      const raw = hidden && input.isTTY === true;
      let secret = "";
      let escape: "" | "esc" | "csi" | "ss3" = "";
      const finish = (err: Error | null, value: string) => {
        input.off("data", onData);
        input.off("end", onEnd);
        if (raw) input.setRawMode(false);
        input.pause();
        if (err) reject(err);
        else resolve(value);
      };
      const onEnd = () => {
        ended = true;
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
        for (const ch of text) {
          // Escape sequences (arrow keys, bracketed-paste markers) are dropped: ESC [ params final, or ESC O x.
          if (escape === "esc") {
            escape = ch === "[" ? "csi" : ch === "O" ? "ss3" : "";
            continue;
          }
          if (escape === "csi") {
            if (ch >= "@" && ch <= "~") escape = "";
            continue;
          }
          if (escape === "ss3") {
            escape = "";
            continue;
          }
          if (ch === "\u001b") {
            escape = "esc";
            continue;
          }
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
        if (ended) {
          reject(aborted("No more input."));
          return;
        }
      }
      if (raw) input.setRawMode(true);
      input.on("data", onData);
      input.on("end", onEnd);
      input.resume();
    });
  }

  async function ask(question: string, hidden: boolean, validate?: (s: string) => string | null, def?: string) {
    for (;;) {
      say(def !== undefined && def !== "" ? `${question} [${def}]: ` : `${question}: `);
      let answer = (await readLine(hidden)).trim();
      if (answer === "" && def !== undefined) answer = def;
      const err = validate ? validate(answer) : answer === "" ? "an answer is needed" : null;
      if (err === null) return answer;
      say(`  ${err}\n`);
    }
  }

  return {
    interactive: input.isTTY === true,
    text: (q: string, opts: TextOptions = {}) => ask(q, false, opts.validate, opts.default),
    secret: (q, opts = {}) => ask(q, true, opts.validate),
    async confirm(q, def) {
      for (;;) {
        const a = (await ask(`${q} (${def ? "Y/n" : "y/N"})`, false, () => null, "")).toLowerCase();
        if (a === "") return def;
        if (a === "y" || a === "yes") return true;
        if (a === "n" || a === "no") return false;
        say("  please answer y or n\n");
      }
    },
    async select<T extends string>(q: string, choices: readonly Choice<T>[], def?: T): Promise<T> {
      say(`${q}\n`);
      choices.forEach((c, i) => say(`  ${i + 1}) ${c.label}\n`));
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
    },
    async pause(message) {
      say(`${message} `);
      await readLine(false);
    },
  };
}
