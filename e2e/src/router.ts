// The router under `wrangler dev` (local mode only), on 127.0.0.1 over https. The wrangler config is derived from
// router/wrangler.json into the run directory (absolute `main` and assets, the run's vars), so wrangler's build
// output, state (--persist-to), cache and home all stay inside the run directory. The Worker is built from a copy of
// its sources taken at start: wrangler dev reloads the Worker whenever a watched file changes, which would restart
// the runtime (and drop the Durable Object's pending work) mid-run whenever someone edits router/.
import { randomBytes } from "node:crypto";
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { storageParts } from "../../setup/src/lib/storage-config.ts";
import { ManagedProcess, type SpawnSpec } from "./proc.ts";
import { harnessEnv, homeEnv, REPO_ROOT, WINDOWS } from "./paths.ts";
import { awakeEnv, isAwake, position, switchEnv } from "./position.ts";
import { packedRelease } from "./release.ts";
import { waitFor } from "./wait.ts";

export interface RouterOptions {
  /** Directory of this router instance (config, state, home, cache). A start in a used one goes on with its state. */
  dir: string;
  logFile: string;
  port: number;
  inspectorPort: number;
  /** Router host name; also LUNAFOLD_RP_ID. Must resolve to 127.0.0.1 (localhost). */
  host: string;
  keyPath: string;
  certPath: string;
  bootstrapSha256: string;
  /** Extra or overriding vars (LUNAFOLD_MACHINE_PROVIDER, LOCAL_PROVIDER_URL, ..., also LUNAFOLD_ORIGIN). */
  vars: Record<string, string>;
  /** The hub runs no sessions of our own, whatever the run's position is: LUNAFOLD_SESSIONS is not there. */
  sessions?: "off";
  /** The router had storage of its own before this start: it stays bound beside the bucket (config.md §4). */
  hadOwnStorage?: boolean;
  /** Numbers of config.md §9 that this start has other values for, so that a scenario fills a hub with megabytes. */
  numbers?: Record<string, number>;
  /**
   * `http://127.0.0.1:<port>` of a stand-in for AWS (provider-tools.ts): every call of a start key goes there, and the
   * Worker gets the secret that seals the keys. Without it the hub takes no start key.
   */
  cloudUrl?: string;
  /**
   * Where a caller is (`request.cf`, which Cloudflare sets), by the host name that it calls the hub by. Without it, all of
   * them are at one place, as wrangler dev has it.
   */
  places?: Record<string, Place>;
  /** The Worker's clock is this Mac's until `later` sets it ahead. */
  clock?: true;
  /** The hub of an earlier release (`releaseSource`), in the place of this checkout's. */
  source?: string;
  startTimeoutMs?: number;
}

/** A network's operator and a country. */
export interface Place {
  asn: number;
  country: string;
}

export interface RouterInstance {
  options: RouterOptions;
  /** `https://<host>:<port>`: where it answers. */
  url: string;
  /** LUNAFOLD_ORIGIN, the address that its pages say: `url`, but where `vars` name another. */
  origin: string;
  rpId: string;
  process: ManagedProcess;
  stop(): Promise<void>;
  /** Ends the Worker's runtime and starts it on the same storage: what the hub held in memory and every socket are gone. */
  restart(): Promise<void>;
  /** `wrangler secret put` on the hub that runs: the Worker starts anew with it, on the same storage. */
  putSecret(name: string, value: string): Promise<void>;
  /** SIGKILL to wrangler and its runtime, in the middle of whatever the hub does. `start` brings it back. */
  kill(): Promise<void>;
  /** Starts a hub that was stopped or killed again, on the same storage; resolves when it answers. */
  start(): Promise<void>;
  /** With `clock`: stops the hub and starts it `ms` later by its own clock, on the same storage. */
  later(ms: number): Promise<void>;
}

const ROUTER_DIR = join(REPO_ROOT, "router");
/** What wrangler dev writes into its own log (WRANGLER_LOG_PATH) each time that it has started the Worker anew. */
const STARTED_ANEW = "Local server updated and ready";

/** Variables every harness router gets; `vars` may override them. */
function baseVars(origin: string, host: string): Record<string, string> {
  return {
    LUNAFOLD_PLAN: "paid",
    LUNAFOLD_ORIGIN: origin,
    LUNAFOLD_RP_ID: host,
    LUNAFOLD_STORAGE: "r2",
    LUNAFOLD_MACHINE_PROVIDER: "none",
    ...switchEnv(),
    ...awakeEnv(),
  };
}

/** The storage is what setup writes for a hub (setup/src/lib/storage-config.ts), the rest is router/wrangler.json. */
export function deriveWranglerConfig(origin: string, host: string, vars: Record<string, string>, routerRoot: string, assetsDir: string, hadOwnStorage = false): Record<string, unknown> {
  const base = JSON.parse(readFileSync(join(ROUTER_DIR, "wrangler.json"), "utf8")) as Record<string, unknown> & { r2_buckets: { bucket_name: string }[] };
  const { $schema: _, r2_buckets, ...rest } = base;
  const storage = (vars.LUNAFOLD_STORAGE ?? "r2") as Parameters<typeof storageParts>[0]["storage"];
  const parts = storageParts({ storage, accountId: "", bucketName: r2_buckets[0]!.bucket_name, ownStorage: storage === "do" || hadOwnStorage });
  return {
    ...rest,
    durable_objects: parts.durableObjects,
    migrations: parts.migrations,
    ...(parts.r2Buckets === undefined ? {} : { r2_buckets: parts.r2Buckets }),
    main: join(routerRoot, String(base.main)),
    assets: { ...(base.assets as Record<string, unknown>), directory: assetsDir },
    vars: { ...(base.vars as Record<string, string>), ...baseVars(origin, host), ...vars },
  };
}

/** Puts other values for `numbers` into the copy of config.md §9 that the Worker is built from. */
export function setNumbers(routerRoot: string, numbers: Record<string, number>): void {
  const path = join(routerRoot, "..", "contracts/ts/src/index.ts");
  let text = readFileSync(path, "utf8");
  for (const [name, value] of Object.entries(numbers)) {
    const line = new RegExp(`^  ${name}: \\d+,$`, "gm");
    if (text.match(line)?.length !== 1) throw new Error(`${name} is no number of config.md §9`);
    text = text.replace(line, `  ${name}: ${value},`);
  }
  writeFileSync(path, text);
}

/**
 * Copies router/src with the sources it imports by relative path (contracts/ts/src with the agents' files,
 * providers/src) and their tsconfig.json files into `<dir>/src`, keeping the repository layout, plus the built web page
 * (or an empty assets directory). Returns the copied router root and assets directory.
 */
export function snapshotRouter(dir: string, source?: string): { routerRoot: string; assetsDir: string } {
  const snap = join(dir, "src");
  rmSync(snap, { recursive: true, force: true });
  // LUNAFOLD_E2E_ROUTER_SRC: a root laid out like the repository, from which all of these are copied instead (a chaos
  // check breaks a router mechanism in a scratch copy to see its scenario fail).
  const from = source ?? process.env.LUNAFOLD_E2E_ROUTER_SRC ?? REPO_ROOT;
  for (const pkg of ["router", "contracts/ts", "providers"]) {
    cpSync(join(from, pkg, "src"), join(snap, pkg, "src"), { recursive: true });
    cpSync(join(from, pkg, "tsconfig.json"), join(snap, pkg, "tsconfig.json"));
  }
  // The agents' profiles, the list of agents and the path rules, which contracts/ts/src imports; an older source has not all.
  for (const data of ["agent-profiles", "agent-list.json", "examples/state/PathRules.json"]) {
    if (existsSync(join(from, "contracts", data))) cpSync(join(from, "contracts", data), join(snap, "contracts", data), { recursive: true });
  }
  const routerRoot = join(snap, "router");
  symlinkSync(join(ROUTER_DIR, "node_modules"), join(routerRoot, "node_modules"), WINDOWS ? "junction" : "dir"); // not everybody may make a link there
  const assetsDir = join(dir, "assets");
  const built = join(ROUTER_DIR, "web", "dist");
  if (existsSync(built)) cpSync(built, assetsDir, { recursive: true });
  else mkdirSync(assetsDir, { recursive: true });
  return { routerRoot, assetsDir };
}

/** The end of an entry of the harness: the Worker as always. */
const EXPORTS = `export * from "./index.ts";
export { default } from "./index.ts";
`;
/**
 * What sleeps in this version signs nothing, and a hub with a list of machines refuses that: in the tests of it the hub takes
 * it (`takeUnsigned`). As people get it, it refuses it too, but for what an agent keeps in a file that wakes that (WAKES).
 */
const unsignedEntry = (): string => {
  const where = position === "off" ? (isAwake("agent_state") ? '"agents"' : null) : "";
  return where === null ? "" : `import { takeUnsigned } from "./control/files/signed.ts";
takeUnsigned(${where});
`;
};

/**
 * An entry of its own for the Worker, in the run's folder: it puts the stand-in in the place of the fetch that start keys
 * are used with (`setCloudFetch`), then it is the Worker as always. So the Worker itself has no switch that could send a
 * key somewhere else.
 */
export function cloudEntry(cloudUrl: string): string {
  if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(cloudUrl)) throw new Error(`the stand-in for AWS has to be on 127.0.0.1, not at ${cloudUrl}`);
  return `import { setCloudFetch } from "./control/startkey/cloud.ts";
setCloudFetch(async (url, init) => {
  const r = new Request(url, init);
  const body = JSON.stringify({ method: r.method, url: r.url, headers: [...r.headers], body: await r.text() });
  return fetch("${cloudUrl}/", { method: "POST", body, signal: init?.signal, redirect: "manual" });
});
`;
}

/** The same for `places`: only the platform can say where a caller is, so the Worker has no switch for it. */
export function placesEntry(places: Record<string, Place>): string {
  return `import worker from "./index.ts";
const places = ${JSON.stringify(places)};
export * from "./index.ts";
export default {
  ...worker,
  fetch(request, env, ctx) {
    const at = places[new URL(request.url).hostname];
    return worker.fetch(at === undefined ? request : new Request(request, { cf: { ...request.cf, ...at } }), env, ctx);
  },
};
`;
}

/**
 * The same for `clock`: the time of the Worker's own seam for tests (src/lib/clock.ts), `ahead` of this Mac's. The runtime
 * rings the hub's alarms by this Mac's clock, so their times are carried over.
 */
export function clockEntry(ahead: number): string {
  return `import { setClock } from "./lib/clock.ts";
import { Control as Real } from "./index.ts";
const ahead = ${ahead};
setClock(() => Date.now() + ahead);
export class Control extends Real {
  constructor(ctx, env) {
    const s = ctx.storage;
    const [set, get] = [s.setAlarm.bind(s), s.getAlarm.bind(s)];
    s.setAlarm = (at, o) => set(Number(at) - ahead, o);
    s.getAlarm = async (o) => {
      const at = await get(o);
      return at === null ? null : at + ahead;
    };
    super(ctx, env);
  }
}
`;
}

export async function startRouter(o: RouterOptions): Promise<RouterInstance> {
  const url = `https://${o.host}:${o.port}`;
  const origin = o.vars.LUNAFOLD_ORIGIN ?? url;
  mkdirSync(o.dir, { recursive: true, mode: 0o700 });
  const { routerRoot, assetsDir } = snapshotRouter(o.dir, o.source);
  setNumbers(routerRoot, o.numbers ?? {});
  const configPath = join(o.dir, "wrangler.json");
  // Local secrets for wrangler dev; the values are hashes, but they are Worker secrets, so they stay out of argv.
  const secrets: Record<string, string> = { LUNAFOLD_BOOTSTRAP_SHA256: o.bootstrapSha256 };
  const entry = join(routerRoot, "src", "e2e-entry.ts");
  if (o.places !== undefined && (o.cloudUrl !== undefined || o.clock !== undefined)) throw new Error("a hub with places has no other part of the harness: no cloudUrl and no clock");
  let ahead = 0;
  /** A clock and the stand-in for AWS go together: one entry names the exports. */
  const writeEntry = (): void => {
    const unsigned = o.source ? "" : unsignedEntry(); // an earlier hub knows no list
    const parts = [...(unsigned === "" ? [] : [unsigned]), ...(o.cloudUrl === undefined ? [] : [cloudEntry(o.cloudUrl)]), ...(o.clock === undefined ? [] : [clockEntry(ahead)])];
    if (parts.length > 0) writeFileSync(entry, `${parts.join("")}${o.places === undefined ? EXPORTS : placesEntry(o.places)}`);
  };
  writeEntry();
  if (o.cloudUrl !== undefined) {
    secrets.LUNAFOLD_START_KEY_SECRET = randomBytes(32).toString("base64url");
  }
  // A packed release has its hub ready, as setup uploads it. One with a part of the harness inside is built from the sources.
  const sources = o.source !== undefined || process.env.LUNAFOLD_E2E_ROUTER_SRC !== undefined || o.numbers !== undefined || existsSync(entry);
  const release = sources ? null : packedRelease(harnessEnv().stateDir);
  const packed = release === null ? {} : { main: join(release.root, "assets", "router", "worker.js"), no_bundle: true, find_additional_modules: false };
  const writeSetUp = (): void => {
    writeFileSync(join(o.dir, ".dev.vars"), Object.entries(secrets).map(([k, v]) => `${k}=${v}\n`).join(""), { mode: 0o600 });
    // After the secrets: a change of this file makes wrangler dev start the Worker anew, one of the secrets does not.
    // wrangler dev gives the Worker only the secrets that the config names; Cloudflare gives it all that it has.
    const config = { ...deriveWranglerConfig(origin, o.host, o.vars, routerRoot, release === null ? assetsDir : join(release.root, "assets", "router", "web"), o.hadOwnStorage), ...packed, secrets: { required: Object.keys(secrets) } };
    if (o.sessions === "off") delete (config as unknown as { vars: Record<string, string> }).vars.LUNAFOLD_SESSIONS;
    writeFileSync(configPath, JSON.stringify({ ...config, ...(existsSync(entry) && { main: entry }) }, null, 2));
  };
  writeSetUp();
  const wranglerLogs = join(o.dir, "wrangler-logs");
  const home = join(o.dir, "home");
  mkdirSync(home, { recursive: true, mode: 0o700 });
  const env: Record<string, string> = {
    PATH: process.env.PATH ?? "/usr/bin:/bin",
    ...homeEnv(home, (WINDOWS ? process.env.TEMP : process.env.TMPDIR) ?? "/tmp"),
    XDG_CONFIG_HOME: join(home, ".config"),
    WRANGLER_SEND_METRICS: "false",
    WRANGLER_LOG_PATH: wranglerLogs,
    // On by default, wrangler writes every span and log line to a database of its own. On a busy disk that falls behind
    // ("error exporting spans to the OTLP collector" in router.log), and every request waits for it, up to a minute.
    X_LOCAL_OBSERVABILITY: "false",
    CLOUDFLARE_CF_FETCH_ENABLED: "false",
    // A busy Mac tells of new files seconds late. wrangler dev would take the page's files, copied just before, for a
    // change and start the Worker anew in the middle of a test, which cuts every socket. So it looks at their times.
    ...(process.platform === "darwin" ? { CHOKIDAR_USEPOLLING: "1", CHOKIDAR_INTERVAL: "500" } : {}),
    MINIFLARE_CACHE_DIR: join(o.dir, "cache"),
    NO_COLOR: "1",
    FORCE_COLOR: "0",
  };
  const spec: SpawnSpec = {
    // Without the .cmd that npm puts there on Windows, which only a shell starts.
    command: process.execPath,
    args: [
      join(ROUTER_DIR, "node_modules", "wrangler", "bin", "wrangler.js"),
      "dev",
      "--config", configPath,
      "--ip", "127.0.0.1",
      "--port", String(o.port),
      "--inspector-ip", "127.0.0.1",
      "--inspector-port", String(o.inspectorPort),
      "--local-protocol", "https",
      "--https-key-path", o.keyPath,
      "--https-cert-path", o.certPath,
      "--persist-to", join(o.dir, "state"),
      "--show-interactive-dev-session=false",
      "--log-level", "info",
    ],
    env,
    cwd: o.dir,
    logFile: o.logFile,
  };
  const instance: RouterInstance = {
    options: o,
    url,
    origin,
    rpId: o.host,
    process: new ManagedProcess("router", spec),
    async stop() {
      await instance.process.stop({ graceMs: 10_000, group: true });
    },
    async restart() {
      await instance.stop();
      await instance.start();
    },
    async kill() {
      const p = instance.process;
      p.note("SIGKILL to the hub");
      p.killGroup("SIGKILL");
      await p.wait();
      await p.closeLog();
    },
    async start() {
      instance.process = new ManagedProcess("router", spec);
      await healthy();
    },
    async later(ms) {
      if (o.clock === undefined) throw new Error("this hub has the clock of this Mac: RouterOptions.clock");
      await instance.stop();
      ahead += ms;
      writeEntry();
      await instance.start();
    },
    async putSecret(name, value) {
      const starts = (): number => readdirSync(wranglerLogs).map((f) => readFileSync(join(wranglerLogs, f), "utf8")).join("").split(STARTED_ANEW).length;
      const before = starts();
      secrets[name] = value;
      writeSetUp();
      await waitFor(`wrangler dev started the Worker anew with ${name}`, () => (starts() > before ? true : undefined), { timeoutMs: 60_000 });
      await healthy();
    },
  };
  const healthy = (): Promise<boolean> =>
    waitFor(
      `router health at ${url}/v1/health`,
      async () => {
        const proc = instance.process;
        if (!proc.running) throw new Error(`wrangler dev exited (${JSON.stringify(proc.exit)}); see ${o.logFile}`);
        try {
          const res = await fetch(`${url}/v1/health`, { signal: AbortSignal.timeout(5_000) });
          return res.status === 200 ? true : undefined;
        } catch {
          return undefined;
        }
      },
      { timeoutMs: o.startTimeoutMs ?? 90_000, intervalMs: 250 },
    );
  try {
    await healthy();
  } catch (err) {
    await instance.stop();
    throw err;
  }
  return instance;
}
