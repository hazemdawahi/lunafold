// A terminal that a person sits at (terminal.py). `lunafold` asks for a yes only there or on its page (contracts/trust.md §13),
// and never where its input is a pipe: so the test reads the question on the screen and types the answer. The page has a test
// of its own (test/yes-page.test.ts). A run over SSH gets the terminal, and no test ever opens a browser of this computer.
import { appendFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { stripVTControlCharacters } from "node:util";
import { YES_PASSWORD } from "./owner-list.ts";
import type { SpawnSpec } from "./proc.ts";
import { waitFor } from "./wait.ts";

const driver = (name: string): string => fileURLToPath(new URL(name, import.meta.url));
let terminals = 0;

/** What stands on a screen, as text. A console of Windows leaves spaces and lines out and moves the cursor over them. */
export const plain = (screen: string): string =>
  stripVTControlCharacters(screen.replace(/\u001b\[(\d*)C/g, (_, n: string) => " ".repeat(Number(n || 1))).replace(/\u001b\[\d*(;\d*)?H/g, "\n")).replaceAll("\r", "");

export class Terminal {
  private readonly base: string;
  private readonly proxy: string | null;
  private from = 0;
  /** Whether the program still runs: what is not on the screen when it has ended never comes. */
  runs: () => boolean = () => true;

  /** `base`: the path of a file that is not there yet, without its ending. `proxy`: lf-unix-proxy, on Windows (binaries.ts). */
  constructor(base: string, proxy: string | null) {
    this.proxy = proxy;
    this.base = `${base}-${++terminals}`;
    mkdirSync(dirname(base), { recursive: true });
    for (const end of ["screen", "typed"]) writeFileSync(`${this.base}.${end}`, "", { mode: 0o600 });
  }

  /** The same program, in this terminal. */
  run(spec: SpawnSpec): SpawnSpec {
    const [command, ...args] = this.proxy === null
      ? ["/usr/bin/python3", driver("terminal.py"), this.base]
      : [process.execPath, "--experimental-transform-types", "--disable-warning=ExperimentalWarning", driver("terminal-windows.ts"), this.base, this.proxy];
    return { ...spec, command: command!, args: [...args, spec.command, ...spec.args], env: { ...spec.env, SSH_CONNECTION: "192.0.2.1 50000 192.0.2.2 22" } };
  }

  /** What stands on the screen so far. */
  get screen(): string {
    return existsSync(`${this.base}.screen`) ? plain(readFileSync(`${this.base}.screen`, "utf8")) : "";
  }

  /** Waits for these words, after those that were waited for before. */
  sees(words: RegExp, timeoutMs = 60_000): Promise<RegExpExecArray> {
    return waitFor(`${words} on the screen`, (seen) => {
      const runs = this.runs(); // before the look, so that its last words count
      const { screen } = this;
      const found = words.exec(screen.slice(this.from));
      seen.value = screen.slice(-1500);
      if (found === null && !runs) throw new Error(`the program ended without ${words}:\n${screen.slice(-1500)}`);
      if (found === null) return undefined;
      this.from += found.index + found[0].length;
      return found;
    }, { timeoutMs, intervalMs: 50 });
  }

  /** One line and Enter. */
  type(line: string): void {
    appendFileSync(`${this.base}.typed`, `${line}\n`);
  }

  /** A new password for the yes on this computer, typed twice. */
  async choosesPassword(timeoutMs?: number, password = YES_PASSWORD): Promise<void> {
    await this.sees(/A new password for your yes \(not shown\): /, timeoutMs);
    this.type(password);
    await this.sees(/The same once more \(not shown\): /);
    this.type(password);
  }

  /** The yes to the question on the screen, whose words are `about`: its first answer, and the password. */
  async saysYes(about: RegExp, password = YES_PASSWORD): Promise<void> {
    await this.sees(about);
    await this.sees(/Type a number: /);
    this.type("1");
    await this.sees(/\(not shown\): /);
    this.type(password);
  }
}
