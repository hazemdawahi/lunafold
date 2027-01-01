// The Linux server of launch.test.ts and stories.test.ts: the server's own image with its real program, as `npx lunafold add` starts
// it. On GitHub's Windows machine the image is a Linux of its own in WSL2 (tools/windows/tests.ps1, `server`), so one machine has a
// Windows PC, a real Linux beside it, and the hub. On a Mac or on Linux it is a container of the image LUNAFOLD_E2E_SERVER_IMAGE.
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { createServer, connect, type Server } from "node:net";
import { networkInterfaces } from "node:os";
import { join, sep } from "node:path";
import { runOnce } from "../src/instances.ts";
import { E2E_ROOT, WINDOWS } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import type { Stack } from "../src/stack.ts";
import { waitFor } from "../src/wait.ts";
import type { Act, Done } from "./hand.ts";

/** What tests.ps1 calls the Linux in WSL2, and what the container is called. */
const NAME = process.env.LUNAFOLD_E2E_SERVER_NAME ?? "lunafold-server";
const IMAGE = process.env.LUNAFOLD_E2E_SERVER_IMAGE;
/** Why a run here has no Linux server; null: it can have one. */
export const NO_SERVER = WINDOWS || IMAGE !== undefined ? null : "LUNAFOLD_E2E_SERVER_IMAGE names no server image";
const HAND = readFileSync(join(E2E_ROOT, "windows", "hand.ts"), "utf8");
/** The PATH of machine/Dockerfile: WSL2 knows nothing of an image's variables. */
const PATH = "/opt/lunafold/venv/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin";
const RUNNER = ["/usr/bin/tini", "-s", "-g", "--", "/usr/local/bin/lunafold", "runner"];

export class LinuxServer {
  deviceId = "";
  readonly name: string;
  /** Its linked folder. */
  readonly root: string;
  private readonly s: Stack;
  /** Its keys and its token, which go into its own state folder before its first start. */
  private readonly state: string;
  private process: ManagedProcess | null = null;
  private road: Server | null = null;
  private env: Record<string, string> = {};

  private constructor(s: Stack, name: string) {
    this.s = s;
    this.name = name;
    this.state = join(s.runDir, "server-state");
    // As people get it (machine.md §1.3): beside a Mac the folder has the Mac's path, beside a PC it is below /work.
    const first = s.laptop?.spacePath ?? "";
    this.root = first.startsWith("/Users/") ? first : `/work/${s.space.davName}`;
  }

  /** It is on the owner's list, with the yes to the whole folder there, and it is connected when this ends. `env`: a test switch. */
  static async add(s: Stack, name: string, env: Record<string, string> = {}): Promise<LinuxServer> {
    if (s.laptop === null || s.list === null || NO_SERVER !== null) throw new Error(NO_SERVER ?? "the stack has no computer that adds a server");
    const it = new LinuxServer(s, name);
    mkdirSync(it.state);
    const { token } = (await s.list.add({ name, kind: "server", state: it.state, files: true }))[0]!;
    writeFileSync(join(it.state, "device-token"), `${token}\n`, { mode: 0o600 });
    it.env = {
      PATH, LANG: "C.UTF-8", LUNAFOLD_ROUTER_URL: s.router.url, LUNAFOLD_PROVIDER: "own", LUNAFOLD_IDLE_EXIT: "0",
      LUNAFOLD_LOG_LEVEL: "debug", LUNAFOLD_TEST_HOOKS: "1", LUNAFOLD_TEST_CA_FILE: "/ca.pem", ...env,
    };
    await it.start();
    return it;
  }

  /** It starts (again), as Docker starts the program when a server comes back. */
  async start(): Promise<void> {
    const logFile = join(this.s.logsDir, "linux-server.log");
    let line: string[];
    if (WINDOWS) {
      const address = await this.openRoad();
      // `localhost` is here first, where nothing listens, and then the PC. The hub's certificate is for that name.
      await this.as("root", ["/usr/bin/tee", "/etc/hosts"], `127.0.0.1 localhost\n${address} localhost\n`);
      await this.as("root", ["/usr/bin/tee", "/ca.pem"], this.s.certs.caPem);
      if (this.process === null) {
        const files = readdirSync(this.state, { recursive: true, encoding: "utf8" }).filter((f) => statSync(join(this.state, f)).isFile());
        const put = files.map((f) => [`/data/state/${f.split(sep).join("/")}`, readFileSync(join(this.state, f)).toString("base64")]);
        await this.as("root", ["/bin/bash", "-e", "-s"], put.map(([at, text]) => `mkdir -p "$(dirname '${at}')"\nbase64 -d <<< '${text}' > '${at}'\n`).join("") + "chmod -R go= /data/state\n");
      }
      line = ["wsl.exe", "-d", NAME, "-u", "root", "--cd", "/", "--exec", "/usr/bin/env", "-i", ...Object.entries(this.env).map(([k, v]) => `${k}=${v}`), ...RUNNER];
    } else if (this.process !== null) line = ["docker", "start", "-a", NAME];
    else {
      const ca = join(this.s.runDir, "server");
      mkdirSync(ca);
      copyFileSync(this.s.certs.caCertPath, join(ca, "ca.pem"));
      const road = process.platform === "linux" ? ["--network", "host"] : ["--add-host", "localhost:host-gateway"];
      const env = Object.entries(this.env).flatMap(([k, v]) => ["-e", `${k}=${v}`]);
      for (const args of [
        ["create", "--name", NAME, ...road, "-v", `${join(ca, "ca.pem")}:/ca.pem:ro`, ...env, IMAGE!],
        ["cp", `${this.state}/.`, `${NAME}:/data/state`],
      ]) execFileSync("docker", args, { stdio: "ignore" });
      line = ["docker", "start", "-a", NAME];
    }
    this.process = new ManagedProcess("linux-server", { command: line[0]!, args: line.slice(1), env: process.env as Record<string, string>, cwd: this.s.runDir, logFile });
    this.deviceId = await waitFor(`${this.name} is connected`, async (seen) => {
      if (this.process?.running !== true) throw new Error(`the server's program ended: ${JSON.stringify(this.process?.exit)}; see ${logFile}`);
      const it = (await this.s.phone.devices()).find((d) => d.name === this.name) as { deviceId: string; presence?: string; capabilities?: string[] } | undefined;
      seen.value = it;
      return it?.presence === "online" && it.capabilities?.includes("job_start") ? it.deviceId : undefined;
    }, { timeoutMs: 180_000, intervalMs: 500 });
  }

  /**
   * All its programs end, without a word to anybody. Its disk stays, with all that was ever written: what a real cut of the power
   * takes, a save that the system had not brought to the disk yet, no test here takes.
   */
  async cut(): Promise<void> {
    const [command, ...args] = WINDOWS ? ["wsl.exe", "--terminate", NAME] : ["docker", "kill", NAME];
    await runOnce(command!, args, process.env as Record<string, string>, "", this.s.runDir, 60_000);
    if ((await this.process?.waitFor(30_000)) === null) await this.process?.stop({ graceMs: 1_000 });
    await waitFor("the hub knows that the server is gone", async () => {
      const it = (await this.s.phone.devices()).find((d) => d.name === this.name) as { presence?: string } | undefined;
      return it?.presence === "online" ? undefined : true;
    }, { timeoutMs: 120_000, intervalMs: 500 });
  }

  /** What a person does in its folder (hand.ts). */
  act(acts: Act[]): Promise<Done[]> {
    return this.hand(`act(${JSON.stringify(this.root)}, "/home/luna/away", ${JSON.stringify(acts)})`);
  }

  tree(path = "", leave: string[] = []): Promise<Record<string, string>> {
    return this.hand(`tree(${JSON.stringify(this.root)}, ${JSON.stringify(path)}, ${JSON.stringify(leave)})`);
  }

  /** A line of a person's shell in a folder of its folder. */
  sh(folder: string, line: string): Promise<string> {
    return this.as("luna", ["/bin/bash", "-e", "-s"], `cd '${this.root}/${folder}'\n${line}\n`);
  }

  /** The end of the test. */
  async close(): Promise<void> {
    if (WINDOWS) await runOnce("wsl.exe", ["--terminate", NAME], process.env as Record<string, string>, "", this.s.runDir, 60_000);
    else await runOnce("docker", ["rm", "-f", NAME], process.env as Record<string, string>, "", this.s.runDir, 60_000);
    await this.process?.stop({ graceMs: 5_000 });
    this.road?.close();
  }

  private async hand<T>(call: string): Promise<T> {
    const out = await this.as("luna", ["/usr/bin/env", `PATH=${PATH}`, "node", "--input-type=module-typescript", "--disable-warning=ExperimentalWarning", "-"],
      // In ASCII: what comes in pieces is put together as text (runOnce).
      `${HAND}\nprocess.stdout.write(JSON.stringify(${call}).replace(/[^\\x00-\\x7f]/g, (c) => "\\\\u" + c.charCodeAt(0).toString(16).padStart(4, "0")));\n`);
    return JSON.parse(out) as T;
  }

  /** A program on it as this user. What it reads comes on its input: a line of Windows changes quotes on the way. */
  private async as(user: "root" | "luna", line: string[], input: string): Promise<string> {
    const [command, ...args] = WINDOWS ? ["wsl.exe", "-d", NAME, "-u", user, "--cd", "/", "--exec", ...line] : ["docker", "exec", "-i", "-u", user, NAME, ...line];
    const { code, stdout, stderr } = await runOnce(command!, args, process.env as Record<string, string>, input, this.s.runDir, 60_000);
    if (code !== 0) throw new Error(`on the server ${line[0]} ended with ${code}: ${stderr || stdout}`);
    return stdout;
  }

  /** WSL2 reaches the PC by the address of a network card that Windows makes for it, and the hub listens on 127.0.0.1 alone. */
  private async openRoad(): Promise<string> {
    await this.as("root", ["/bin/true"], ""); // Windows makes the card when a Linux starts
    const address = await waitFor("Windows has the network card of WSL2", (seen) => {
      const all = (seen.value = networkInterfaces()) as ReturnType<typeof networkInterfaces>;
      return Object.entries(all).find(([name]) => name.includes("(WSL"))?.[1]?.find((a) => a.family === "IPv4")?.address;
    }, { timeoutMs: 60_000 });
    if (this.road !== null) return address;
    const port = Number(new URL(this.s.router.url).port);
    const road = createServer((from) => {
      const to = connect(port, "127.0.0.1");
      from.pipe(to).pipe(from);
      from.on("error", () => to.destroy()).on("close", () => to.destroy());
      to.on("error", () => from.destroy()).on("close", () => from.destroy());
    });
    await new Promise<void>((resolve, reject) => road.once("error", reject).listen(port, address, resolve));
    this.road = road;
    return address;
  }
}
