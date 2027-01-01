// Fakes of Cloudflare (wrangler + REST) and of the router the deployed Worker runs.
import { createHash } from "node:crypto";
import { SIGN_IN_PERMISSIONS } from "../../src/constants.ts";
import { pathsFor, wranglerJs } from "../../src/context.ts";
import type { BootstrapRequest, BootstrapResponse, Device, MachineStatus, Passkey, Space, StorageKind, StorageStatus } from "../../src/contract.ts";
import { ApiError, SetupError } from "../../src/errors.ts";
import { storageOf } from "../../src/io/cloudflare-api.ts";
import type { CloudflareApi, RouterClient, SignInEnd, Wrangler, WranglerMode } from "../../src/io/types.ts";
import type { FakeFs } from "./fake-fs.ts";

export const ACCOUNT_ID = "a".repeat(32);
/** A ULID-shaped id body (README §4): 26 Crockford base32 characters. */
const ulid = (n: number) => `01j${String(n).padStart(23, "0")}`;
const sha = (s: string) => createHash("sha256").update(s).digest("hex");
export const cfError = (status: number, code: string, msg = "error", retryable = false) => new ApiError("cloudflare", status, code, msg, retryable);

export interface FakeWorker {
  config: Record<string, unknown>;
  secrets: Record<string, string>;
  /** 0: an upload was cut when it had made the name, and there is nothing in it. */
  deploys: number;
  createdAt?: number;
  /** The deployed worker.js. */
  bundle?: string;
}

export interface SecretsFileSeen {
  path: string;
  dirMode: number;
  fileMode: number;
  content: Record<string, string>;
}

export class FakeCloudflare {
  /** Setup's own sign-ins that live at Cloudflare, by their credential: after a run there is none. */
  live = new Set<string>();
  /** false: this computer has no network. */
  online = true;
  /** Those of them that ran out: Cloudflare answers 401 until wrangler has renewed them. */
  ranOut = new Set<string>();
  /** false: wrangler gives the credential that ran out again and again. */
  renews = true;
  /** How the next sign-ins end; then each one works. "waits": nobody chooses, so only the run itself can end it. */
  loginEnds: (SignInEnd | "waits")[] = [];
  /** While Cloudflare's page is open. */
  onLogin: () => Promise<void> | void = () => undefined;
  /** What each sign-in asked for, and what the person left ticked on Cloudflare's page. */
  asked: { permissions: readonly string[]; way: "browser" | "device" }[] = [];
  granted: readonly string[] = SIGN_IN_PERMISSIONS;
  logins = 0;
  logouts = 0;
  /** Cloudflare does not hear the end of a sign-in: wrangler stops before it deletes its file. */
  deaf = false;
  /** What Cloudflare says to the person's CLOUDFLARE_API_TOKEN. */
  apiToken: "works" | "refused" | "may not list" = "works";
  email = "owner@example.com";
  accounts = [{ id: ACCOUNT_ID, name: "Owner's Account" }];
  subdomain: string | null = "owner";
  takenSubdomains = new Set<string>();
  workers = new Map<string, FakeWorker>();
  /** The Workers of further accounts, by the account's id; `workers` holds those of every account that is not here. */
  elsewhere = new Map<string, Map<string, FakeWorker>>();
  buckets = new Map<string, { managed: boolean; customDomains: string[] }>();
  /** Workers of which Cloudflare does not say how they are set up. */
  silent = new Set<string>();
  /** Cloudflare takes no Worker away. */
  keepsWorkers = false;
  /** false: Cloudflare does not say which bucket a Worker uses. */
  tellsBucket = true;
  /** So many calls to R2 find it turned off. */
  notEntitled = 0;
  zones = new Map<string, { name: string; alwaysHttps: boolean }>();
  httpsWriteDenied = false;
  httpsReadDenied = false;
  /** So many uploads fail before the Worker is there, when it is no more than a name, or right after it is there. */
  failDeploys = 0;
  emptyDeploys = 0;
  cutDeploys = 0;
  deployCalls: { configPath: string; secretsFile: string | null; upgrade: boolean; config: Record<string, unknown> }[] = [];
  secretsFiles: SecretsFileSeen[] = [];
  putSecretsCalls: Record<string, string | null>[] = [];
  wranglerInits: WranglerMode[] = [];
  /** Where Cloudflare's tool has to be before anything is asked of it. */
  toolJs = wranglerJs(pathsFor("/Users/owner")).replaceAll("\\", "/");
  /** Every call to the account, in order: its name, then what followed the account's id. */
  calls: string[] = [];
  /** What the next calls of a name get in place of their answer. */
  refusals: { call: string; error: Error; times: number }[] = [];

  /** `fs`: the files of the Mac that runs wrangler; a test of a second Mac on the account sets that one's. */
  constructor(
    public fs: FakeFs,
    private now: () => number = () => 0,
  ) {}

  refuse(call: string, error: Error, times = 1): this {
    this.refusals.push({ call, error, times });
    return this;
  }

  /** A Worker that this computer did not make; `account`: in that one, a further account. One with an address is a hub with lists. */
  put(name: string, its: Record<string, string> = {}, more: Partial<FakeWorker> = {}, account?: string): this {
    const there = account === undefined ? this.workers : (this.elsewhere.get(account) ?? new Map<string, FakeWorker>());
    const vars = its.LUNAFOLD_ORIGIN === undefined ? its : { LUNAFOLD_HUB_VERSION: "0.2.0", ...its };
    there.set(name, { config: { name, vars }, secrets: {}, deploys: 1, ...more });
    if (account !== undefined) this.elsewhere.set(account, there);
    return this;
  }

  /** A hub of 0.1.3, which wrote neither its version nor a name into the settings. */
  putOlder(name: string, createdAt: number, account?: string): this {
    return this.put(name, {}, { createdAt, config: { name, vars: { LUNAFOLD_ORIGIN: `https://${name}.owner.workers.dev` } } }, account);
  }

  /** All that the account holds now. */
  holds() {
    return structuredClone({ workers: this.workers, elsewhere: this.elsewhere, buckets: this.buckets, subdomain: this.subdomain, zones: this.zones });
  }

  wrangler(opts: WranglerMode): Wrangler {
    // What the fake npm put there (world.ts): the real one is a file that node starts.
    const version = async () => this.fs.text(this.toolJs);
    // wrangler would take the login of the person's own wrangler: without a sign-in it is asked for its version alone.
    if (opts.apiToken === null && opts.home === null) return { version } as Wrangler;
    if (this.fs.text(this.toolJs) === null) throw new Error("fake wrangler: Cloudflare's tool is not there yet");
    this.wranglerInits.push(opts);
    const file = `${opts.home}/.wrangler/config/default.toml`;
    const signedIn = () => /oauth_token = "(.+)"/.exec(this.fs.text(file) ?? "")?.[1] ?? null;
    const signIn = (token: string) => {
      this.live.add(token);
      this.fs.writeSync(file, `oauth_token = "${token}"\n`, 0o600);
      return token;
    };
    const mayWork = () => {
      if (opts.apiToken === null ? !this.live.has(signedIn() ?? "") : this.apiToken === "refused") throw new Error("fake wrangler: not signed in");
    };
    const signedOut = { loggedIn: false, email: null, accounts: [] };
    return {
      version,
      whoami: async () => {
        const { email, accounts } = this;
        if (opts.apiToken !== null) {
          if (this.apiToken === "refused") return signedOut;
          return { loggedIn: true, email, accounts: this.apiToken === "works" ? accounts : [] };
        }
        return signedIn() === null ? signedOut : { loggedIn: true, email, accounts, permissions: [...this.granted] };
      },
      login: async ({ permissions, way, onLink, signal }) => {
        if (opts.home === null || !this.fs.isDir(opts.home)) throw new Error("fake wrangler: a sign-in needs its folder");
        this.logins++;
        this.asked.push({ permissions, way });
        const end = this.loginEnds.shift() ?? { end: "signed_in" };
        // Of a port that is in use wrangler knows before anybody can use the link.
        if (end === "waits" || end.end !== "port_in_use") {
          if (way === "browser") onLink("https://dash.cloudflare.com/oauth2/fake-sign-in", null);
          else onLink("https://dash.cloudflare.com/oauth2/device?user_code=WXYZ-1234", "WXYZ-1234");
        }
        await this.onLogin();
        if (end === "waits") {
          await new Promise<void>((resolve) => {
            if (signal?.aborted) resolve();
            else signal?.addEventListener("abort", () => resolve());
          });
          return { end: "stopped" };
        }
        if (end.end === "signed_in") signIn(`cf-oauth-token-${this.logins}`);
        return end;
      },
      logout: async () => {
        this.logouts++;
        if (this.deaf) throw new SetupError("wrangler_failed", "The sign-out did not work.");
        this.live.delete(signedIn() ?? "");
        this.fs.files.delete(file);
      },
      authToken: async () => {
        if (opts.apiToken !== null) return opts.apiToken;
        const token = signedIn();
        if (token === null) throw new SetupError("wrangler_failed", "Cloudflare's tool failed: `wrangler auth token` ended with 1.");
        if (!this.renews || !this.ranOut.delete(token)) return token;
        this.live.delete(token);
        return signIn(`${token}-renewed`);
      },
      deploy: async (a) => {
        mayWork();
        const config = JSON.parse(this.fs.text(a.configPath) ?? "null") as Record<string, unknown>;
        this.deployCalls.push({ configPath: a.configPath, secretsFile: a.secretsFile, upgrade: a.upgrade, config });
        if (this.fs.files.get(`${a.dir}/worker.js`) === undefined) throw new Error("fake wrangler: worker.js missing");
        if (this.fs.text(`${a.dir}/web/index.html`) === null) throw new Error("fake wrangler: web/index.html missing");
        let secrets: Record<string, string> = {};
        if (a.secretsFile !== null) {
          const f = this.fs.files.get(a.secretsFile);
          if (f === undefined) throw new Error("fake wrangler: secrets file missing");
          const dir = a.secretsFile.slice(0, a.secretsFile.lastIndexOf("/"));
          secrets = JSON.parse(new TextDecoder().decode(f.data)) as Record<string, string>;
          this.secretsFiles.push({ path: a.secretsFile, dirMode: this.fs.dirs.get(dir) ?? -1, fileMode: f.mode, content: secrets });
        }
        const failed = () => new SetupError("wrangler_failed", "wrangler deploy failed (exit 1).", undefined, { why: "The upload was cut. [code: 10013]" });
        if (this.failDeploys > 0) {
          this.failDeploys--;
          throw failed();
        }
        const name = String(config.name);
        const workers = this.elsewhere.get(a.accountId) ?? this.workers;
        const existing = workers.get(name);
        if (this.emptyDeploys > 0) {
          this.emptyDeploys--;
          if (existing === undefined) workers.set(name, { config: { name, vars: {} }, secrets: {}, deploys: 0, createdAt: this.now() });
          throw failed();
        }
        const required = ((config.secrets as { required?: string[] } | undefined)?.required ?? []) as string[];
        const have = { ...(existing?.secrets ?? {}), ...secrets };
        const missing = required.filter((r) => !(r in have));
        if (missing.length > 0) throw new SetupError("wrangler_failed", `required secrets missing: ${missing.join(",")}`);
        const unknown = (config.r2_buckets as { bucket_name: string }[] | undefined)?.find((b) => !this.buckets.has(b.bucket_name));
        if (unknown !== undefined) throw new SetupError("wrangler_failed", `R2 bucket '${unknown.bucket_name}' not found.`);
        // Without the last migration in the config wrangler sends all of them again, and Cloudflare refuses a class that is there.
        const tags = (c: Record<string, unknown> | undefined) => ((c?.migrations as { tag: string }[] | undefined) ?? []).map((m) => m.tag);
        const last = tags(existing?.config).at(-1);
        if (last !== undefined && !tags(config).includes(last)) throw new SetupError("wrangler_failed", "Cannot apply new-sqlite-class migration to a class that is there.");
        workers.set(name, {
          createdAt: this.now(),
          ...existing,
          config,
          secrets: have,
          deploys: (existing?.deploys ?? 0) + 1,
          bundle: this.fs.text(`${a.dir}/worker.js`) ?? "",
        });
        if (this.cutDeploys > 0) {
          this.cutDeploys--;
          throw failed();
        }
        const targets: string[] = [];
        if (config.workers_dev === true && this.subdomain !== null) targets.push(`https://${name}.${this.subdomain}.workers.dev`);
        return { targets, versionId: `v${this.deployCalls.length}` };
      },
      putSecrets: async (a) => {
        mayWork();
        this.putSecretsCalls.push(a.secrets);
        const w = (this.elsewhere.get(a.accountId) ?? this.workers).get(a.workerName);
        if (w === undefined) throw new SetupError("wrangler_failed", "worker not found");
        for (const [k, v] of Object.entries(a.secrets)) {
          if (v === null) delete w.secrets[k];
          else w.secrets[k] = v;
        }
      },
    };
  }

  api(token: string): CloudflareApi {
    const accepted = () =>
      this.wranglerInits.some((o) => o.apiToken === token) ? this.apiToken !== "refused" : this.live.has(token) && !this.ranOut.has(token);
    const r2 = () => {
      if (this.notEntitled === 0) return;
      this.notEntitled--;
      throw cfError(403, "10042", "Please enable R2 through the Cloudflare Dashboard.");
    };
    const bucket = (n: string) => {
      const b = this.buckets.get(n);
      if (b === undefined) throw cfError(404, "10006", "bucket not found");
      return b;
    };
    const workersOf = (account: string) => this.elsewhere.get(account) ?? this.workers;
    const answers: CloudflareApi = {
      reached: async () => {
        if (!this.online) throw new ApiError("cloudflare", 0, null, "GET https://api.cloudflare.com/client/v4/ips: fetch failed", true);
      },
      listWorkers: async (a) => [...workersOf(a)].map(([name, w]) => ({ name, createdAt: w.createdAt ?? null })),
      workerSettings: async (a, n) => {
        const w = workersOf(a).get(n);
        if (w === undefined || w.deploys === 0 || this.silent.has(n)) return null;
        const c = w.config as {
          vars?: Record<string, string>;
          r2_buckets?: { binding: string; bucket_name: string }[];
          durable_objects?: { bindings: { name: string }[] };
        };
        const { S3_BUCKET: _, ...vars } = c.vars ?? {};
        return {
          vars: this.tellsBucket ? { ...c.vars } : vars,
          bindings: [
            ...(c.r2_buckets ?? []).map((b) => ({ name: b.binding, type: "r2_bucket", ...(this.tellsBucket ? { bucket: b.bucket_name } : {}) })),
            ...(c.durable_objects?.bindings ?? []).map((b) => ({ name: b.name, type: "durable_object_namespace" })),
            ...Object.keys(w.secrets).map((name) => ({ name, type: "secret_text" })),
          ],
        };
      },
      getWorkersSubdomain: async () => this.subdomain,
      subdomainAvailable: async (_a, n) => !this.takenSubdomains.has(n),
      createWorkersSubdomain: async (_a, n) => {
        if (this.subdomain !== null) throw new Error("fake Cloudflare: this account has its address name already");
        this.subdomain = n;
      },
      workerExists: async (a, n) => (workersOf(a).get(n)?.deploys ?? 0) > 0,
      deleteWorker: async (a, n) => {
        if (this.keepsWorkers) throw cfError(500, "10013", "An unknown error has occurred.");
        workersOf(a).delete(n);
      },
      workerStorage: async (a, n) => {
        const its = await answers.workerSettings(a, n);
        return its === null ? null : storageOf(its);
      },
      listBuckets: async () => {
        r2();
        return [...this.buckets.keys()].map((name) => ({ name }));
      },
      createBucket: async (_a, n) => {
        r2();
        if (this.buckets.has(n)) return "exists";
        this.buckets.set(n, { managed: false, customDomains: [] });
        return "created";
      },
      getBucket: async (_a, n) => {
        r2();
        return this.buckets.has(n) ? { name: n } : null;
      },
      getManagedDomain: async (_a, n) => ({ enabled: bucket(n).managed, domain: bucket(n).managed ? `pub-x.r2.dev` : null }),
      setManagedDomain: async (_a, n, enabled) => {
        bucket(n).managed = enabled;
      },
      listBucketCustomDomains: async (_a, n) => bucket(n).customDomains,
      findZone: async (_a, host) => {
        const pieces = host.split(".");
        while (pieces.length > 1) {
          const name = pieces.join(".");
          for (const [id, z] of this.zones) if (z.name === name) return { id, name };
          pieces.shift();
        }
        return null;
      },
      getAlwaysUseHttps: async (id) => {
        if (this.httpsReadDenied) throw cfError(403, "10000", "Authentication error");
        return this.zones.get(id)?.alwaysHttps ?? false;
      },
      setAlwaysUseHttps: async (id) => {
        if (this.httpsWriteDenied) throw cfError(403, "10000", "Authentication error");
        const z = this.zones.get(id);
        if (z) z.alwaysHttps = true;
      },
    };
    const asked = (name: string, answer: (...args: string[]) => Promise<unknown>) => async (...args: string[]) => {
      // A loop of answers alone would hold up the test and its time limit too.
      if (this.calls.push([name, ...args.slice(1)].join(" ")) > 5000) throw new Error("fake Cloudflare: setup asks without end");
      const refusal = this.refusals.find((r) => r.call === name && r.times > 0);
      if (refusal !== undefined) {
        refusal.times--;
        throw refusal.error;
      }
      // Whether Cloudflare answers at all is asked before there is a login.
      if (name === "reached") return answer(...args);
      if (token === "") throw new Error("empty token");
      if (!accepted()) throw cfError(401, "10000", "Authentication error");
      return answer(...args);
    };
    return Object.fromEntries(Object.entries(answers).map(([name, answer]) => [name, asked(name, answer)])) as unknown as CloudflareApi;
  }
}

export interface FakeDevice {
  deviceId: string;
  kind: "laptop" | "machine";
  name: string;
  primary: boolean;
  /** One more computer: its program says hello too. */
  joined?: true;
  /** null after a recovery until the device is re-tokened (auth.md §6). */
  token: string | null;
  revoked: boolean;
  /** Of a server: the address that its install ran at ("": a pasted line), and the version that it says. */
  at?: string;
  appVersion?: string;
  /** An add brought it in; absent for one that came with a code of setup itself (files-api.md §12). */
  addedVia?: "ssh" | "line";
}

export interface FakeDeployment {
  deploymentId: string;
  usedHashes: Set<string>;
  admins: Set<string>;
  devices: FakeDevice[];
  passkeys: Passkey[];
  setupCodes: { code: string; expiresAt: number; used: boolean }[];
  enrollmentCodes: string[];
  spaceId: string;
  spaceName: string;
  /** Stays when the name changes. */
  spaceDavName: string;
  bootstraps: BootstrapRequest[];
  /** The machines of its newest list (contracts/trust.md §3); absent before the first one. */
  list?: Set<string>;
  /** The bucket that its files are in or went to by its own record (state.md §2.4); absent: they are in its own storage. */
  bucket?: string;
}

const serversOf = (d: FakeDeployment): FakeDevice[] => d.devices.filter((x) => x.kind === "machine" && !x.revoked);

/** The storage that a Worker's configuration names. */
const storageIn = (config: Record<string, unknown>) => {
  const vars = config.vars as Record<string, string>;
  const bucket = (config.r2_buckets as { bucket_name: string }[] | undefined)?.[0]?.bucket_name ?? vars.S3_BUCKET;
  const { bindings } = config.durable_objects as { bindings: { name: string }[] };
  return { kind: vars.LUNAFOLD_STORAGE as StorageKind, bucket, own: bindings.some((b) => b.name === "BLOBS") };
};

/** The router as the deployed Worker would behave, keyed by the Worker's LUNAFOLD_ORIGIN. */
export class FakeRouter {
  deployments = new Map<string, FakeDeployment>();
  unhealthyChecks = 0;
  /** The account's free day is used up: until when. The hub answers nothing else then. */
  usedUpUntil = 0;
  bootstrapNetworkFailures = 0;
  /** Answers given by a Worker version that still holds the previous bootstrap secret. */
  staleBootstrapAnswers = 0;
  bootstrapCalls = 0;
  /** So many first calls and recoveries are done, and their answer gets lost on the way. */
  lostAnswers = 0;
  /** Overrides the version `GET /v1/health` reports with a credential (default: the deployed bundle's). */
  reportedVersion: string | null | undefined = undefined;
  /** This computer's program is connected (the world says when). */
  laptopOnline: () => boolean = () => false;
  /** false: a hub from before `DeploymentStatus.passkeys`. */
  tellsPasskeys = true;
  machineStops = 0;
  /** The first server's state: an installed machine comes online unless a test says otherwise. */
  ownMachineState: MachineStatus["state"] = "ready";
  /** The state of one server, by its id. */
  states = new Map<string, MachineStatus["state"]>();
  /** Whom each code is for (auth.md §3), and the codes that install.sh has brought to a server. */
  private codes = new Map<string, { name: string; deviceId?: string }>();
  private brought: { code: string; at: string; version: string }[] = [];
  /** What each question says of the first server's stop and start, the last one from then on. */
  ownPower: NonNullable<MachineStatus["power"]>["state"][] = [];
  /** How often the first server was looked at. */
  machineReads = 0;
  /** `POST /v1/machine/stop` answers with this error instead of draining (e.g. `409 machine_busy`). */
  stopMachineError: ApiError | null = null;
  /** It has a list of machines and gives no enrollment code any more. */
  noCodes = false;
  /** Every route that has no fake of its own (`RouterClient.call`). */
  onCall: (c: { url: string; method: string; path: string; token: string | null; body: unknown }) => unknown = (c) => {
    throw new Error(`fake hub: ${c.method} ${c.path} has no answer`);
  };
  /** false: a router that does not say where its files are. */
  tellsStorage = true;
  /** false: a router that got a bucket has not begun to move its files there. */
  moves = true;
  /** What the router's drain does to the machine (the world stops the Fly machine). */
  onMachineStop: () => void = () => undefined;
  /** Called when a setup code is minted: by default the owner registers a passkey from an iPhone. */
  onSetupCode: (d: FakeDeployment, code: string) => void = (d) => this.register(d, "iPhone", "Mozilla/5.0 (iPhone) Safari");
  private seq = 0;

  constructor(
    private cf: FakeCloudflare,
    private now: () => number,
  ) {}

  register(d: FakeDeployment, name: string, userAgent: string): Passkey {
    const id = `pky_${ulid(++this.seq)}`;
    const p: Passkey = { passkeyId: id, name, createdAt: this.now(), lastUsedAt: null, backedUp: true, deviceType: "multiDevice", transports: ["internal"] };
    d.passkeys.push(p);
    return p;
  }

  /**
   * The hub starts with the configuration that it has now. With a bucket it moves its files there by itself. Whether it
   * finds them: with another storage than the one they are in it does not.
   */
  findsFiles(name: string): boolean {
    const d = this.deployments.get(name);
    const w = this.cf.workers.get(name);
    if (d === undefined || w === undefined) return false;
    const { bucket, own } = storageIn(w.config);
    if (d.bucket !== undefined) return bucket === d.bucket && this.cf.buckets.has(bucket);
    if (!own) return false;
    if (bucket !== undefined && this.moves) d.bucket = bucket;
    return true;
  }

  private storage(name: string, d: FakeDeployment, config: Record<string, unknown>): StorageStatus {
    const wrong = this.findsFiles(name) ? {} : { wrongDeploy: true as const };
    const { kind, bucket, own } = storageIn(config);
    if (d.bucket === undefined) return { kind: "do", usedBytes: 0, ...(bucket === undefined ? {} : { own: true }), ...wrong };
    return { kind: kind === "do" ? "r2" : kind, usedBytes: 0, ...(own ? { own: true } : {}), ...wrong };
  }

  private workerFor(url: string) {
    for (const [name, w] of [this.cf.workers, ...this.cf.elsewhere.values()].flatMap((workers) => [...workers])) {
      if ((w.config.vars as Record<string, string>).LUNAFOLD_ORIGIN === url) return { name, w };
    }
    return null;
  }

  client(url: string): RouterClient {
    const routerErr = (status: number, code: string, details?: Record<string, unknown>) =>
      new ApiError("router", status, code, `router: ${code}`, status >= 500, undefined, details);
    const dep = () => {
      const found = this.workerFor(url);
      if (found === null) throw new ApiError("router", 0, null, "fetch failed", true);
      return found;
    };
    const admin = (token: string) => {
      const { name } = dep();
      const d = this.deployments.get(name);
      if (d === undefined || !d.admins.has(token)) throw routerErr(401, "unauthorized");
      return d;
    };
    const view = (e: FakeDevice): Device => ({
      deviceId: e.deviceId, kind: e.kind, name: e.name, primary: e.primary, createdAt: 0, lastSeenAt: null,
      presence: e.kind === "laptop" && (e.primary || e.joined === true) && this.laptopOnline() ? "online" : "offline", appVersion: e.appVersion ?? null, os: null, arch: null, agents: [], claudeCodeVersion: null, revokedAt: e.revoked ? this.now() : null,
      ...(e.addedVia && { addedVia: e.addedVia }),
    });
    const bundleVersion = () => /\/\/ router (\S+)/.exec(dep().w.bundle ?? "")?.[1] ?? "0.0.0-dev";
    const newToken = (kind: string) => `lfd_${kind}${++this.seq}`;
    const device = (d: FakeDeployment, kind: "laptop" | "machine", name: string) => {
      const n = ++this.seq;
      const entry: FakeDevice = { deviceId: `dev_${ulid(n)}`, kind, name, primary: kind === "laptop", token: newToken(kind), revoked: false };
      d.devices.push(entry);
      return { device: view(entry), token: entry.token as string };
    };
    const code = (d: FakeDeployment, its: { name: string; deviceId?: string }) => {
      const made = `lfe_${String(++this.seq).padStart(43, "0")}`;
      this.codes.set(made, its);
      d.enrollmentCodes.push(made);
      return made;
    };
    const space = (d: FakeDeployment): Space => ({
      spaceId: d.spaceId, name: d.spaceName, davName: d.spaceDavName, caseInsensitive: true, createdAt: 0, headSeq: 0, trackedFiles: 0, totalBytes: 0,
    });
    const rests = () => {
      if (this.now() >= this.usedUpUntil) return;
      throw new ApiError("router", 503, "platform_quota_exceeded", "Router: used up", true, this.usedUpUntil - this.now(), { quota: "doRequestsPerDay", resetAt: this.usedUpUntil });
    };
    const answers: RouterClient = {
      clock: async () => (dep(), this.now()),
      status: async (token) => {
        const { name, w } = dep();
        const d = this.deployments.get(name);
        if (d === undefined || !d.devices.some((x) => x.token === token && !x.revoked)) throw routerErr(401, "unauthorized");
        const newest = [...d.passkeys].sort((a, b) => b.createdAt - a.createdAt)[0];
        const machine = this.machineView();
        // Only what setup reads.
        return {
          deploymentId: d.deploymentId, routerVersion: this.reportedVersion ?? bundleVersion(), devices: d.devices.map(view), spaces: [space(d)],
          machine, machines: machine.deviceId === null ? [] : [machine, ...this.others(d, machine)], ...(this.tellsPasskeys ? { passkeys: { newest: newest === undefined ? null : { name: newest.name, createdAt: newest.createdAt } } } : {}),
          ...(this.tellsStorage ? { storage: this.storage(name, d, w.config) } : {}),
        } as never;
      },
      renameSpace: async (token, spaceId, name) => {
        const d = admin(token);
        if (d.spaceId !== spaceId) throw routerErr(404, "not_found");
        d.spaceName = name;
        return space(d);
      },
      call: async (method, path, token, body) => this.onCall({ url, method, path, token, body }),
      health: async () => {
        if (this.workerFor(url) === null) return false;
        rests();
        if (this.unhealthyChecks > 0) {
          this.unhealthyChecks--;
          return false;
        }
        return true;
      },
      version: async (token) => {
        admin(token);
        return this.reportedVersion !== undefined ? this.reportedVersion : bundleVersion();
      },
      bootstrap: async (token, req) => {
        this.bootstrapCalls++;
        if (this.bootstrapNetworkFailures > 0) {
          this.bootstrapNetworkFailures--;
          throw new ApiError("router", 0, null, "fetch failed", true);
        }
        const { name, w } = dep();
        const hash = w.secrets.LUNAFOLD_BOOTSTRAP_SHA256;
        if (hash === undefined || !/^[0-9a-f]{64}$/.test(hash)) throw routerErr(403, "bootstrap_disabled");
        let d = this.deployments.get(name);
        if (this.staleBootstrapAnswers > 0) {
          this.staleBootstrapAnswers--;
          throw routerErr(401, "code_invalid");
        }
        if (sha(token) !== hash) throw routerErr(401, "code_invalid");
        if (req.recover) {
          if (d === undefined) throw routerErr(409, "invalid_state", { state: "not_bootstrapped" });
          if (d.usedHashes.has(hash)) throw routerErr(401, "code_invalid");
          if (req.passkeys === "none" && d.list !== undefined) throw routerErr(409, "invalid_state", { state: "listed" });
          if (req.passkeys === "none" && d.passkeys.length > 0) throw routerErr(409, "invalid_state", { state: "passkey_exists" });
        } else if (d !== undefined) {
          throw routerErr(409, "already_bootstrapped");
        }
        if (d === undefined) {
          d = {
            deploymentId: `dep_${ulid(++this.seq)}`, usedHashes: new Set(), admins: new Set(), devices: [], passkeys: [],
            setupCodes: [], enrollmentCodes: [], spaceId: `spc_${ulid(++this.seq)}`, spaceName: req.space?.name ?? "",
            spaceDavName: req.space?.name ?? "", bootstraps: [],
          };
          const { bucket } = storageIn(w.config);
          if (bucket !== undefined) d.bucket = bucket;
          this.deployments.set(name, d);
        } else {
          // auth.md §6: every credential goes; devices stay, without tokens; the primary laptop is re-tokened below.
          for (const dv of d.devices) dv.token = null;
          d.admins.clear();
          for (const c of d.setupCodes) c.used = true;
          if (req.passkeys === "delete") d.passkeys = [];
        }
        d.usedHashes.add(hash);
        d.bootstraps.push(req);
        const adminToken = `lfa_${++this.seq}`;
        d.admins.add(adminToken);
        const primary = req.recover ? d.devices.find((x) => x.kind === "laptop" && x.primary && !x.revoked) : undefined;
        let laptop: { device: Device; token: string };
        if (primary !== undefined) {
          primary.token = newToken("laptop");
          laptop = { device: view(primary), token: primary.token };
        } else {
          laptop = device(d, "laptop", req.laptop.name);
        }
        let machine: BootstrapResponse["machine"] = null;
        if (!req.recover && req.machine?.provider === "fly") machine = device(d, "machine", req.machine.name);
        if (!req.recover && req.machine?.provider === "own") {
          const c = code(d, { name: req.machine.name });
          machine = { enrollmentCode: c, expiresAt: this.now() + 3600_000 };
        }
        if (this.lostAnswers > 0) {
          this.lostAnswers--;
          throw new ApiError("router", 0, null, "fetch failed", true);
        }
        return {
          deploymentId: d.deploymentId, laptop, admin: { token: adminToken }, machine,
          space: space(d),
        };
      },
      createSetupCode: async (token) => {
        const d = admin(token);
        if (d.passkeys.length > 0) throw routerErr(403, "forbidden");
        const code = `lfs_${++this.seq}`;
        const expiresAt = this.now() + 600_000;
        d.setupCodes.push({ code, expiresAt, used: false });
        this.onSetupCode(d, code);
        return { code, url: `${url}/setup#code=${code}`, expiresAt };
      },
      listPasskeys: async (token) => [...admin(token).passkeys],
      listDevices: async (token) => admin(token).devices.map(view),
      createDevice: async (token, req) => {
        const d = admin(token);
        if (req.kind === "machine" && d.devices.some((x) => x.kind === "machine" && !x.revoked)) throw routerErr(409, "already_exists");
        return device(d, req.kind, req.name);
      },
      rotateDeviceToken: async (token, deviceId) => {
        const d = admin(token);
        const dev = d.devices.find((x) => x.deviceId === deviceId && !x.revoked);
        if (dev === undefined) throw routerErr(404, "not_found");
        if (dev.kind !== "machine") throw routerErr(403, "forbidden");
        dev.token = newToken("machine");
        return dev.token;
      },
      createEnrollmentCode: async (token, req) => {
        const { name = "", deviceId } = req as { name?: string; deviceId?: string };
        const d = admin(token);
        if (this.noCodes) throw routerErr(403, "forbidden", { reason: "list" });
        const servers = serversOf(d);
        const its = deviceId === undefined && servers.length === 1 ? servers[0]?.deviceId : deviceId;
        const reason = its !== undefined && !servers.some((s) => s.deviceId === its) ? "unknown" : its === undefined && servers.length > 0 ? "required" : null;
        if (reason !== null) throw routerErr(422, "invalid_request", { field: "deviceId", reason });
        const whose = its === undefined ? {} : { deviceId: its };
        return { code: code(d, { name, ...whose }), expiresAt: this.now() + 3600_000, ...whose };
      },
      stopMachine: async (token) => {
        admin(token);
        if (this.stopMachineError !== null) throw this.stopMachineError;
        this.machineStops++;
        this.onMachineStop();
      },
    };
    const orRests = (answer: (...args: never[]) => Promise<unknown>) => async (...args: never[]) => (rests(), answer(...args));
    // `health` says no first where there is no hub at all.
    return Object.fromEntries(Object.entries(answers).map(([name, answer]) => [name, name === "health" ? answer : orRests(answer as never)])) as unknown as RouterClient;
  }

  /** install.sh ended well at the address `at`: its code goes to the hub, and an update without one changes the version there. */
  ran(at: string, version: string, code?: string): void {
    if (code !== undefined && this.codes.has(code)) this.brought.push({ code, at, version });
    else for (const d of this.deployments.values()) for (const s of serversOf(d)) if (s.at === at) s.appVersion = version;
  }

  /** Each server whose program came with a code: the one that the code names, else a new one. */
  private enroll(d: FakeDeployment): void {
    if (this.ownMachineState === "not_configured") return;
    for (const { code, at, version } of this.brought.splice(0)) {
      const its = this.codes.get(code);
      this.codes.delete(code);
      if (its === undefined || !d.enrollmentCodes.includes(code)) continue;
      const token = `lfd_machine${++this.seq}`;
      const there = serversOf(d).find((s) => s.deviceId === its.deviceId);
      if (there !== undefined) Object.assign(there, { token, at, appVersion: version });
      if (its.deviceId !== undefined) continue;
      const deviceId = d.devices.some((s) => s.deviceId === "dev_ownmachine") ? `dev_${ulid(++this.seq)}` : "dev_ownmachine";
      d.devices.push({ deviceId, kind: "machine", name: its.name, primary: false, token, revoked: false, at, appVersion: version });
    }
  }

  /** The hub's first server (files-api.md §13). */
  machineView(): MachineStatus {
    this.machineReads++;
    const power = this.ownPower.length > 1 ? this.ownPower.shift() : this.ownPower[0];
    const hub = [...this.deployments.values()].at(-1);
    if (hub !== undefined) this.enroll(hub);
    const server = hub === undefined ? undefined : serversOf(hub)[0];
    return {
      ...(power && { power: { state: power, since: 1, can: { start: false, stop: false, restart: false }, by: [], provider: "home", key: "none" } }),
      provider: "own", state: this.stateOf(server), size: null, region: null, deviceId: server?.deviceId ?? null,
      image: null, claudeCodeVersion: null, startedAt: null, lastError: null, retry: null, alwaysOn: true,
    };
  }
  /** One whose key a recovery ended does not come in. */
  private stateOf(server?: FakeDevice): MachineStatus["state"] {
    return server?.token === null ? "offline" : (this.states.get(server?.deviceId ?? "") ?? this.ownMachineState);
  }
  private others(d: FakeDeployment, { power: _, ...first }: MachineStatus): MachineStatus[] {
    return serversOf(d).slice(1).map((s) => ({ ...first, deviceId: s.deviceId, state: s.token === null ? "offline" : (this.states.get(s.deviceId) ?? "ready") }));
  }

  /** The device token the deployment considers valid for `kind`, or null. */
  liveToken(name: string, kind: "laptop" | "machine"): string | null {
    const d = this.deployments.get(name);
    const dev = d?.devices.filter((x) => x.kind === kind && !x.revoked && x.token !== null).at(-1);
    return dev?.token ?? null;
  }
}
