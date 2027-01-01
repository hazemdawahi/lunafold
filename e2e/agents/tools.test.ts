// The published Claude Code and the published Codex with Lunafold's tools (contracts/jobs.md §14), added with the line of the
// guide (docs/guide/your-agent.md). The hub, this computer and a second one are real; the models are scripted, on
// 127.0.0.1 (claude-model.mjs, ../codex/model.mjs), so there is no account and no key. The agent starts in a home folder that
// is empty but for ~/.lunafold/bin, and every other address answers it with a refusal, which this file writes down.
//
// Only GitHub's machines run it (.github/workflows/agent-tools.yml): LUNAFOLD_REAL_AGENTS names folders with the packages of
// package.json, installed there. Without it nothing here starts.
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { homedir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { createInterface } from "node:readline";
import { stripVTControlCharacters } from "node:util";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { GIB, SaidDisk } from "../src/big-files.ts";
import { buildUnixProxy } from "../src/binaries.ts";
import type { Laptop } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { E2E_ROOT, harnessEnv, homeEnv, program, REPO_ROOT, WINDOWS } from "../src/paths.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const PC = "My PC";
/** A folder with the package t3, and in home/ what it fetched at its first start. Only on Linux. */
const T3 = process.env.LUNAFOLD_REAL_T3;
const LONG_MS = 5 * 60_000;
const STILL_MS = 100_000;
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;
const SERVER = "mcp__lunafold";
const TOOLS = `${SERVER}__`;

interface Agent {
  kind: "claude" | "codex";
  version: string;
  file: string;
}

/** The line that the guide has a person type, for this system. */
function guideLine(kind: Agent["kind"]): string {
  const page = readFileSync(join(REPO_ROOT, "docs", "guide", "your-agent.md"), "utf8");
  const lines = [...page.matchAll(new RegExp(`\`(${kind} mcp add [^\`]+)\``, "g"))].map((m) => m[1]!);
  const line = lines.find((l) => l.includes(".exe") === WINDOWS);
  if (lines.length !== 2 || line === undefined) throw new Error(`the guide has other lines for ${kind}: ${lines.join(" | ")}`);
  return line;
}

/** The programs of the packages, without the scripts that npm would run at an installation. */
function agents(): Agent[] {
  return (process.env.LUNAFOLD_REAL_AGENTS ?? "").split(delimiter).filter((d) => d !== "").flatMap((dir) => {
    const at = join(dir, "node_modules");
    const one = (kind: Agent["kind"], scope: string, name: string, file: (own: string) => string[]): Agent => {
      const { version } = JSON.parse(readFileSync(join(at, scope, name, "package.json"), "utf8")) as { version: string };
      const found = readdirSync(join(at, scope)).filter((d) => d.startsWith(`${name}-`)).flatMap((d) => file(join(at, scope, d))).filter((f) => existsSync(f));
      if (found.length === 0) throw new Error(`no program of ${name} in ${dir}`);
      return { kind, version, file: found[0]! };
    };
    return [
      one("claude", "@anthropic-ai", "claude-code", (own) => [join(own, program("claude"))]),
      one("codex", "@openai", "codex", (own) => readdirSync(join(own, "vendor")).map((t) => join(own, "vendor", t, "bin", program("codex")))),
    ];
  });
}

/** A program to its end, and all that it printed. */
function ended(child: ChildProcess, timeoutMs: number): Promise<{ code: number | null; text: string }> {
  let text = "";
  for (const out of [child.stdout!, child.stderr!]) out.setEncoding("utf8").on("data", (t: string) => (text += t));
  const late = setTimeout(() => child.kill("SIGKILL"), timeoutMs);
  return new Promise((resolve) => {
    const end = (code: number | null): void => {
      clearTimeout(late);
      resolve({ code, text: stripVTControlCharacters(text) });
    };
    child.on("error", (err) => ((text += String(err)), end(null))).on("close", end);
  });
}

/** The scripted model of an agent, and what it was asked. */
class Model {
  url = "";
  private readonly child: ChildProcess;

  constructor(kind: Agent["kind"], private readonly folder: string) {
    this.child = spawn(process.execPath, [join(E2E_ROOT, ...(kind === "claude" ? ["agents", "claude-model.mjs"] : ["codex", "model.mjs"])), folder], { stdio: ["pipe", "pipe", "inherit"] });
  }

  async start(): Promise<void> {
    this.url = await new Promise((resolve, reject) => {
      this.child.on("error", reject);
      createInterface({ input: this.child.stdout! }).once("line", resolve);
    });
  }

  get requests(): number {
    return existsSync(this.folder) ? readdirSync(this.folder).length : 0;
  }

  /** What the tools answered, as the model got it: the outputs in the request behind `from` that has the most of them. */
  answers(from: number): string[] {
    const text = (c: unknown): string => (typeof c === "string" ? c : ((c ?? []) as { text?: string }[]).map((p) => p.text ?? "").join("\n"));
    let most: string[] = [];
    for (let n = from + 1; n <= this.requests; n++) {
      const body = JSON.parse(readFileSync(join(this.folder, `${n}.json`), "utf8")) as { messages?: { content: unknown }[]; input?: { type: string; output?: unknown }[] };
      const of = body.messages !== undefined
        ? body.messages.flatMap((m) => (Array.isArray(m.content) ? (m.content as { type: string; content?: unknown }[]) : [])).filter((b) => b.type === "tool_result").map((b) => text(b.content)).filter((t) => t !== "")
        : (body.input ?? []).filter((i) => i.type === "function_call_output").map((i) => text(i.output));
      if (of.length >= most.length) most = of;
    }
    return most;
  }

  /** Waits for `probe` for as long as the agent goes on asking: no answer of a tool takes this long (runAnswerMs). */
  async goesOn(what: string, probe: (seen: { value: unknown }) => true | undefined): Promise<void> {
    let [last, at] = [this.requests, Date.now()];
    await waitFor(what, (seen) => {
      if (this.requests !== last) [last, at] = [this.requests, Date.now()];
      const done = probe(seen);
      if (done === undefined && Date.now() - at > STILL_MS) throw new Error(`${what}: the agent asked nothing for ${STILL_MS / 1000} s; last seen: ${String(seen.value)}`);
      return done;
    }, { timeoutMs: 2 * LONG_MS, intervalMs: 500 });
  }

  stop(): void {
    this.child.stdin!.end();
  }
}

/** A window with a program in it, and what it shows. */
class Window {
  private readonly child: ChildProcess;
  private raw = "";
  private from = 0;
  readonly end: Promise<number | null>;

  constructor(proxy: string, argv: string[], cwd: string, env: Record<string, string>) {
    this.child = spawn(proxy, ["terminal", ...argv], { cwd, env, stdio: ["pipe", "pipe", "inherit"], windowsHide: true });
    this.child.stdin!.on("error", () => {});
    this.child.stdout!.on("data", (d: Buffer) => {
      this.raw += d.toString("utf8");
      if (d.includes("\x1b[6n")) this.type("\x1b[1;1R"); // where the cursor is: a terminal answers that
    });
    this.end = new Promise((resolve) => this.child.on("close", resolve));
  }

  /** What it showed since the last look. */
  get text(): string {
    return stripVTControlCharacters(this.raw.slice(this.from).replace(/\x1b\[\d*C/g, " ")).replace(/\s+/g, " "); // it moves over a space
  }

  type(keys: string): void {
    this.child.stdin!.write(keys);
  }

  look(): void {
    this.from = this.raw.length;
  }

  /** The person closes the window: the program loses its terminal. */
  close(): Promise<unknown> {
    this.child.stdin!.end();
    setTimeout(() => this.child.kill("SIGKILL"), 3_000).unref(); // on a Mac the proxy reads on until it is gone
    return this.end;
  }

  /**
   * The person says yes to what the program asks at its start and to each question about a tool, until
   * `over`. Gives back those questions, as the window showed them.
   */
  async answers(over: () => boolean, model: Model): Promise<string[]> {
    const asked: string[] = [];
    await model.goesOn("the end of what is asked in the window", (seen) => {
      const text = this.text;
      seen.value = text.slice(-1500);
      if (over()) return true;
      const question = QUESTION.test(text);
      if (!question && !STARTS.test(text)) return undefined;
      if (question) asked.push(text.slice(-1000));
      console.info(`[window] ${text.slice(-1000)}`);
      this.look();
      // What is marked is the first choice: in a question about trust that can be the No, and the Yes stands below it.
      if (/[❯›>] ?(\d\. ?)?No\b/.test(text)) this.type("\x1b[B");
      setTimeout(() => this.type("\r"), 500);
      return undefined;
    });
    return asked;
  }
}

/** What the programs ask at their first start. */
const STARTS = new RegExp(["accept all responsibility.*Yes, I accept", "Choose the text style", "Press Enter to continue", "trust this folder.*(cancel|quit|esc back)"].join("|").replaceAll(" ", " ?"), "i");
/** The question about one call of a tool, in both programs. */
const QUESTION = /Do ?you ?want ?to ?proceed\?.*1\. ?Yes.*No|Allow ?the ?lunafold ?MCP ?server.*Cancel/i;

const env = harnessEnv();
const found = agents();
const gate = found.length === 0 ? { binaries: null, missing: ["LUNAFOLD_REAL_AGENTS"] } : await scenarioGate(env);
if (gate.binaries === null) it.skip(`the tools in published agents wait for: ${gate.missing.join("; ")}`, () => {});

/** Two commands for the second computer, in both of its languages: one that prints a lot and fails, and one that takes its time. */
const FILES: Record<string, string> = {
  "big.sh": 'echo "big begins" >> "$HOME/notes.log"; n=0; while [ $n -lt 600 ]; do n=$((n+1)); echo "line $n of a job that prints a lot"; done; exit 3\n',
  "slow.sh": 'echo "$1 begins" >> "$HOME/notes.log"; echo "it begins"; sleep 70; sh big.sh; echo "$1 ends" >> "$HOME/notes.log"; exit 3\n',
  "big.cmd": "@echo off\r\necho big begins>> \"%USERPROFILE%\\notes.log\"\r\nfor /L %%i in (1,1,600) do echo line %%i of a job that prints a lot\r\nexit /b 3\r\n",
  "slow.cmd": '@echo off\r\necho %1 begins>> "%USERPROFILE%\\notes.log"\r\necho it begins\r\nping -n 71 127.0.0.1 > nul\r\ncall big.cmd\r\necho %1 ends>> "%USERPROFILE%\\notes.log"\r\nexit /b 3\r\n',
};
const big = WINDOWS ? "big.cmd" : "sh big.sh";
const slow = (tag: string): string => (WINDOWS ? `slow.cmd ${tag}` : `sh slow.sh ${tag}`);

describe.skipIf(gate.binaries === null)("Lunafold's tools in a published agent", () => {
  const disk = new SaidDisk(join(env.stateDir, `disk-agents-${process.pid}`));
  const quick = { LUNAFOLD_TEST_DATA_QUIET_MS: "3000", ...(!WINDOWS && { ...disk.env, SHELL: "/bin/bash" }) };
  const stack = useStack(() => {
    disk.has(2_000 * GIB);
    return startStack({ env, binaries: gate.binaries, laptopFolder: "dev", laptopEnv: quick, runnerEnv: quick });
  });
  let here: Laptop;
  let pc: Laptop;
  let proxy = "";
  let wrapper = "";
  let closed: Server;
  /** The addresses that an agent asked for and did not get. */
  const wanted = new Set<string>();

  beforeAll(async () => {
    const s = stack();
    here = s.laptop!;
    pc = await s.addLaptop(PC, { env: quick });
    await waitFor(`${PC} takes commands`, async (seen) => {
      const all = (await s.phone.devices()) as { name: string; capabilities?: string[] }[];
      seen.value = all;
      return all.find((d) => d.name === PC)?.capabilities?.includes("job_start") === true ? true : undefined;
    }, { timeoutMs: 60_000 });
    proxy = gate.binaries!.unixProxy ?? (await buildUnixProxy(env.stateDir));
    // An installed set of binaries (tools/windows/tests.ps1) has it already.
    wrapper = join(env.binDir ?? env.stateDir, program("agent-program"));
    if (!existsSync(wrapper)) execFileSync("go", ["build", "-o", wrapper, join(E2E_ROOT, "agents", "program.go")], { stdio: "inherit" });
    closed = createServer((_, res) => res.writeHead(403).end()).on("connect", (req, socket) => {
      wanted.add(req.url ?? "");
      socket.end("HTTP/1.1 403 Forbidden\r\n\r\n");
    });
    await new Promise<void>((resolve) => closed.listen(0, "127.0.0.1", resolve));
    const shop = join(here.spacePath, "shop");
    mkdirSync(shop, { recursive: true });
    for (const [name, text] of Object.entries(FILES)) writeFileSync(join(shop, name), text);
    execFileSync("git", ["init", "--quiet"], { cwd: shop, env: here.env() });
  });
  afterAll(() => {
    closed?.close();
    console.info(`[agents] asked for and refused: ${[...wanted].join(", ") || "nothing"}`);
  });

  /** What the commands noted in the home folder of the second computer: on Windows that of its registry, which is the user's own. */
  const notes = (): string => {
    const file = join(WINDOWS ? homedir() : pc.home, "notes.log");
    return existsSync(file) ? readFileSync(file, "utf8").replaceAll("\r", "") : "";
  };

  describe.each(found)("$kind $version", (agent) => {
    let home = "";
    let bin = "";
    let model: Model;
    let vars: Record<string, string> = {};
    const project = (): string => join(here.spacePath, "shop");

    beforeAll(async () => {
      const dir = join(stack().runDir, `${agent.kind}-${agent.version}`);
      home = join(dir, "h");
      const tmp = join(dir, "t");
      bin = join(home, ".lunafold", "bin", program("lunafold"));
      for (const d of [join(home, ".lunafold", "bin"), tmp]) mkdirSync(d, { recursive: true });
      cpSync(wrapper, bin);
      writeFileSync(`${bin}.json`, JSON.stringify({ program: gate.binaries!.lunafold, env: Object.entries(here.env()).map(([k, v]) => `${k}=${v}`) }));
      model = new Model(agent.kind, join(dir, "model"));
      await model.start();
      const off = `http://127.0.0.1:${(closed.address() as AddressInfo).port}`;
      vars = {
        ...homeEnv(home, tmp), PATH: here.env().PATH!, TERM: "xterm-256color", LANG: "en_US.UTF-8", USER: "e2e", HTTPS_PROXY: off, HTTP_PROXY: off, NO_PROXY: "127.0.0.1,localhost",
        ...(agent.kind === "claude" && { ANTHROPIC_BASE_URL: model.url, ANTHROPIC_AUTH_TOKEN: "made-up", CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: "1" }),
      };
      if (agent.kind === "codex") {
        vars.CODEX_HOME = join(home, ".codex"); // on Windows it asks the system for the home folder, not its variables
        mkdirSync(vars.CODEX_HOME);
        writeFileSync(join(home, ".codex", "config.toml"), `model = "gpt-6-luna"
model_provider = "standin"
model_reasoning_effort = "low"
check_for_update_on_startup = false
[analytics]
enabled = false
[feedback]
enabled = false
[features]
apps = false
plugins = false
[model_providers.standin]
name = "standin"
base_url = "${model.url}/v1"
wire_api = "responses"
requires_openai_auth = false
supports_websockets = false
`);
      }
    });
    afterAll(() => model?.stop());

    /** A command of the agent in the project, to its end. */
    const typed = (args: string[]): Promise<{ code: number | null; text: string }> =>
      ended(spawn(agent.file, args, { cwd: project(), env: vars, stdio: ["ignore", "pipe", "pipe"], windowsHide: true }), LONG_MS);
    const show = (what: string, text: string, most = 3000): void => console.info(`\n[${agent.kind} ${agent.version}] ${what}\n${text.length > most ? `${text.slice(0, most / 2)}\n   ...\n${text.slice(-most / 2)}` : text}\n`);
    const tool = (name: string, args: object): string => `fake:tool ${agent.kind === "claude" ? `${TOOLS}${name}` : `${SERVER} ${name}`} ${JSON.stringify(args)}`;
    const run = (command: string): string => tool("run", { machine: PC, command, folder: project() });

    it("takes the line of the guide, and says that it is connected", async () => {
      // On a PC the line is one of PowerShell, which the next scene types.
      const added = WINDOWS ? await typed([...(agent.kind === "claude" ? ["mcp", "add", "--scope", "user"] : ["mcp", "add"]), "lunafold", "--", bin, "mcp"])
        : await ended(spawn("sh", ["-c", guideLine(agent.kind)], { cwd: project(), env: { ...vars, PATH: [dirname(agent.file), vars.PATH].join(delimiter) }, stdio: ["ignore", "pipe", "pipe"] }), LONG_MS);
      show("mcp add", added.text);
      expect(added.code).toBe(0);
      expect(readFileSync(join(home, agent.kind === "claude" ? ".claude.json" : join(".codex", "config.toml")), "utf8").replaceAll("\\\\", "\\")).toContain(bin);
      const says = await typed(agent.kind === "claude" ? ["mcp", "get", "lunafold"] : ["mcp", "list"]);
      show(agent.kind === "claude" ? "mcp get lunafold" : "mcp list", says.text);
      expect(says.code).toBe(0);
      expect(says.text).toMatch(agent.kind === "claude" ? /Connected|Not checked \(folder not trusted/ : /lunafold.*enabled/);
    });

    // npm gives PowerShell a script for each program, and PowerShell may keep the first -- of a script's line for itself. Where its
    // rules let no script start, the guide says to type npm's other one, and in cmd the line of `lunafold help`.
    it.runIf(WINDOWS)("takes the line in PowerShell too, through the script that npm made, and in cmd that of `lunafold help`", async () => {
      const at = agent.file.slice(0, agent.file.indexOf("node_modules") + "node_modules".length);
      if (agent.kind === "claude") cpSync(agent.file, join(at, "@anthropic-ai", "claude-code", "bin", "claude.exe")); // as its postinstall does
      const fresh = join(home, "powershell");
      const ours = join(fresh, ".lunafold", "bin", "lunafold.exe");
      for (const d of [join(fresh, ".codex"), dirname(ours)]) mkdirSync(d, { recursive: true });
      cpSync(bin, ours);
      const own = { ...vars, HOME: fresh, USERPROFILE: fresh, HOMEDRIVE: fresh.slice(0, 2), HOMEPATH: fresh.slice(2), CODEX_HOME: join(fresh, ".codex"), PATH: [join(at, ".bin"), dirname(process.execPath), vars.PATH].join(delimiter) };
      const line = guideLine(agent.kind);
      const help = await ended(spawn(gate.binaries!.lunafold, ["help"], { cwd: project(), env: own, stdio: ["ignore", "pipe", "pipe"], windowsHide: true }), LONG_MS);
      const ofHelp = new RegExp(`: (${agent.kind} mcp add .*)`).exec(help.text)?.[1] ?? "";
      for (const [shell, rules, words] of [["powershell.exe", "Bypass", line], ["C:\\Program Files\\PowerShell\\7\\pwsh.exe", "Bypass", line], ["powershell.exe", "Restricted", line.replace(agent.kind, `${agent.kind}.cmd`)], ["cmd.exe", "", ofHelp]] as const) {
        const args = rules === "" ? ["/d", "/s", "/c", `"${words}"`] : ["-NoProfile", "-ExecutionPolicy", rules, "-Command", `(Get-Command ${agent.kind}).Source; ${words}; exit $LASTEXITCODE`];
        const r = await ended(spawn(shell, args, { cwd: project(), env: own, stdio: ["ignore", "pipe", "pipe"], windowsHide: true, windowsVerbatimArguments: rules === "" }), LONG_MS);
        const file = join(fresh, agent.kind === "claude" ? ".claude.json" : join(".codex", "config.toml"));
        const settings = existsSync(file) ? readFileSync(file, "utf8") : "";
        show(`${shell} ${rules}: ${words}: code ${r.code}`, `${r.text}\n${settings}`);
        expect(settings).toMatch(/lunafold\.exe["'],?\s*"?args"?\s*[:=]\s*\[\s*"mcp"\s*\]/);
        expect(settings.replaceAll("\\\\", "\\")).toContain(ours);
        rmSync(file);
      }
    });

    it("starts nothing when nobody can answer", async () => {
      const before = notes();
      const prompt = [tool("machines", {}), run(big), "fake:echo THE END"].join("\n");
      const ways = agent.kind === "codex" ? [["exec", prompt]]
        : [["-p", prompt], ["-p", "--dangerously-skip-permissions", prompt], ["-p", "--permission-mode", "dontAsk", "--allowedTools", `${TOOLS}machines,${TOOLS}run`, "--", prompt]];
      for (const args of ways) {
        const from = model.requests;
        const r = await typed(args);
        const [machines, start, ...more] = model.answers(from);
        show(`${args.slice(0, -1).join(" ")}: code ${r.code}`, `${r.text}\n-----\n${machines}\n-----\n${start}`);
        if (agent.kind === "claude" && args.length === 2) expect(machines).toContain(`requested permissions to use ${TOOLS}machines`); // nobody allowed that one either
        else expect(machines).toContain(`${PC}: computer`);
        expect(start).toMatch(agent.kind === "claude" ? /requires permission|has been denied/ : /requires approval|approval is unavailable/);
        expect(more).toEqual([]);
      }
      expect(notes()).toBe(before);
    });

    it("a whole use: Claude Code asks before each start, a failure is told, a long wait is not cut off, and the job goes on without the agent", async () => {
      const [one, two] = [`${agent.kind}-${agent.version}-one`, `${agent.kind}-${agent.version}-two`];
      const wait = tool("jobs", { id: "$job", wait: true });
      const prompt = [tool("machines", {}), run(big), run(slow(one)), ...Array<string>(8).fill(wait), run(slow(two)), wait, wait, wait, "fake:echo THE END"].join("\n");
      const from = model.requests;
      /** The ids of the long jobs that the model knows to run. */
      const ids = (): string[] => [...new Set(model.answers(from).filter((t) => t.includes(` runs on ${PC}`)).map((t) => JOB_ID.exec(t)![0]))];
      const over = (): boolean => ids().length === 2;
      let asked: string[] = [];
      let kill: () => Promise<unknown>;
      if (agent.kind === "claude") {
        const w = new Window(proxy, [agent.file, "--dangerously-skip-permissions", prompt], project(), vars);
        asked = await w.answers(over, model).finally(() => show("the window", w.text));
        kill = () => w.close();
      } else {
        const child = spawn(agent.file, ["exec", "--dangerously-bypass-approvals-and-sandbox", prompt], { cwd: project(), env: vars, stdio: ["ignore", "pipe", "pipe"], windowsHide: true });
        const end = ended(child, 3 * LONG_MS);
        await model.goesOn("the second long job runs", (seen) => ((seen.value = model.answers(from).at(-1)), over() ? true : undefined));
        kill = () => (child.kill("SIGKILL"), end);
      }
      await sleep(3_000); // now it waits for the job
      await kill();
      expect(notes()).toContain(`${two} begins`);
      expect(notes(), "it was killed in the middle of the job").not.toContain(`${two} ends`);

      const got = model.answers(from);
      show("what the model got", got.map((t, i) => `(${i + 1}) ${t.length > 700 ? `${t.slice(0, 350)} ... ${t.slice(-350)}` : t}`).join("\n-----\n"), 9000);
      expect(asked.length, "it asks before each of the three starts, and about nothing else").toBe(agent.kind === "claude" ? 3 : 0);
      expect(got[0]).toContain(`${PC}: computer`);
      expect(got[1]).toMatch(new RegExp(`big.* ended on ${PC} after .*: failed\\.`));
      expect(got[1]).toContain("line 600 of");
      const [id, second] = ids() as [string, string];
      const told = got.filter((t) => t.includes(id));
      expect(told.at(-1)).toMatch(/ended after .*, failed\./);
      // Each look gives what is new since the one before (jobs.md §14.5): all of it together is the whole output, each line once.
      const numbers = [...told.join("\n").matchAll(/^line (\d+) of a job that prints a lot$/gm)].map((m) => Number(m[1]));
      expect(numbers, "the agent hands on all that the tool said").toEqual(Array.from({ length: 600 }, (_, i) => i + 1));

      await waitFor("the job ends without the agent", () => (notes().includes(`${two} ends`) ? true : undefined), { timeoutMs: LONG_MS });
      const own = await McpClient.start(here, project());
      const mine = await own.call("jobs", { id });
      const alone = await waitFor("our own client hears how it ended", async (seen) => {
        const { text } = await own.call("jobs", { id: second });
        seen.value = text;
        return text.includes("ended after") ? text : undefined;
      }, { timeoutMs: 60_000 });
      await own.close();
      const output = mine.text.slice(mine.text.indexOf("Bytes "));
      expect(output.length).toBeGreaterThan(9_000);
      expect(alone).toMatch(/ended after .*, failed\./);
      if (agent.kind === "claude") expect((await typed(["mcp", "get", "lunafold"])).text, "now that the person trusts the folder").toContain("Connected");
    });

    // Signed in at OpenAI, the newest Codex takes its reviewer when its settings name nobody; with this model it takes the person.
    it.runIf(agent.kind === "codex").each(["user", "auto_review"])("Codex in its window, with approvals_reviewer = %s: the person is asked, or a second model says yes", async (who) => {
      const [from, before] = [model.requests, notes()];
      const w = new Window(proxy, [agent.file, "-c", `approvals_reviewer="${who}"`, [tool("machines", {}), run(big), "fake:echo THE END"].join("\n")], project(), vars);
      const asked = await w.answers(() => model.answers(from).some((t) => t.includes(`ended on ${PC}`)), model).finally(() => show("the window", w.text));
      await w.close();
      show("what the model got", model.answers(from).map((t) => t.slice(0, 300)).join("\n-----\n"));
      expect(asked).toHaveLength(who === "user" ? 1 : 0);
      for (const what of asked) {
        expect(what.replaceAll(" ", "")).toContain(`machine:${PC}`.replaceAll(" ", ""));
        expect(what.replaceAll(" ", "")).toContain(`command:${big}`.replaceAll(" ", ""));
      }
      expect(model.answers(from)[1]).toContain(`ended on ${PC}`);
      expect(notes()).toBe(`${before}big begins\n`);
    });

    // T3 Code starts the agent itself, and gets no entry of its own: that of the agent is enough (its docs/user/tools.md).
    const modes = agent.kind === "claude" ? ["full-access"] : ["full-access", "auto", "approval-required"];
    it.runIf(found.indexOf(agent) < 2 && T3 !== undefined).each(modes)("a thread of T3 Code without a screen uses the tools of its agent, with the permissions %s", async (mode) => {
      const before = notes();
      cpSync(join(T3!, "home", ".t3"), join(home, ".t3"), { recursive: true });
      const own = { ...vars, PATH: [dirname(agent.file), dirname(process.execPath), vars.PATH].join(delimiter) };
      const t3 = join(T3!, "node_modules", "t3", "bin", "t3.mjs");
      const say = (args: string[], timeoutMs = 60_000): Promise<{ code: number | null; text: string }> => ended(spawn(process.execPath, [t3, ...args], { cwd: project(), env: own, stdio: ["ignore", "pipe", "pipe"] }), timeoutMs);
      const added = await say(["project", "add", project()]); // before the server runs, which then has the folder for itself
      show("t3 project add", added.text);
      writeFileSync(join(home, ".t3", "userdata", "settings.json"), JSON.stringify({ defaultRuntimeMode: mode }));
      const at = env.portBase + 25;
      const server = spawn(process.execPath, [t3, "serve", "--host", "127.0.0.1", "--port", String(at)], { cwd: project(), env: own, stdio: ["ignore", "pipe", "pipe"] });
      const all = ended(server, 2 * LONG_MS);
      try {
        await waitFor("T3 Code's server answers", () => fetch(`http://127.0.0.1:${at}/`).then(() => true, () => undefined), { timeoutMs: 120_000, intervalMs: 1_000 });
        const from = model.requests;
        const start = ["thread", "start", project(), [tool("machines", {}), run(big), "fake:echo THE END"].join("\n"), ...(agent.kind === "claude" ? ["--provider", "claudeAgent", "--model", "claude-opus-5-6"] : ["--provider", "codex", "--model", "gpt-6-luna"]), "--wait", "--json"];
        const thread = await waitFor("T3 Code finds its own server", async (seen) => { // which answers before it has noted where it is
          const r = await say(start, LONG_MS);
          seen.value = r.text;
          return r.text.includes("No running T3 Code server") ? undefined : r;
        }, { timeoutMs: 60_000, intervalMs: 1_000 });
        show(`t3 thread start: code ${thread.code}, requests ${from + 1} to ${model.requests}`, thread.text, 5000);
        show("what the model got", model.answers(from).join("\n-----\n"), 5000);
        const waits = agent.kind === "claude" || mode === "approval-required";
        expect(thread.code, "2: it waits for a person").toBe(waits ? 2 : 0);
        expect(model.answers(from)[0]).toContain(`${PC}: computer`);
        if (waits) expect(notes()).toBe(before);
        else expect(model.answers(from)[1], "it answers the question of Codex itself, or a second model does").toContain(`ended on ${PC}`);
      } finally {
        server.kill("SIGTERM");
        show("t3 serve", (await all).text);
      }
    });
  });
});
