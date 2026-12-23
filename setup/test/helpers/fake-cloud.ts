// Fakes of Cloudflare (wrangler + REST) and of the router the deployed Worker runs.
import { createHash } from "node:crypto";
import type { BootstrapRequest, BootstrapResponse, Device, MachineStatus, Passkey, WebSession } from "../../src/contract.ts";
import { ApiError, SetupError } from "../../src/errors.ts";
import type { CloudflareApi, RouterClient, Wrangler } from "../../src/io/types.ts";
import type { FakeFs } from "./fake-fs.ts";

export const ACCOUNT_ID = "a".repeat(32);
/** A ULID-shaped id body (README §4): 26 Crockford base32 characters. */
const ulid = (n: number) => `01j${String(n).padStart(23, "0")}`;
const sha = (s: string) => createHash("sha256").update(s).digest("hex");
const cfError = (status: number, code: string, msg = "error") => new ApiError("cloudflare", status, code, msg, false);

export interface FakeWorker {
  config: Record<string, unknown>;
  secrets: Record<string, string>;
  deploys: number;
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
  loggedIn = false;
  loginWorks = true;
  logins = 0;
  logouts = 0;
  accounts = [{ id: ACCOUNT_ID, name: "Owner's Account" }];
  subdomain: string | null = "owner";
  takenSubdomains = new Set<string>();
  workers = new Map<string, FakeWorker>();
  buckets = new Map<string, { managed: boolean; customDomains: string[] }>();
  /** false: Cloudflare does not say which bucket a Worker uses. */
  tellsBucket = true;
  notEntitled = 0;
  zones = new Map<string, { name: string; alwaysHttps: boolean }>();
  httpsWriteDenied = false;
  httpsReadDenied = false;
  failDeploys = 0;
  deployCalls: { configPath: string; secretsFile: string | null; upgrade: boolean; config: Record<string, unknown> }[] = [];
  secretsFiles: SecretsFileSeen[] = [];
  putSecretsCalls: Record<string, string | null>[] = [];
  wranglerInits: { apiToken: string | null; accountId: string | null }[] = [];

  /** `fs`: the files of the Mac that runs wrangler; a test of a second Mac on the account sets that one's. */
  constructor(public fs: FakeFs) {}

  wrangler(opts: { apiToken: string | null; accountId: string | null }): Wrangler {
    this.wranglerInits.push(opts);
    return {
      whoami: async () =>
        this.loggedIn || opts.apiToken !== null
          ? { loggedIn: true, email: "owner@example.com", accounts: this.accounts }
          : { loggedIn: false, email: null, accounts: [] },
      login: async () => {
        this.logins++;
        if (this.loginWorks) this.loggedIn = true;
      },
      logout: async () => {
        this.logouts++;
        this.loggedIn = false;
      },
      authToken: async () => "cf-oauth-token",
      deploy: async (a) => {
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
        if (this.failDeploys > 0) {
          this.failDeploys--;
          throw new SetupError("wrangler_failed", "wrangler deploy failed (exit 1).");
        }
        const name = String(config.name);
        const existing = this.workers.get(name);
        const required = ((config.secrets as { required?: string[] } | undefined)?.required ?? []) as string[];
        const have = { ...(existing?.secrets ?? {}), ...secrets };
        const missing = required.filter((r) => !(r in have));
        if (missing.length > 0) throw new SetupError("wrangler_failed", `required secrets missing: ${missing.join(",")}`);
        this.workers.set(name, { config, secrets: have, deploys: (existing?.deploys ?? 0) + 1, bundle: this.fs.text(`${a.dir}/worker.js`) ?? "" });
        const targets: string[] = [];
        if (config.workers_dev === true && this.subdomain !== null) targets.push(`https://${name}.${this.subdomain}.workers.dev`);
        return { targets, versionId: `v${this.deployCalls.length}` };
      },
      putSecrets: async (a) => {
        this.putSecretsCalls.push(a.secrets);
        const w = this.workers.get(a.workerName);
        if (w === undefined) throw new SetupError("wrangler_failed", "worker not found");
        for (const [k, v] of Object.entries(a.secrets)) {
          if (v === null) delete w.secrets[k];
          else w.secrets[k] = v;
        }
      },
    };
  }

  api(token: string): CloudflareApi {
    if (token === "") throw new Error("empty token");
    const bucket = (n: string) => {
      const b = this.buckets.get(n);
      if (b === undefined) throw cfError(404, "10006", "bucket not found");
      return b;
    };
    return {
      getWorkersSubdomain: async () => this.subdomain,
      subdomainAvailable: async (_a, n) => !this.takenSubdomains.has(n),
      createWorkersSubdomain: async (_a, n) => {
        this.subdomain = n;
      },
      workerExists: async (_a, n) => this.workers.has(n),
      workerBucket: async (_a, n) => {
        const c = this.workers.get(n)?.config as { r2_buckets?: { bucket_name: string }[]; vars?: Record<string, string> } | undefined;
        return this.tellsBucket ? (c?.r2_buckets?.[0]?.bucket_name ?? c?.vars?.S3_BUCKET ?? null) : null;
      },
      createBucket: async (_a, n) => {
        if (this.notEntitled > 0) {
          this.notEntitled--;
          throw cfError(403, "10042", "Please enable R2 through the Cloudflare Dashboard.");
        }
        if (this.buckets.has(n)) return "exists";
        this.buckets.set(n, { managed: false, customDomains: [] });
        return "created";
      },
      getBucket: async (_a, n) => (this.buckets.has(n) ? { name: n } : null),
      listBuckets: async () => [...this.buckets.keys()].sort().map((name) => ({ name })),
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
  }
}

export interface FakeDevice {
  deviceId: string;
  kind: "laptop" | "machine";
  name: string;
  primary: boolean;
  /** null after a recovery until the device is re-tokened (auth.md §6). */
  token: string | null;
  revoked: boolean;
}

export interface FakeDeployment {
  deploymentId: string;
  usedHashes: Set<string>;
  admins: Set<string>;
  /** Admin tokens a recovery minted: they may also delete passkeys (auth.md §4.2, §6). */
  recoveryAdmins: Set<string>;
  devices: FakeDevice[];
  passkeys: Passkey[];
  webSessions: WebSession[];
  appPasswords: { name: string }[];
  setupCodes: { code: string; expiresAt: number; used: boolean }[];
  enrollmentCodes: string[];
  spaceId: string;
  spaceName: string;
  bootstraps: BootstrapRequest[];
}

/** The router as the deployed Worker would behave, keyed by the Worker's LUNAFOLD_ORIGIN. */
export class FakeRouter {
  deployments = new Map<string, FakeDeployment>();
  unhealthyChecks = 0;
  bootstrapNetworkFailures = 0;
  /** Answers given by a Worker version that still holds the previous bootstrap secret. */
  staleBootstrapAnswers = 0;
  bootstrapCalls = 0;
  /** false: a router without the recovery-token rule, where no admin token deletes passkeys. */
  adminMayDeletePasskeys = true;
  /** Overrides the version `GET /v1/health` reports with a credential (default: the deployed bundle's). */
  reportedVersion: string | null | undefined = undefined;
  machineStops = 0;
  /** The own machine's state in `GET /v1/machine`: an installed machine comes online unless a test says otherwise. */
  ownMachineState: MachineStatus["state"] = "ready";
  /** `GET /v1/machine` calls, with the admin token or through `lunafold machine status --json`. */
  machineReads = 0;
  /** `POST /v1/machine/stop` answers with this error instead of draining (e.g. `409 machine_busy`). */
  stopMachineError: ApiError | null = null;
  /** What the router's drain does to the machine (the world stops the Fly machine). */
  onMachineStop: () => void = () => undefined;
  /** Called when a setup code is minted: by default the owner registers a passkey from "Safari on iPhone". */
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
    d.webSessions.push({ webSessionId: `wss_${ulid(this.seq)}`, createdAt: this.now(), lastUsedAt: this.now(), expiresAt: this.now() + 1e9, passkeyId: id, userAgent, current: false });
    return p;
  }

  private workerFor(url: string) {
    for (const [name, w] of this.cf.workers) {
      if ((w.config.vars as Record<string, string>).LUNAFOLD_ORIGIN === url) return { name, w };
    }
    return null;
  }

  client(url: string): RouterClient {
    const routerErr = (status: number, code: string) => new ApiError("router", status, code, `router: ${code}`, status >= 500);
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
      presence: "offline", appVersion: null, os: null, arch: null, agents: [], claudeCodeVersion: null, revokedAt: e.revoked ? this.now() : null,
    });
    const newToken = (kind: string) => `lfd_${kind}${++this.seq}`;
    const device = (d: FakeDeployment, kind: "laptop" | "machine", name: string) => {
      const n = ++this.seq;
      const entry: FakeDevice = { deviceId: `dev_${ulid(n)}`, kind, name, primary: kind === "laptop", token: newToken(kind), revoked: false };
      d.devices.push(entry);
      return { device: view(entry), token: entry.token as string };
    };
    const code = () => `lfe_${String(++this.seq).padStart(43, "0")}`;
    return {
      health: async () => {
        if (this.workerFor(url) === null) return false;
        if (this.unhealthyChecks > 0) {
          this.unhealthyChecks--;
          return false;
        }
        return true;
      },
      version: async (token) => {
        const { w } = dep();
        admin(token);
        if (this.reportedVersion !== undefined) return this.reportedVersion;
        return /\/\/ router (\S+)/.exec(w.bundle ?? "")?.[1] ?? "0.0.0-dev";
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
          if (d === undefined) throw routerErr(409, "invalid_state");
          if (d.usedHashes.has(hash)) throw routerErr(401, "code_invalid");
        } else if (d !== undefined) {
          throw routerErr(409, "already_bootstrapped");
        }
        if (d === undefined) {
          d = {
            deploymentId: `dep_${ulid(++this.seq)}`, usedHashes: new Set(), admins: new Set(), recoveryAdmins: new Set(), devices: [], passkeys: [],
            webSessions: [], appPasswords: [], setupCodes: [], enrollmentCodes: [], spaceId: `spc_${ulid(++this.seq)}`, spaceName: req.space?.name ?? "",
            bootstraps: [],
          };
          this.deployments.set(name, d);
        } else {
          // auth.md §6: every credential goes; devices stay, without tokens; the primary laptop is re-tokened below.
          for (const dv of d.devices) dv.token = null;
          d.admins.clear();
          d.recoveryAdmins.clear();
          d.webSessions = [];
          d.appPasswords = [];
          for (const c of d.setupCodes) c.used = true;
        }
        d.usedHashes.add(hash);
        d.bootstraps.push(req);
        const adminToken = `lfa_${++this.seq}`;
        d.admins.add(adminToken);
        if (req.recover) d.recoveryAdmins.add(adminToken);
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
          const c = code();
          d.enrollmentCodes.push(c);
          machine = { enrollmentCode: c, expiresAt: this.now() + 3600_000 };
        }
        return {
          deploymentId: d.deploymentId, laptop, admin: { token: adminToken }, machine,
          space: { spaceId: d.spaceId, name: d.spaceName, davName: d.spaceName, caseInsensitive: true, createdAt: 0, headSeq: 0, trackedFiles: 0, totalBytes: 0 },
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
      deletePasskey: async (token, id, force) => {
        const d = admin(token);
        // Only the admin token a recovery minted deletes passkeys (router routes-auth.ts deletePasskey).
        if (!this.adminMayDeletePasskeys || !d.recoveryAdmins.has(token)) throw routerErr(403, "forbidden");
        if (!d.passkeys.some((p) => p.passkeyId === id)) throw routerErr(404, "not_found");
        if (d.passkeys.length === 1 && !force) throw routerErr(409, "invalid_state");
        d.passkeys = d.passkeys.filter((p) => p.passkeyId !== id);
      },
      listWebSessions: async (token) => [...admin(token).webSessions],
      createAppPassword: async (token, req) => {
        const d = admin(token);
        d.appPasswords.push({ name: req.name });
        return {
          appPassword: { appPasswordId: `apw_${ulid(++this.seq)}`, name: req.name, hint: "wxyz", spaces: req.spaces, readOnly: false, createdAt: this.now(), lastUsedAt: null },
          password: `lfp-secret${this.seq}wxyz`,
        };
      },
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
      createEnrollmentCode: async (token) => {
        const d = admin(token);
        const c = code();
        d.enrollmentCodes.push(c);
        return { code: c, expiresAt: this.now() + 3600_000 };
      },
      stopMachine: async (token) => {
        admin(token);
        if (this.stopMachineError !== null) throw this.stopMachineError;
        this.machineStops++;
        this.onMachineStop();
      },
      machine: async (token) => {
        admin(token);
        return this.machineView();
      },
    };
  }

  /** GET /v1/machine of an own machine (files-api.md §13). */
  machineView(): MachineStatus {
    this.machineReads++;
    return {
      provider: "own", state: this.ownMachineState, size: null, region: null, deviceId: this.ownMachineState === "not_configured" ? null : "dev_ownmachine",
      image: null, claudeCodeVersion: null, startedAt: null, lastError: null, retry: null, alwaysOn: true,
    };
  }

  /** The device token the deployment considers valid for `kind`, or null. */
  liveToken(name: string, kind: "laptop" | "machine"): string | null {
    const d = this.deployments.get(name);
    const dev = d?.devices.filter((x) => x.kind === kind && !x.revoked && x.token !== null).at(-1);
    return dev?.token ?? null;
  }
}
