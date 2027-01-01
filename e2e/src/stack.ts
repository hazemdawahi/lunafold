// One harness run: TLS, the local provider server, the router under wrangler dev, the owner set up through the real
// flows (bootstrap, setup code, passkey, step-up, app password), and optionally the laptop daemon and the runner
// with the real binaries. Everything runs on 127.0.0.1 in a fresh run directory and is torn down by stop(), also
// after a failed start.
import { existsSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import type { Binaries } from "./binaries.ts";
import { Laptop, Runner, type LaptopOptions, type RunnerOptions } from "./instances.ts";
import { roomFor } from "./disk-image.ts";
import { HostileHub } from "./hostile-hub.ts";
import { Wire } from "./markers.ts";
import { LAPTOP_NAME, MACHINE_NAME, ROUTER_HOST, SPACE_NAME } from "./names.ts";
import { E2E_ROOT, harnessEnv, newRunDir, port, WINDOWS, type HarnessEnv } from "./paths.ts";
import { OwnerList, type ListedMachine } from "./owner-list.ts";
import { isAwake, sessionsOn } from "./position.ts";
import { newBootstrapToken, Phone, type BootstrapResult, type Device, type Space } from "./phone.ts";
import { liveProcesses, ManagedProcess, type SpawnSpec } from "./proc.ts";
import { NewComputer } from "./new-computer.ts";
import { LocalProviderServer } from "./provider-server.ts";
import { buildFakeCloud, endServer, killServer, StandInServer, type OwnServerOptions } from "./provider-tools.ts";
import { startRouter, type Place, type RouterInstance } from "./router.ts";
import { writeStubs, type Stubs } from "./stubs.ts";
import { makeCertificates, trustCa, type Certificates } from "./tls.ts";
import { addsServer, beginsTheList } from "./trust.ts";
import { Viewer } from "./viewer.ts";
import { waitFor } from "./wait.ts";
import { DavClient } from "./webdav.ts";

export { LAPTOP_NAME, MACHINE_NAME, ROUTER_HOST, SPACE_NAME };

export interface StackOptions {
  env?: HarnessEnv;
  /** Port slots (offsets from the base); the defaults are the main run's. */
  slots?: { router: number; inspector: number; provider: number };
  /**
   * Lunafold runs no sessions of its own, as people get it: LUNAFOLD_SESSIONS is nowhere, the server has no agent's key,
   * and where an agent would start, no-agent.sh writes a line into `agentStarts`, which fails the run. Every run without
   * LUNAFOLD_E2E_SESSIONS=on is like that (position.ts), and with this word one in the other position too.
   */
  sessions?: "off";
  /** Start the laptop daemon and serve the runner with these binaries. */
  binaries?: Binaries | null;
  /** The laptop takes sessions of another computer, so its disk needs room (`roomFor`). */
  laptopRoom?: boolean;
  /** The laptop's own binaries: a laptop of an earlier release beside this hub and runner (`releaseBinaries`). */
  laptopBinaries?: Binaries | null;
  /** The server's own binaries: one of an earlier release beside this hub and laptop. */
  runnerBinaries?: Binaries | null;
  /** The hub of an earlier release beside this laptop and server (`releaseSource`). */
  hubSource?: string | null;
  /** The provider's process when no binaries are given (stand-in tests); none = no provider (LUNAFOLD_MACHINE_PROVIDER=none). */
  runner?: ((start: number, stack: Stack) => SpawnSpec) | null;
  idleExitS?: number;
  /** The machine's agent credential (Runner's `credential`): a fake API key by default, `{}` for none. */
  machineCredential?: Record<string, string>;
  /** The machine takes this long to get an agent's software ready (Runner's `slowInstallMs`). */
  slowInstallMs?: number;
  /** The server is the owner's own, a stand-in with its provider (provider-tools.ts), and not one that the hub starts. */
  ownServer?: OwnServerOptions;
  /** More of the runner's environment, such as a test switch. */
  runnerEnv?: Record<string, string>;
  /** More of the laptop's environment, such as a test switch. */
  laptopEnv?: Record<string, string>;
  /** Provider stop wait (machineStopTimeoutS by default). */
  providerStopTimeoutMs?: number;
  /**
   * Router URL the laptop's config.json names, and the runner's LUNAFOLD_ROUTER_URL (default: the router's own URL).
   * The chaos suite points them at a TCP fault proxy (`https://localhost:<proxy port>`) in front of the router.
   */
  laptopRouterUrl?: string;
  runnerRouterUrl?: string;
  /** The laptop's linked folder, below its home folder (`Laptop`'s `folder`). */
  laptopFolder?: string;
  /** Extra router vars, e.g. the documented LUNAFOLD_WEBDAV_PUT_MAX_BYTES override (config.md §4). */
  routerVars?: Record<string, string>;
  /** RouterOptions.places: where a computer is, by the host name of its `routerUrl`. */
  places?: Record<string, Place>;
  /** Everything that the devices send to the hub goes through `wire`, which writes it down. */
  recorded?: true;
  /** Everything between the devices and the hub goes through `hostile`, which can lie to them (e2e/hostile). */
  hostile?: true;
  /**
   * The machines stand on the owner's signed list, as people have it (contracts/trust.md): the first computer begins it and
   * shows the recovery code, other computers join (`newComputer`), and each server comes with a yes (`addServer`). The hub
   * makes no machine by itself then, and nothing starts one. Without it the hub alone says who belongs to the workspace.
   */
  list?: true;
  /** RouterOptions.clock: the hub's clock can be set ahead. */
  clock?: true;
  /** What the owner does on the laptop between setup and the first start of its background program. */
  beforeLaptop?: (laptop: Laptop) => Promise<void>;
  /** RouterOptions.numbers: small limits for a scenario that fills the hub. */
  routerNumbers?: Record<string, number>;
}

/**
 * One more server of the owner's own (addServer), without a provider: a runner on a home, data folder and log of its own.
 * The code of its add is in its environment for good, as machine.env keeps it; its token is in its data folder.
 */
export class AddedServer {
  readonly runner: Runner;
  /** What the hub calls it, once it came in. */
  deviceId = "";
  /** The runner's process: the last one, when it does not run. */
  process: ManagedProcess | null = null;
  private starts = 0;
  private readonly label: string;

  constructor(label: string, runner: Runner) {
    this.label = label;
    this.runner = runner;
  }

  /** Starts the runner, as Docker does after a boot, and waits for nothing. */
  start(): Promise<void> {
    if (this.process?.running === true) throw new Error(`${this.label} runs already`);
    this.process = new ManagedProcess(this.label, this.runner.spec(++this.starts));
    return Promise.resolve();
  }

  /** `docker stop -t 30`: it says goodbye to the hub, and nothing of it is left. */
  async stop(): Promise<void> {
    if (this.process !== null) await endServer(this.process, 30_000, this.runner.data);
  }

  /** Its power goes, without a word to anybody. */
  async kill(): Promise<void> {
    killServer(this.process, this.runner.data);
    await this.process?.wait();
    await this.process?.closeLog();
  }

  /** Waits until the runner notes this of itself (`who`, machine.md §6.5): the hub greeted it, or refused it for good. */
  async says(state: "connected" | "refused", timeoutMs = 60_000): Promise<void> {
    this.deviceId = await waitFor(`${this.label} is ${state}`, (seen) => {
      const file = join(this.runner.data, "state", "who");
      const who = existsSync(file) ? (JSON.parse(readFileSync(file, "utf8")) as { state: string; device?: string }) : null;
      seen.value = { who, exit: this.process?.exit };
      return who?.state === state ? who.device : undefined;
    }, { timeoutMs });
  }
}

export class Stack {
  readonly env: HarnessEnv;
  readonly runId: string;
  readonly runDir: string;
  readonly logsDir: string;
  certs!: Certificates;
  router!: RouterInstance;
  /** With `recorded`. */
  wire: Wire | null = null;
  /** With `hostile`. */
  hostile: HostileHub | null = null;
  /** With `list`: the owner's recovery code. */
  recoveryCode = "";
  phone!: Phone;
  /** The used bootstrap token (a second bootstrap must answer 409). */
  bootstrapToken!: string;
  boot!: BootstrapResult;
  space!: Space;
  private fileApp: { appPassword: { appPasswordId: string; password: string }; dav: DavClient } | null = null;
  /** The signed list of the owner's machines; null in a run with a hub or a device of an earlier release. */
  list: OwnerList | null = null;
  provider: LocalProviderServer | null = null;
  /** The owner's own server (`ownServer`). */
  server: StandInServer | null = null;
  stubs: Stubs | null = null;
  laptop: Laptop | null = null;
  /** The owner's other computers (addLaptop). */
  readonly moreLaptops: Laptop[] = [];
  /** The owner's further servers (addServer). */
  readonly moreServers: AddedServer[] = [];
  /** Disks inside the run's folder. They go when nothing works on them any more. */
  readonly disks: { eject(): void }[] = [];
  runner: Runner | null = null;
  readonly viewers: Viewer[] = [];
  private failed = false;
  private stopped = false;

  /** Without sessions of our own: one line for each start of an agent, on any device. No file: none started. */
  get agentStarts(): string {
    return join(this.logsDir, "agent-started.log");
  }

  constructor(env: HarnessEnv) {
    this.env = env;
    const { id, dir } = newRunDir(env.stateDir);
    this.runId = id;
    this.runDir = dir;
    this.logsDir = join(dir, "logs");
  }

  /** Space namespace id (files-api.md: `spc_…` is the namespace of a space). */
  get spaceNs(): string {
    return this.space.spaceId;
  }

  /** The machine device and its token: machine.md §5 bootstraps with `machine.provider: "fly"` for the local runner. */
  get machine(): { device: Device; token: string } {
    const m = this.boot.machine;
    if (m === null || !("token" in m)) throw new Error("bootstrap returned no machine device token");
    return m;
  }

  /** A file app of the owner, where this run has them awake (WAKES in position.ts). */
  get dav(): DavClient {
    return this.withFileApp().dav;
  }
  get appPassword(): { appPasswordId: string; password: string } {
    return this.withFileApp().appPassword;
  }
  private withFileApp() {
    if (this.fileApp === null) throw new Error("this version has no file apps: a test that uses one names file_apps in WAKES (src/position.ts)");
    return this.fileApp;
  }
  async connectFileApp(): Promise<void> {
    const appPassword = await this.phone.createAppPassword("E2E phone WebDAV");
    this.fileApp = { appPassword, dav: new DavClient(this.router.url, this.space.davName, appPassword.password) };
  }

  markFailed(): void {
    this.failed = true;
  }

  /** A viewer socket of the phone's web session, torn down with the stack. */
  async viewer(topics: string[] = ["sessions", "status"]): Promise<Viewer> {
    const cookie = this.phone.sessionCookie;
    if (cookie === null) throw new Error("the phone has no web session");
    const v = new Viewer(this.router.url, this.router.origin, cookie, this.certs.caPem);
    this.viewers.push(v);
    await v.connect();
    if (topics.length > 0) await v.subscribe(topics);
    return v;
  }

  /**
   * One more computer of the owner: on the list by its own keys, with a home, an empty linked folder and a daemon, beside the
   * first laptop and torn down with the stack. `more` is what else differs from the first one, such as the binaries of an
   * earlier release, or its `dir`: with one it gets no disk of its own.
   */
  async addLaptop(name: string, more: Partial<LaptopOptions> = {}, listed: Pick<ListedMachine, "apart"> = {}): Promise<Laptop> {
    const first = this.laptop;
    if (first === null) throw new Error("the stack has no laptop to add one to");
    const n = this.moreLaptops.length + 2;
    const dir = join(this.runDir, `l${n}`);
    if (more.dir === undefined) roomFor(this, dir);
    const l = new Laptop({ ...first.o, dir, logFile: join(this.logsDir, `daemon-${n}.log`), deviceName: name, ...more });
    this.moreLaptops.push(l);
    const made = await this.device(name, l, listed);
    l.o.boot = { ...this.boot, laptop: made };
    l.writeConfig();
    await l.storeToken(made.token);
    await l.start();
    return l;
  }

  /** The device of one more computer, which needs no program: by a yes, or with a hub from before the lists by the admin's token. */
  async device(name: string, l?: Laptop, listed: Pick<ListedMachine, "apart"> = {}): Promise<{ device: Device; token: string }> {
    if (this.list === null) return (await this.phone.bearer<{ device: Device; token: string }>(this.boot.admin.token, "POST", "/v1/devices", { kind: "laptop", name })).body;
    const { id, token } = (await this.list.add({ name, kind: "computer", state: l?.stateDir ?? join(this.runDir, "devices", name), folder: l?.spacePath ?? "/work", ...listed }))[0]!;
    return { device: ((await this.phone.devices()) as Device[]).find((d) => d.deviceId === id)!, token };
  }

  /**
   * One more server, for a stack whose first one is the owner's own too (`ownServer`): the computer `by` makes a code for
   * a new server under this name, as `npx lunafold add` does (auth.md §3.1), and a runner comes in with it. With a signed
   * list the server's name and keys go on it instead (trust.md §17); without `wholeFolder` it gets no file. The hub calls
   * it ready when this ends, and it is torn down with the stack. Two calls may run at once.
   */
  async addServer(name: string, by = this.laptop, more: Partial<RunnerOptions> = {}, wholeFolder = true): Promise<AddedServer> {
    const first = this.runner;
    if (first === null || by === null) throw new Error("the stack has no server, or no computer that adds one");
    const n = this.moreServers.length + 2;
    const server = new AddedServer(`server-${n}`, new Runner({ ...first.o, machineToken: undefined, dir: join(this.runDir, `m${n}`), logFile: join(this.logsDir, `runner-${n}.log`), ...more }));
    this.moreServers.push(server);
    if (this.recoveryCode !== "") {
      delete server.runner.o.machineToken;
      await server.start(); // it waits for the list
      await addsServer(by, server.runner, name);
      await this.takesCommands(server, by);
      return server;
    }
    if (this.list === null) {
      const { code } = (await this.phone.bearer<{ code: string }>(by.deviceToken(), "POST", "/v1/enrollment-codes", { kind: "machine", for: "new", via: "ssh", name, address: `dev@server-${n}.invalid`, ...(wholeFolder && { wholeFolder }) })).body;
      server.runner.o.enrollCode = code;
    } else {
      const { token } = (await this.list.add({ name, kind: "server", state: server.runner.stateDir, files: wholeFolder }))[0]!;
      writeFileSync(join(server.runner.stateDir, "device-token"), `${token}\n`, { mode: 0o600 });
    }
    await server.start();
    await this.takesCommands(server, by);
    return server;
  }

  /** As the real add ends (setup/src/add/run.ts): a server that has only said hello is "starting", and no command begins there yet. */
  private async takesCommands(server: AddedServer, by: Laptop): Promise<void> {
    await server.says("connected");
    await waitFor("the hub calls the new server ready", async (seen) => {
      const { body } = await this.phone.bearer<{ machines?: { deviceId: string | null; state: string }[] }>(by.deviceToken(), "GET", "/v1/status");
      seen.value = body.machines?.map(({ deviceId, state }) => ({ deviceId, state }));
      return body.machines?.find((m) => m.deviceId === server.deviceId)?.state === "ready" ? true : undefined;
    }, { timeoutMs: 120_000 });
  }

  /**
   * A computer that Lunafold has never seen: a home folder with a signed-in stand-in `claude`, and no config, key or
   * linked folder. `npx lunafold join` runs on it (NewComputer.join). `hostname` is what it calls itself. `more` is what
   * else differs from the first laptop, such as its `dir`: a folder that is there already, on a disk of its own.
   * `setupFrom` is the setup of an earlier release (`releaseSource`), whose program is then in `more.binaries`.
   */
  newComputer(hostname: string, more: Partial<LaptopOptions> = {}, setupFrom?: string): NewComputer {
    const first = this.laptop;
    if (first === null) throw new Error("the stack has no laptop that made the hub");
    const n = this.moreLaptops.length + 2;
    const dir = join(this.runDir, `l${n}`);
    if (more.dir === undefined) roomFor(this, dir);
    const o = { ...first.o, dir, logFile: join(this.logsDir, `daemon-${n}.log`), deviceName: hostname, folder: null, ...more };
    const c = new NewComputer(o, { router: this.router, workspace: this.space.name, madeOn: LAPTOP_NAME, place: first.o.folder ?? "", logFile: join(this.logsDir, `join-${n}.log`), ...(setupFrom === undefined ? {} : { setupFrom }) });
    this.moreLaptops.push(c);
    return c;
  }

  /** Tears everything down; keeps the run directory when a test failed or LUNAFOLD_E2E_KEEP=1. */
  async stop(): Promise<void> {
    if (this.stopped) return;
    this.stopped = true;
    const errors: unknown[] = [];
    const attempt = async (f: () => Promise<void>): Promise<void> => {
      try {
        await f();
      } catch (err) {
        errors.push(err);
      }
    };
    for (const v of this.viewers) await attempt(() => v.close());
    for (const l of [...this.moreLaptops, ...(this.laptop === null ? [] : [this.laptop])]) await attempt(() => l.stop());
    if (this.provider !== null) await attempt(() => (this.provider as LocalProviderServer).close());
    if (this.server !== null) await attempt(() => (this.server as StandInServer).close());
    await Promise.all(this.moreServers.map((m) => attempt(() => m.stop())));
    if (this.wire !== null) await attempt(() => (this.wire as Wire).close());
    if (this.hostile !== null) await attempt(() => (this.hostile as HostileHub).close());
    if (this.router !== undefined) await attempt(() => this.router.stop());
    const left = liveProcesses();
    for (const p of left) await attempt(async () => void (await p.stop({ graceMs: 2_000, group: true })));
    if (left.length > 0) errors.push(new Error(`processes left after teardown: ${left.map((p) => p.name).join(", ")}`));
    for (const d of this.disks.splice(0)) await attempt(async () => d.eject());
    // After the last process: whatever started an agent has written its line by now.
    if (existsSync(this.agentStarts)) errors.push(new Error(`Lunafold started an agent, in a run without sessions of its own, in: ${readFileSync(this.agentStarts, "utf8").trim()}`));
    if (errors.length > 0) this.failed = true;
    if (!this.failed && !this.env.keep) rmSync(this.runDir, { recursive: true, force: true });
    else console.error(`[e2e] run ${this.runId} kept for inspection: ${this.runDir}`);
    if (errors.length > 0) throw new AggregateError(errors, "e2e teardown failed");
  }
}

/** The hub says and does what the run's position is: no run proves the wrong one without a word. */
async function checkPosition(s: Stack, on: boolean): Promise<void> {
  const { agentSessions } = await s.phone.status();
  if (agentSessions !== (on ? true : undefined)) throw new Error(`the hub says agentSessions ${String(agentSessions)}, in a run ${on ? "with" : "without"} sessions of our own`);
  if (on) return;
  const { body } = await s.phone.web<{ error?: { details?: { reason?: string } } }>("POST", "/v1/sessions", {}, [403]);
  if (body.error?.details?.reason !== "sessions_off") throw new Error(`the hub refuses a session of our own for another reason: ${JSON.stringify(body)}`);
}

export async function startStack(o: StackOptions = {}): Promise<Stack> {
  const env = o.env ?? harnessEnv();
  const slots = o.slots ?? { router: 0, inspector: 1, provider: 2 };
  const s = new Stack(env);
  const sessions = sessionsOn && o.sessions !== "off";
  const off = !sessions ? { noAgent: ["/bin/sh", join(E2E_ROOT, "src", "no-agent.sh"), s.agentStarts] } : {};
  try {
    s.certs = makeCertificates(join(s.runDir, "tls"));
    trustCa(s.certs.caPem);
    const routerPort = env.portBase + slots.router;
    const routerUrl = `https://${ROUTER_HOST}:${routerPort}`;

    const b = o.binaries ?? null;
    if (b !== null) {
      s.stubs = writeStubs(join(s.runDir, "stubs"));
    }
    const runnerSpec = o.runner ?? null;
    if (o.ownServer === undefined && !o.list && (b !== null || runnerSpec !== null)) {
      s.provider = new LocalProviderServer({
        port: env.portBase + slots.provider,
        stopTimeoutMs: o.providerStopTimeoutMs,
        runner: (n) => {
          if (runnerSpec !== null) return runnerSpec(n, s);
          if (s.runner === null) throw new Error("the runner instance is not set up yet");
          return s.runner.spec(n);
        },
      });
      await s.provider.listen();
    }

    const cloudPort = port(env.portBase, "cloud");
    const bootstrap = newBootstrapToken();
    s.bootstrapToken = bootstrap.token;
    s.router = await startRouter({
      dir: join(s.runDir, "router"),
      logFile: join(s.logsDir, "router.log"),
      port: routerPort,
      inspectorPort: env.portBase + slots.inspector,
      host: ROUTER_HOST,
      keyPath: s.certs.keyPath,
      certPath: s.certs.certPath,
      bootstrapSha256: bootstrap.sha256,
      ...(sessions ? {} : { sessions: "off" as const }),
      vars: {
        ...(o.ownServer !== undefined ? { LUNAFOLD_MACHINE_PROVIDER: "own" } : s.provider === null ? { LUNAFOLD_MACHINE_PROVIDER: "none" } : { LUNAFOLD_MACHINE_PROVIDER: "local", LOCAL_PROVIDER_URL: s.provider.url }),
        ...o.routerVars,
      },
      ...(o.routerNumbers === undefined ? {} : { numbers: o.routerNumbers }),
      ...(o.places === undefined ? {} : { places: o.places }),
      ...(o.clock === undefined ? {} : { clock: o.clock }),
      ...(o.hubSource ? { source: o.hubSource } : o.ownServer === undefined ? {} : { cloudUrl: `http://127.0.0.1:${cloudPort}` }),
    });
    if (s.router.url !== routerUrl) throw new Error(`router URL ${s.router.url} differs from ${routerUrl}`);

    if (o.recorded) s.wire = await Wire.start({ port: port(env.portBase, "wire"), hubPort: routerPort, host: ROUTER_HOST, key: s.certs.keyPath, cert: s.certs.certPath });
    if (o.hostile) s.hostile = await HostileHub.start({ port: port(env.portBase, "wire"), router: s.router, certs: s.certs });
    const deviceUrl = s.wire?.url ?? s.hostile?.url ?? s.router.url;

    // Owner setup through the real flows (auth.md §6, §3, §2, §4.4, §7).
    s.phone = new Phone(s.router.url, s.router.origin);
    s.boot = await s.phone.bootstrap(bootstrap.token, {
      laptop: { name: LAPTOP_NAME, appVersion: b?.version.match(/^\d+\.\d+\.\d+/) ? b.version : "0.0.0", os: process.platform === "darwin" ? "darwin" : WINDOWS ? "windows" : "linux", arch: process.arch === "arm64" ? "arm64" : "amd64" },
      space: { name: SPACE_NAME, caseInsensitive: process.platform === "darwin" || WINDOWS },
      // machine.md §5: "fly" returns a machine device token; LUNAFOLD_MACHINE_PROVIDER=local decides the lifecycle.
      machine: { provider: o.list ? "none" : "fly", name: MACHINE_NAME },
    });
    s.space = s.boot.space;
    const setup = await s.phone.mintSetupCode(s.boot.admin.token);
    await s.phone.registerPasskey(setup.code, "E2E phone");
    if (isAwake("file_apps")) await s.connectFileApp();

    if (b !== null && s.stubs !== null) {
      s.runner = new Runner({
        dir: join(s.runDir, "m"),
        logFile: join(s.logsDir, "runner.log"),
        binaries: o.runnerBinaries ?? b,
        stubs: s.stubs,
        routerUrl: o.runnerRouterUrl ?? deviceUrl,
        caFile: s.certs.caCertPath,
        ...(o.list ? {} : { machineToken: s.machine.token }),
        ...off,
        ...(sessions ? {} : { credential: {} }),
        ...(o.idleExitS === undefined ? {} : { idleExitS: o.idleExitS }),
        ...(o.ownServer === undefined && isAwake("power") && !o.list ? {} : { idleExitS: 0 }), // nobody would start it again
        ...(o.machineCredential === undefined ? {} : { credential: o.machineCredential }),
        ...(o.slowInstallMs === undefined ? {} : { slowInstallMs: o.slowInstallMs }),
        ...(o.runnerEnv === undefined ? {} : { env: o.runnerEnv }),
      });
      if (o.ownServer !== undefined) {
        // Before the laptop's daemon, which looks for the provider's tool.
        const fakeCloud = await buildFakeCloud(join(env.stateDir, "bin"));
        s.server = new StandInServer(o.ownServer, { dir: join(s.runDir, "own"), fakeCloud, stubs: s.stubs, runner: s.runner, machineId: s.machine.device.deviceId, apiPort: cloudPort });
      }
      if (o.laptopRoom === true) roomFor(s, join(s.runDir, "l"));
      s.laptop = new Laptop({
        dir: join(s.runDir, "l"),
        logFile: join(s.logsDir, "daemon.log"),
        binaries: o.laptopBinaries ?? b,
        stubs: s.stubs,
        routerUrl: o.laptopRouterUrl ?? deviceUrl,
        caFile: s.certs.caCertPath,
        boot: s.boot,
        deviceName: LAPTOP_NAME,
        ...off,
        ...(o.laptopFolder === undefined ? {} : { folder: o.laptopFolder }),
        ...(o.laptopEnv === undefined ? {} : { env: o.laptopEnv }),
      });
      s.laptop.writeConfig();
      await s.laptop.storeToken(s.boot.laptop.token);
      if (o.list) s.recoveryCode = await beginsTheList(s.laptop);
      else if (!o.hubSource && !o.laptopBinaries && !o.runnerBinaries) {
        const { laptop, runner } = s;
        s.list = await OwnerList.make(
          join(env.stateDir, "bin"),
          { hub: s.router.url, caFile: s.certs.caCertPath, workspace: s.boot.deploymentId, space: { id: s.space.spaceId, name: s.space.name } },
          () => laptop.deviceToken(),
        );
        await s.list.add(
          { id: s.boot.laptop.device.deviceId, name: LAPTOP_NAME, kind: "computer", state: laptop.stateDir, folder: laptop.spacePath },
          { id: s.machine.device.deviceId, name: MACHINE_NAME, kind: "server", state: runner.stateDir, files: true },
        );
        writeFileSync(join(runner.stateDir, "device-token"), `${s.machine.token}\n`, { mode: 0o600 }); // where a server of the list has it
      }
      await s.server?.open(); // after the list, as a real server starts: it has its keys and its token, and changes the token itself from now on
      await o.beforeLaptop?.(s.laptop);
      await s.laptop.start();
    }
    writeFileSync(
      join(s.runDir, "run.json"),
      `${JSON.stringify({ runId: s.runId, router: s.router.url, provider: s.provider?.url ?? null, portBase: env.portBase, slots, laptop: s.laptop?.home ?? null, runner: s.runner?.home ?? null }, null, 2)}\n`,
    );
    if (!o.hubSource) await checkPosition(s, sessions);
    return s;
  } catch (err) {
    s.markFailed();
    try {
      await s.stop();
    } catch (teardown) {
      console.error("[e2e] teardown after a failed start also failed:", teardown);
    }
    throw err;
  }
}

export { port };
