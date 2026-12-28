// `lunafold back` on a computer that joined (state.md §13.8), and a checker of every word it says: each count and each
// state is compared with the disk at the moment it is printed. What is here only grows, so a line that says more than
// the disk has was not true.
import { existsSync } from "node:fs";
import { join } from "node:path";
import type { Laptop } from "./instances.ts";
import { PROJECT_FOLDERS, SETUP_ENTRIES, transcriptAt, work, type OldSession } from "./old-laptop.ts";
import { ManagedProcess } from "./proc.ts";
import { waitFor } from "./wait.ts";

export const GO_ON = /You can go on now/;
/** The first two words are for a computer where something cannot come. */
export const WORK_HERE = /Your work is here|All your work that can come is here|Everything (that can come )?is back/;
export const EVERYTHING = /Everything (that can come )?is back/;

/** What has to come back. */
export interface Wanted {
  /** The old laptop's folder: path → bytes (`work`). */
  files: Map<string, string>;
  /** Its projects, when they are not those of `makeProjects`. */
  folders?: string[];
  /** Every session, the newest first. */
  sessions: Pick<OldSession, "id" | "project" | "more">[];
  tools: string[];
  /** How many more count as tools that come, until Homebrew was asked what kind of app they are. */
  unasked?: number;
  /** Projects that get ready there (environment.md §11): their folders, and whether one is ready on the disk. */
  ready?: { projects: string[]; is: (project: string) => boolean };
}

/** Whose tools count: an npm's or Homebrew's. */
export interface HasTools {
  tools(): Record<string, string>;
}

export interface Here {
  projects: string[];
  sessions: string[];
  setup: string[];
  tools: string[];
  /** Files of subagents that are not here yet. */
  rest: string[];
  ready: string[];
}

/** What of `want` is on this computer's disk now. */
export function here(c: Laptop, npm: HasTools | null, want: Wanted): Here {
  const has = c.spacePath === "" ? new Map<string, string>() : work(c.spacePath);
  const missing = new Set([...want.files].filter(([path, bytes]) => has.get(path) !== bytes).map(([path]) => path.split("/")[0] as string));
  const at = (s: Wanted["sessions"][number], path: string): boolean => existsSync(join((transcriptAt(c.claudeConfigDir, c.spacePath, s) ?? "/none.jsonl").replace(/\.jsonl$/, ""), path));
  const setup = SETUP_ENTRIES.filter((p) => existsSync(p === "claude.json" ? join(c.home, ".claude.json") : join(c.claudeConfigDir, p)));
  return {
    projects: (want.folders ?? PROJECT_FOLDERS).filter((p) => !missing.has(p)),
    sessions: want.sessions.filter((s) => transcriptAt(c.claudeConfigDir, c.spacePath, s) !== null && s.more.filter((p) => p.startsWith("tool-results/")).every((p) => at(s, p))).map((s) => s.id),
    setup,
    tools: npm === null ? [] : want.tools.filter((t) => npm.tools()[t] !== undefined),
    rest: want.sessions.flatMap((s) => s.more.filter((p) => p.startsWith("subagents/") && !at(s, p)).map((p) => `${s.id}/${p}`)),
    ready: want.ready?.projects.filter(want.ready.is) ?? [],
  };
}

/** What `text` says that the disk does not have. */
export function untrue(text: string, now: Here, want: Wanted): string[] {
  const wrong: string[] = [];
  const count = (label: string, disk: number, all: number | null): void => {
    for (const [, n, of] of text.matchAll(new RegExp(`${label}\\s+(\\d+) of (\\d+)`, "g"))) {
      if (Number(n) > disk) wrong.push(`"${label} ${n} of ${of}" with ${disk} on the disk`);
      if (all !== null && Number(of) > all) wrong.push(`"${label} ${n} of ${of}": there are ${all}`);
    }
  };
  const folders = (want.folders ?? PROJECT_FOLDERS).length;
  // The files outside every project can count as one more.
  count("Projects", now.projects.length + 1, folders + 1);
  count("Sessions", now.sessions.length, want.sessions.length);
  count("setup", now.setup.length, null);
  count("Tools", now.tools.length, want.tools.length + (want.unasked ?? 0));
  count("Projects ready", now.ready.length, want.ready?.projects.length ?? 0);
  const claims = (says: RegExp, what: string, ok: boolean): void => {
    if (says.test(text) && !ok) wrong.push(`${what}: ${JSON.stringify(now)}`);
  };
  const last = want.sessions[0];
  const goOn = last === undefined || (now.projects.includes(last.project) && now.sessions.includes(last.id));
  const all = now.projects.length === folders && now.sessions.length === want.sessions.length && now.setup.length === SETUP_ENTRIES.length;
  claims(GO_ON, "said too early that you can go on", goOn);
  claims(WORK_HERE, "said too early that the work is here", all);
  const tools = now.tools.length === want.tools.length && now.ready.length === (want.ready?.projects.length ?? 0);
  // What does not get ready by itself has a line of its own, and is no part of "that can come".
  const said = want.ready !== undefined && /Everything that can come is back/.test(text);
  claims(EVERYTHING, "said too early that everything is back", all && now.rest.length === 0 && (tools || said));
  return wrong;
}

/**
 * `lunafold back --watch` with its lines, when each came, and what of them was not true. In a pipe it ends once the work
 * is here; then `everything` asks again and again, as somebody does who wants to know whether the rest came.
 */
export class BackWatch {
  readonly lines: { at: number; text: string }[] = [];
  readonly wrong: string[] = [];
  readonly process: ManagedProcess;
  private readonly look: (text: string) => void;
  private readonly ask: () => Promise<string>;

  constructor(c: Laptop, npm: HasTools | null, want: Wanted, o: { program: string; logFile: string }) {
    let rest = "";
    this.look = (said) => {
      const at = Date.now();
      for (const text of said.split("\n").filter((l) => l.trim() !== "")) {
        this.lines.push({ at, text });
        this.wrong.push(...untrue(text, here(c, npm, want), want));
      }
    };
    this.ask = () => c.cliOk("back");
    this.process = new ManagedProcess("back", { command: o.program, args: ["back", "--watch"], env: c.env(), cwd: c.home, logFile: o.logFile });
    this.process.child.stdout?.on("data", (d: Buffer) => {
      const parts = (rest + d.toString("utf8")).split("\n");
      rest = parts.pop() ?? "";
      this.look(parts.join("\n"));
    });
  }

  get text(): string {
    return this.lines.map((l) => l.text).join("\n");
  }

  /** When it first said `what`, or null. */
  when(what: RegExp): number | null {
    return this.lines.find((l) => what.test(l.text))?.at ?? null;
  }

  /** Waits until it has said `what`. */
  says(what: RegExp, timeoutMs: number): Promise<number> {
    return waitFor(`lunafold back says ${what}`, (seen) => {
      seen.value = this.text.slice(-1500);
      const at = this.when(what);
      if (at === null && !this.process.running) throw new Error(`lunafold back ended (${JSON.stringify(this.process.exit)}) before it said ${what}:\n${this.text}`);
      return at ?? undefined;
    }, { timeoutMs });
  }

  /** Waits until the work is here, then until everything is, and answers when. */
  async everything(timeoutMs: number): Promise<number> {
    await this.says(WORK_HERE, timeoutMs);
    return waitFor("lunafold back says that everything is back", async (seen) => {
      if (this.when(EVERYTHING) === null) this.look(await this.ask());
      seen.value = this.text.slice(-1500);
      return this.when(EVERYTHING) ?? undefined;
    }, { timeoutMs, intervalMs: 1_000 });
  }
}
