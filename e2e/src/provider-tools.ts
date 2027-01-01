// A server of the owner's own, as a stand-in (power.md): the runner's processes stand for the server, and a folder stands
// for its provider. The provider's tool (`aws`, `hcloud`) is app/cmd/fake-cloud, first on the daemon's PATH; the helper on
// the host, which switches the server off, and AWS's own address for the start key are here. "Off" ends every process of
// the runner. "On" starts it again with another boot id, as another boot of the same disk. Nothing leaves this computer.
import { execFile, execFileSync, spawnSync } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, rmdirSync, statSync, symlinkSync, unlinkSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join } from "node:path";
import { promisify } from "node:util";
import type { HostFacts } from "../../contracts/ts/src/index.ts";
import { FakeCloud } from "../../router/test/helpers/cloud.ts";
import { planHash } from "./device-probe.ts";
import type { Runner } from "./instances.ts";
import { REPO_ROOT } from "./paths.ts";
import { ManagedProcess } from "./proc.ts";
import type { Stubs } from "./stubs.ts";
import { sleep, waitFor } from "./wait.ts";

export interface OwnServerOptions {
  /** `aws`: a computer's tool or the start key stops it. `hetzner`: its own helper does, and a computer starts it. */
  provider: "aws" | "hetzner";
  /** The server has a disk that a stop erases (power.md §1.2). */
  localDisks?: boolean;
}

/** What the provider calls the server's states, its tool, and the facts that the installer found out. */
const PROVIDERS = {
  aws: {
    tool: "aws",
    words: { on: "running", up: "pending", off: "stopped", down: "stopping" },
    facts: { provider: "aws", id: "i-0123456789abcdef0", region: "us-east-1", account: "111122223333", size: "m7i.large" },
    dmi: { sys_vendor: "Amazon EC2", board_asset_tag: "i-0123456789abcdef0", product_name: "m7i.large" },
  },
  hetzner: {
    tool: "hcloud",
    words: { on: "running", up: "starting", off: "off", down: "stopping" },
    facts: { provider: "hetzner", id: "42000001" },
    dmi: { sys_vendor: "Hetzner" },
  },
} as const;

/** AWS's words for a start of a server that still goes down (machinepower/testdata/aws.txt). */
const STILL_STOPPING = "\naws: [ERROR]: An error occurred (IncorrectInstanceState) when calling the StartInstances operation: The instance is not in a state from which it can be started.\n";

interface Reply {
  exit: number;
  stdout?: string;
  stderr?: string;
}

/** fakecloud.json: package fakecloud's `Cloud`. */
interface Cloud {
  state: string;
  tag: string;
  server: string;
  signIns: string[];
  size: string;
  fails: Record<string, Reply>;
}

/** What happened to the server, in order: who asked its provider or its helper, and when it was on and off. */
export interface ServerEvent {
  at: number;
  what: "on" | "off" | "helper off" | "helper restart" | "tool start" | "tool stop" | "key start" | "key stop" | "power cut";
}

const run = promisify(execFile);

/** The provider's tool, built once beside the other binaries of a run. */
export async function buildFakeCloud(binDir: string): Promise<string> {
  mkdirSync(binDir, { recursive: true });
  const out = join(binDir, "fake-cloud");
  await run("go", ["build", "-o", out, "./cmd/fake-cloud"], { cwd: join(REPO_ROOT, "app"), timeout: 600_000 });
  return out;
}

/**
 * The keepers of the jobs of a server with this data folder (jobs.md §4). They are below nobody on a Mac, where `ps` does not
 * show the id of their job either: each one holds the file `alive` of its job.
 */
function keepersIn(data: string, lines: string[][]): number[] {
  const dir = join(data, "jobs", "luna");
  const jobs = existsSync(dir) ? readdirSync(dir).filter((n) => n.startsWith("job_")) : [];
  if (process.platform !== "darwin") return lines.filter((l) => l.includes("__keep") && jobs.some((j) => l.includes(j))).map((l) => Number(l[0]));
  if (jobs.length === 0) return [];
  const held = spawnSync("/usr/sbin/lsof", ["-t", ...jobs.map((j) => join(dir, j, "alive"))], { encoding: "utf8" });
  if (held.error) throw held.error;
  return held.stdout.split("\n").filter((l) => l !== "").map(Number);
}

/** Every process group below a process, its own first, and those of the jobs in the data folder. Agents run in groups of their own. */
function groupsBelow(root: number, data?: string): number[] {
  const table = execFileSync("/bin/ps", ["-A", "-o", "pid=,ppid=,pgid=,command="], { encoding: "utf8", maxBuffer: 32 * 1024 * 1024 });
  const lines = table.trim().split("\n").map((l) => l.trim().split(/\s+/));
  const rows = lines.map((l) => l.slice(0, 3).map(Number) as [number, number, number]);
  const pids = new Set([root, ...(data === undefined ? [] : keepersIn(data, lines))]);
  for (let before = 0; before !== pids.size; ) {
    before = pids.size;
    for (const [pid, parent] of rows) if (pids.has(parent)) pids.add(pid);
  }
  return [...new Set(rows.filter(([pid]) => pids.has(pid)).map(([, , group]) => group))];
}

function killGroups(groups: number[]): void {
  for (const g of groups) {
    try {
      process.kill(-g, "SIGKILL");
    } catch {
      // it is gone
    }
  }
}

/** The end of a server's system: the runner has `graceMs`, as Docker gives it, then nothing of it is left, no job in `data` either. */
export async function endServer(p: ManagedProcess, graceMs: number, data?: string): Promise<void> {
  const groups = p.pid === undefined || !p.running ? [] : groupsBelow(p.pid, data);
  await p.stop({ graceMs, group: true });
  killGroups(groups);
}

/** The same at once, as when its power goes. The process hears nothing before. */
export function killServer(p: ManagedProcess | null, data?: string): void {
  if (p?.pid !== undefined && p.running) killGroups(groupsBelow(p.pid, data));
}

export class StandInServer {
  readonly o: OwnServerOptions;
  readonly machineId: string;
  /** The provider's folder: its tool, its server, its keys, its log. */
  readonly dir: string;
  readonly events: ServerEvent[] = [];
  /** false: the host has no helper that answers. */
  helper = true;
  /** How long the server takes to go down after it was told to, and to come up. */
  downMs = 300;
  upMs = 300;
  /** true: it stays on although it was told to go off, as a host whose shutdown hangs. */
  hangs = false;
  /** AWS's address: `outage` and `refuses` are its faults. */
  readonly api = new FakeCloud(Date.now);
  readonly apiPort: number;

  private readonly runner: Runner;
  private readonly host: string;
  /** The helper's folder: that of a runner without a container is in its data folder. */
  private readonly control: string;
  private readonly words: (typeof PROVIDERS)[keyof typeof PROVIDERS]["words"];
  private process: ManagedProcess | null = null;
  private powered = false;
  private bootId = "";
  private starts = 0;
  private server: Server | null = null;
  private closed = false;
  private cut = false;
  private loop: Promise<void> | null = null;
  private failure: unknown = null;

  constructor(o: OwnServerOptions, at: { dir: string; fakeCloud: string; stubs: Stubs; runner: Runner; machineId: string; apiPort: number }) {
    const p = PROVIDERS[o.provider];
    this.o = o;
    this.dir = join(at.dir, "cloud");
    this.host = join(at.dir, "host");
    this.machineId = at.machineId;
    this.runner = at.runner;
    this.control = join(at.runner.data, "host");
    this.apiPort = at.apiPort;
    this.words = p.words;
    for (const d of [this.dir, this.control, join(this.host, "proc"), join(this.host, "sys/class/dmi/id"), join(this.host, "sys/class/nvme/nvme0")]) {
      mkdirSync(d, { recursive: true, mode: 0o700 });
    }
    for (const [name, text] of Object.entries(p.dmi)) writeFileSync(join(this.host, "sys/class/dmi/id", name), `${text}\n`);
    writeFileSync(join(this.host, "sys/class/nvme/nvme0/model"), o.localDisks ? "Amazon EC2 NVMe Instance Storage\n" : "Amazon Elastic Block Store\n");
    // The program finds the provider's folder by its own place, so it is there and not only linked to.
    const program = join(this.dir, "fake-cloud");
    execFileSync("/bin/cp", [at.fakeCloud, program]);
    symlinkSync(program, join(at.stubs.binDir, p.tool));
    // The tags that the owner's first computer wrote when it added the server (power.md §5.1).
    const server = planHash({ ...p.facts, machineId: at.machineId }).slice(0, 32);
    const cloud: Cloud = { state: p.words.off, tag: at.machineId, server: o.provider === "aws" ? server : "", signIns: ["default"], size: "size" in p.facts ? p.facts.size : "", fails: {} };
    writeFileSync(join(this.dir, "fakecloud.json"), JSON.stringify(cloud));
  }

  /** Starts AWS's address and the server itself. */
  async open(): Promise<void> {
    const server = createServer((req, res) => {
      void (async () => {
        const chunks: Buffer[] = [];
        for await (const c of req) chunks.push(c as Buffer);
        const asked = JSON.parse(Buffer.concat(chunks).toString("utf8")) as { method: string; url: string; headers: [string, string][]; body: string };
        const a = await this.answer(asked);
        res.writeHead(a.status, { ...a.headers, connection: "close" }).end(a.body);
      })().catch(() => res.destroy()); // as a connection that was lost
    });
    this.server = server;
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(this.apiPort, "127.0.0.1", resolve);
    });
    await this.change((c) => (c.state = this.words.on));
    this.loop = this.watch().catch((err: unknown) => {
      this.failure = err;
    });
  }

  /** The runner's process while the server is on. */
  get current(): ManagedProcess | null {
    return this.process;
  }

  get on(): boolean {
    return this.powered;
  }

  /** How often something happened to the server. */
  count(what: ServerEvent["what"], since = 0): number {
    return this.events.filter((e) => e.what === what && e.at >= since).length;
  }

  async waitOff(timeoutMs = 60_000): Promise<void> {
    await waitFor("the server is off", (seen) => {
      seen.value = this.events.slice(-5);
      return !this.powered && this.process === null ? true : undefined;
    }, { timeoutMs });
  }

  /** The power goes, without a word to anybody, and stays away until somebody starts the server. */
  async cutPower(): Promise<void> {
    this.cut = true; // the loop leaves the server alone meanwhile
    this.note("power cut");
    this.powered = false;
    killServer(this.process, this.runner.data);
    await this.down();
    await this.change((c) => (c.state = this.words.off));
    this.cut = false;
  }

  /** The owner turns the server off or on at the provider's own page. */
  async turn(on: boolean): Promise<void> {
    await this.change((c) => (c.state = on ? this.words.on : this.words.off));
    if (!on) return this.waitOff();
    await waitFor("the server is on", () => (this.powered ? true : undefined), { timeoutMs: 60_000 });
  }

  /** The runner dies, its container ends with all that runs in it, and Docker starts it again: the same boot of the same server. */
  crashRunner(): void {
    killServer(this.process, this.runner.data);
  }

  /** The same server, added again after it was removed: a new device with new keys. `comesIn` puts it on the list and answers its token. */
  async addAgain(comesIn: () => Promise<string>): Promise<void> {
    rmSync(join(this.runner.data, "state"), { recursive: true, force: true });
    this.runner.o.machineToken = await comesIn();
    killServer(this.process, this.runner.data);
    await sleep(500);
  }

  /** The tag that names its machine, `""` without one. */
  tag(): string {
    return this.cloudFile().tag;
  }

  /** The provider's tool answers an action (`start`, `stop`, `read`) like this until `null` takes it back. */
  async toolFails(action: string, reply: Reply | null): Promise<void> {
    await this.change((c) => {
      delete c.fails[action];
      if (reply !== null) c.fails[action] = reply;
    });
  }

  /** The access keys at AWS, and the policy of their user. */
  iam(): { user: string; policy: string; keys: { id: string; secret: string }[] } {
    const file = join(this.dir, "iam.json");
    return existsSync(file) ? (JSON.parse(readFileSync(file, "utf8")) as ReturnType<StandInServer["iam"]>) : { user: "", policy: "", keys: [] };
  }

  async close(): Promise<void> {
    this.closed = true;
    await this.loop;
    if (this.process !== null) await this.down();
    this.server?.closeAllConnections();
    await new Promise<void>((resolve) => (this.server === null ? resolve() : this.server.close(() => resolve())));
    if (this.failure !== null) throw this.failure;
  }

  // -- the provider ---------------------------------------------------------------------------------

  private readonly cloudFile = (): Cloud => JSON.parse(readFileSync(join(this.dir, "fakecloud.json"), "utf8")) as Cloud;

  /** One step under the lock that the tool takes too, so nobody's change is lost. */
  private async change<T>(f: (c: Cloud) => T): Promise<T> {
    const lock = join(this.dir, "lock");
    for (;;) {
      try {
        mkdirSync(lock);
        break;
      } catch {
        try {
          if (Date.now() - statSync(lock).mtimeMs > 5_000) rmdirSync(lock); // of a tool that was killed
        } catch {
          // it is gone
        }
        await sleep(2);
      }
    }
    try {
      const cloud = this.cloudFile();
      const out = f(cloud);
      const file = join(this.dir, "fakecloud.json");
      writeFileSync(`${file}.test`, JSON.stringify(cloud));
      renameSync(`${file}.test`, file);
      return out;
    } finally {
      rmdirSync(lock);
    }
  }

  /** One call of the hub to AWS, with a key that IAM made or without one. */
  private async answer(asked: { method: string; url: string; headers: [string, string][]; body: string }): Promise<Awaited<ReturnType<FakeCloud["answer"]>>> {
    const used = /Credential=([A-Z0-9]+)\//.exec(asked.headers.find(([n]) => n === "authorization")?.[1] ?? "")?.[1];
    const key = this.iam().keys.find((k) => k.id === used);
    const { id, region, account } = PROVIDERS.aws.facts;
    this.api.machineId = this.machineId;
    this.api.aws.key = { provider: "aws", id, region, account, keyId: key?.id ?? "none", secret: key?.secret ?? "none" };
    const { state, tag } = this.cloudFile();
    this.api.tags = { lunafold: tag };
    this.api.aws.state = state;
    const reply = await this.api.answer({ ...asked, text: () => Promise.resolve(asked.body) });
    const next = this.api.aws.state;
    if (reply.status === 200 && next !== state) {
      this.note(next === "pending" ? "key start" : "key stop");
      await this.change((c) => (c.state = next === "pending" ? this.words.on : this.words.off));
    }
    return reply;
  }

  // -- the server -----------------------------------------------------------------------------------

  private note(what: ServerEvent["what"]): void {
    this.events.push({ at: Date.now(), what });
    this.process?.note(`server: ${what}`);
  }

  private async watch(): Promise<void> {
    let told = 0;
    while (!this.closed) {
      told = this.toolCalls(told);
      const { state } = this.cloudFile();
      if (this.cut) {
        // the power is just going
      } else if (!this.powered && state === this.words.on) await this.goUp();
      else if (this.powered && state === this.words.off) await this.goDown();
      else if (this.powered) {
        const verb = this.request();
        if (verb === "poweroff") await this.goDown();
        else if (verb === "restart") {
          await this.goDown();
          await this.change((c) => (c.state = this.words.on));
        } else if (this.process !== null && !this.process.running) {
          await this.process.closeLog();
          await sleep(500);
          if (this.powered) this.spawn(); // Docker starts it again
        }
      }
      await sleep(50);
    }
  }

  /** The starts and stops that a computer's tool did, from its own log. */
  private toolCalls(from: number): number {
    const file = join(this.dir, "fakecloud.log");
    if (!existsSync(file)) return 0;
    const lines = readFileSync(file, "utf8").split("\n").slice(0, -1);
    for (const line of lines.slice(from)) {
      const { args } = JSON.parse(line) as { args: string[] };
      if (args.some((a) => a === "start-instances" || a === "poweron")) this.note("tool start");
      if (args.some((a) => a === "stop-instances" || a === "shutdown")) this.note("tool stop");
    }
    return lines.length;
  }

  /** What the runner asks the helper on the host for (power.md §6.3), once it was answered. */
  private request(): string | null {
    const file = join(this.control, "request");
    if (!this.helper || !existsSync(file)) return null;
    let line: string;
    try {
      line = readFileSync(file, "utf8");
      unlinkSync(file);
    } catch {
      return null; // the runner took it back
    }
    const [verb = "", , id = "", when = ""] = line.trim().split(" ");
    const refused = verb === "poweroff" && this.offRule() === "no";
    const word = refused ? "refused" : verb === "poweroff" ? "off" : verb === "restart" ? "restarting" : when === "" ? "" : "idle";
    if (word === "") return null;
    const answer = join(this.control, "result");
    writeFileSync(`${answer}.test`, `${word} ${id}\n`);
    renameSync(`${answer}.test`, answer);
    if (refused || verb === "check") return null;
    this.note(verb === "poweroff" ? "helper off" : "helper restart");
    return verb;
  }

  private async goDown(): Promise<void> {
    await this.change((c) => {
      c.state = this.words.down;
      if (this.o.provider === "aws") c.fails.start ??= { exit: 254, stderr: STILL_STOPPING };
    });
    await sleep(this.downMs);
    if (this.hangs) return;
    this.powered = false;
    this.note("off"); // `on` says so from here on, and the hub can know it before the last file is written
    await this.down();
    await this.change((c) => {
      c.state = this.words.off;
      if (c.fails.start?.stderr === STILL_STOPPING) delete c.fails.start;
    });
  }

  private async goUp(): Promise<void> {
    if (this.process !== null) await this.down();
    await sleep(this.upMs);
    this.bootId = randomUUID();
    this.powered = true;
    for (const f of ["request", "result"]) {
      try {
        unlinkSync(join(this.control, f));
      } catch {
        // there is none
      }
    }
    this.spawn();
    this.note("on");
  }

  private offRule(): "yes" | "no" {
    return this.o.provider === "aws" ? "no" : "yes";
  }

  private spawn(): void {
    const facts: HostFacts = { ...PROVIDERS[this.o.provider].facts, comesBack: true, localDisks: this.o.localDisks ? "yes" : "no", at: Date.now() };
    const spec = this.runner.spec(++this.starts);
    this.process = new ManagedProcess("server", {
      ...spec,
      env: {
        ...spec.env,
        // What install.sh writes into machine.env (power.md §1, §6.1).
        LUNAFOLD_HOST_FACTS: Buffer.from(JSON.stringify(facts)).toString("base64url"),
        LUNAFOLD_HOST_POWEROFF: this.offRule(),
        LUNAFOLD_HOST_RESTART: "yes",
        LUNAFOLD_TEST_HOST: this.host,
        LUNAFOLD_TEST_BOOT_ID: this.bootId,
      },
    });
  }

  /** The end of the system: 10 s for the runner, as Docker gives, then nothing of it is left. */
  private async down(): Promise<void> {
    const p = this.process;
    if (p === null) return;
    await endServer(p, 10_000, this.runner.data);
    this.process = null;
  }
}
