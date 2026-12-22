// Every external effect of setup goes through one of these interfaces. Real implementations live next to this file,
// dry-run ones in dry-run.ts, fakes in test/helpers/.
import type {
  BootstrapRequest,
  BootstrapResponse,
  CreateAppPasswordRequest,
  CreateAppPasswordResponse,
  CreateDeviceRequest,
  CreateEnrollmentCodeRequest,
  Device,
  DeviceTokenResponse,
  EnrollmentCodeResponse,
  MachineProvider,
  MachineProviderSetup,
  MachineStatus,
  Passkey,
  Plan,
  SetupCodeResponse,
  WebSession,
} from "../contract.ts";

// ---- processes and files --------------------------------------------------------------------------------------

export interface ExecOptions {
  /** The complete environment of the child (never merged with process.env implicitly). */
  env?: Record<string, string>;
  /** Written to the child's stdin, then stdin is closed. Secrets travel only this way, never in argv. */
  stdin?: string;
  cwd?: string;
  /** Connect the child to the terminal (interactive tools); stdout/stderr are then not captured. */
  inherit?: boolean;
  timeoutMs?: number;
  /** Gets the child's output as it arrives, each piece with the stream it came from; it is captured as well. */
  onOutput?: (text: string, stream: "stdout" | "stderr") => void;
}
export interface ExecResult {
  code: number;
  stdout: string;
  stderr: string;
  /** The child ran past `timeoutMs` and was stopped. */
  timedOut?: boolean;
}
export interface Exec {
  run(cmd: string, args: readonly string[], opts?: ExecOptions): Promise<ExecResult>;
  /** Absolute path of `cmd` on PATH, or null. */
  which(cmd: string): Promise<string | null>;
}

export interface FileStat {
  isFile: boolean;
  isDirectory: boolean;
  mode: number;
  size: number;
}
export interface Fs {
  /** null when the file does not exist. */
  readText(path: string): Promise<string | null>;
  readBytes(path: string): Promise<Uint8Array | null>;
  /** Temp file in the same directory + rename; the file gets `mode`. */
  writeFileAtomic(path: string, data: string | Uint8Array, mode: number): Promise<void>;
  /** Creates the file only if it does not exist (O_EXCL); false when it exists. */
  createExclusive(path: string, data: string, mode: number): Promise<boolean>;
  /** mkdir -p, then chmod `mode` on the last directory. */
  mkdir(path: string, mode: number): Promise<void>;
  /** rm -rf; no error when missing. */
  remove(path: string): Promise<void>;
  /** Follows symlinks; null when missing. */
  stat(path: string): Promise<FileStat | null>;
  /**
   * Writes the file itself, through a symlink, so it keeps its owner, mode and hard links; a file this user may not
   * write fails (EACCES). A missing file is created with `mode`.
   */
  writeInPlace(path: string, data: string | Uint8Array, mode: number): Promise<void>;
  readdir(path: string): Promise<string[]>;
  /** A fresh directory `<prefix>XXXXXX`, mode 0700. */
  mkdtemp(prefix: string): Promise<string>;
  copyDir(src: string, dst: string): Promise<void>;
  /** rename(2): atomic; fails when `to` is a directory that is not empty. */
  rename(from: string, to: string): Promise<void>;
  /** fsync(2) of a directory: the renames into and out of it are on disk. */
  syncDir(path: string): Promise<void>;
  /**
   * fsync(2) of every regular file and every folder of the tree at `path`, each folder after what it holds and `path`
   * last: what was written in it is on disk before it is renamed. Symlinks are not followed.
   */
  syncTree(path: string): Promise<void>;
}

// ---- Cloudflare ---------------------------------------------------------------------------------------------------

export interface CloudflareAccount {
  id: string;
  name: string;
}
export interface WranglerWhoami {
  loggedIn: boolean;
  email: string | null;
  accounts: CloudflareAccount[];
  /** This call made wrangler move an existing plaintext login into its keyring store and delete the plaintext file. */
  migratedPlaintextLogin?: boolean;
}
export interface WranglerDeployArgs {
  /** Directory holding wrangler.json, worker.js and web/. */
  dir: string;
  configPath: string;
  /** JSON secrets file, or null to keep the Worker's current secrets. */
  secretsFile: string | null;
  /** The Worker exists already: add `--durable-objects-code-update-mode immediate`. */
  upgrade: boolean;
  accountId: string;
}
export interface WranglerDeployResult {
  /** Hostnames and URLs wrangler reports (workers.dev URL, custom domains). */
  targets: string[];
  versionId: string | null;
}
/** The pinned wrangler CLI (config.md §4). One instance per credential mode. */
export interface Wrangler {
  whoami(): Promise<WranglerWhoami>;
  /** OAuth login; the credential goes to the OS keyring (`CLOUDFLARE_AUTH_USE_KEYRING`). */
  login(): Promise<void>;
  logout(): Promise<void>;
  /** The current credential as a bearer token for the Cloudflare API. */
  authToken(): Promise<string>;
  deploy(args: WranglerDeployArgs): Promise<WranglerDeployResult>;
  /** `wrangler secret bulk` with JSON on stdin; null deletes a secret. */
  putSecrets(args: { workerName: string; accountId: string; secrets: Record<string, string | null> }): Promise<void>;
}

export interface R2Bucket {
  name: string;
}
export interface Zone {
  id: string;
  name: string;
}
/** Cloudflare REST calls setup needs beyond wrangler (cloudflare.md §2, §5). */
export interface CloudflareApi {
  /** The account's workers.dev subdomain, or null when none is registered yet. */
  getWorkersSubdomain(accountId: string): Promise<string | null>;
  subdomainAvailable(accountId: string, name: string): Promise<boolean>;
  createWorkersSubdomain(accountId: string, name: string): Promise<void>;
  workerExists(accountId: string, name: string): Promise<boolean>;
  /** The bucket a deployed Worker uses (config.md §4: `BUCKET`, or `S3_BUCKET` in s3 mode); null: Cloudflare does not say. */
  workerBucket(accountId: string, name: string): Promise<string | null>;
  /** Creates the bucket; "exists" when the account already has a bucket of that name. */
  createBucket(accountId: string, name: string): Promise<"created" | "exists">;
  getBucket(accountId: string, name: string): Promise<R2Bucket | null>;
  listBuckets(accountId: string): Promise<R2Bucket[]>;
  /** The bucket's r2.dev public URL setting. */
  getManagedDomain(accountId: string, bucket: string): Promise<{ enabled: boolean; domain: string | null }>;
  setManagedDomain(accountId: string, bucket: string, enabled: boolean): Promise<void>;
  listBucketCustomDomains(accountId: string, bucket: string): Promise<string[]>;
  /** The zone that holds `host` (longest matching suffix) in this account, or null. */
  findZone(accountId: string, host: string): Promise<Zone | null>;
  getAlwaysUseHttps(zoneId: string): Promise<boolean>;
  setAlwaysUseHttps(zoneId: string): Promise<void>;
}

// ---- Fly ----------------------------------------------------------------------------------------------------------

/**
 * providers/ `FlyProvider` (`createFlyProvider`), the only Fly Machines API client (machine.md §2, §3.3): every Fly
 * call of setup goes through these members. Errors are `ProviderError` with the codes of machine.md §3.4.
 */
export type SetupFly = MachineProvider & MachineProviderSetup;
export interface FlyProviderConfig {
  /** The org token of this run (memory only, machine.md §3.1). */
  token: string;
  plan: Plan;
  app?: string;
  machineId?: string;
}

/**
 * What `fly auth whoami` says: it exits 0, flyctl has no login on this Mac ("No access token"), or it fails for another
 * reason (the network, Fly's API, the time limit).
 */
export type FlyLogin = "signed-in" | "signed-out" | "unknown";

/**
 * flyctl, used only for the org token of a run (machine.md §3.3, DECISIONS.md D-130): setup installs it with Homebrew,
 * signs in with it in the browser and mints the token with it, then offers to sign out.
 */
export interface FlyCtl {
  available(): Promise<boolean>;
  /**
   * `fly auth whoami`: "signed-in" by its exit code alone (its output names the account's email). The output of a
   * failed one is only matched for flyctl's "No access token", never shown; another failure is tried once more, unless
   * it hit the time limit.
   */
  loginState(): Promise<FlyLogin>;
  /**
   * `fly auth login`: flyctl opens the browser. Each address it prints goes to `onUrl` once, for a browser that does
   * not open; the rest of its output (it names the account's email) is never shown. Stopped after `timeoutMs`.
   */
  login(timeoutMs: number, onUrl: (url: string) => void): Promise<void>;
  logout(): Promise<void>;
  /**
   * `fly tokens create org --org <slug> --name <name> --expiry <h>h --json`, stopped after `setupHttpTimeoutMs`; the
   * token stays in memory.
   */
  createOrgToken(org: string, name: string, expiryHours: number): Promise<string>;
  /** Homebrew's `brew`: on PATH, or in /opt/homebrew/bin or /usr/local/bin. */
  brewAvailable(): Promise<boolean>;
  /**
   * `brew install flyctl`, attached to the terminal so its progress shows. A flyctl that is then not on PATH runs from
   * Homebrew's bin folder for the rest of the run.
   */
  install(): Promise<void>;
}

// ---- router -------------------------------------------------------------------------------------------------------

/** The router's HTTP API as setup uses it (files-api.md §12, §13, §14.2, §15). */
export interface RouterClient {
  /** true when `GET /v1/health` answers 200 `{ok: true}`. */
  health(): Promise<boolean>;
  /** `GET /v1/health` with the admin token: the router's `version` (files-api.md §14.2), null when it reports none. */
  version(admin: string): Promise<string | null>;
  bootstrap(bootstrapToken: string, req: BootstrapRequest): Promise<BootstrapResponse>;
  createSetupCode(admin: string): Promise<SetupCodeResponse>;
  listPasskeys(admin: string): Promise<Passkey[]>;
  deletePasskey(admin: string, passkeyId: string, force: boolean): Promise<void>;
  listWebSessions(admin: string): Promise<WebSession[]>;
  createAppPassword(admin: string, req: CreateAppPasswordRequest): Promise<CreateAppPasswordResponse>;
  /** `GET /v1/devices`, revoked devices included. */
  listDevices(admin: string): Promise<Device[]>;
  createDevice(admin: string, req: CreateDeviceRequest): Promise<DeviceTokenResponse>;
  /** `POST /v1/devices/{id}/rotate-token` with the admin token (machine devices, auth.md §6): the new token. */
  rotateDeviceToken(admin: string, deviceId: string): Promise<string>;
  createEnrollmentCode(admin: string, req: CreateEnrollmentCodeRequest): Promise<EnrollmentCodeResponse>;
  /** `POST /v1/machine/stop` (drains first). */
  stopMachine(admin: string): Promise<void>;
  /** `GET /v1/machine` with the admin token: the machine as the router sees it (files-api.md §13). */
  machine(admin: string): Promise<MachineStatus>;
}

// ---- local tools --------------------------------------------------------------------------------------------------

/** The installed `lunafold` binary (A3's CLI). */
export interface LunafoldCli {
  /** `lunafold keychain set device-token`, token on stdin. */
  keychainSetDeviceToken(bin: string, token: string): Promise<void>;
  hooksInstall(bin: string): Promise<void>;
  hooksUninstall(bin: string): Promise<void>;
  /** `lunafold doctor`, attached to the terminal; true when it exits 0. */
  doctor(bin: string): Promise<boolean>;
  /**
   * `lunafold machine status --json`: the machine as the router sees it, read with this Mac's device token (a run with
   * no admin token, D-339); null when the command fails or prints something else.
   */
  machineStatus(bin: string): Promise<MachineStatus | null>;
  /**
   * `lunafold agent login claude --on <host>`, attached to the terminal: Claude's own sign-in on a server (agents.md
   * §3.10). `ifNeeded` (`--if-needed`): at once done when the server is signed in or uses an API key. true when it exits
   * 0; what Claude shows is never read.
   */
  agentLogin(bin: string, host: string, ifNeeded: boolean): Promise<boolean>;
}
export interface Launchd {
  isLoaded(label: string): Promise<boolean>;
  /** No error when the job is not loaded. */
  bootout(label: string): Promise<void>;
  bootstrap(plistPath: string): Promise<void>;
}
export interface Ssh {
  /**
   * `ssh <host> sh -s` with `script` on stdin and nothing of the owner's forwarded (his SSH agent, X11, ports, D-359);
   * the owner answers host-key and password prompts on the terminal.
   */
  runScript(host: string, script: string): Promise<ExecResult>;
}
export interface Gh {
  available(): Promise<boolean>;
  authenticated(): Promise<boolean>;
  /** `gh attestation verify <file> --repo <repo>`. */
  attestationVerify(file: string, repo: string): Promise<{ ok: boolean; output: string }>;
}
export interface ICloud {
  /**
   * true when macOS keeps `path` in iCloud Drive (NSURLIsUbiquitousItemKey, symlinks resolved): Desktop and Documents
   * and all in them too while iCloud syncs them. false when it does not, or when the check fails.
   */
  holds(path: string): Promise<boolean>;
}
/** The owner's npm, for the ACP adapter's lockfile install (agents.md §2.1). */
export interface Npm {
  /** Absolute path of `npm` on PATH, or null. */
  which(): Promise<string | null>;
  /** Runs npm with exactly `env` as its environment. */
  run(args: readonly string[], opts: { env: Record<string, string>; cwd: string; timeoutMs: number }): Promise<ExecResult>;
}
export interface GoBuilder {
  /** Builds `./cmd/lunafold` in `<repoRoot>/app` into `out` (dev mode). */
  buildLaptopBinary(repoRoot: string, out: string): Promise<void>;
}
export interface Downloader {
  /** GET with redirects; fails above `maxBytes`. */
  download(url: string, maxBytes: number): Promise<Uint8Array>;
}

// ---- the owner ----------------------------------------------------------------------------------------------------

export interface Choice<T extends string> {
  value: T;
  label: string;
}
export interface TextOptions {
  default?: string;
  /** Returns an error message, or null when the answer is acceptable. */
  validate?: (answer: string) => string | null;
}
export interface Prompter {
  /** Someone answers at a terminal (stdin is a TTY): setup may open the browser or install software for them. */
  readonly interactive: boolean;
  text(question: string, opts?: TextOptions): Promise<string>;
  /** Not echoed. */
  secret(question: string, opts?: Pick<TextOptions, "validate">): Promise<string>;
  confirm(question: string, defaultAnswer: boolean): Promise<boolean>;
  select<T extends string>(question: string, choices: readonly Choice<T>[], defaultValue?: T): Promise<T>;
  /** "Press Enter to continue". */
  pause(message: string): Promise<void>;
}
export interface Browser {
  open(url: string): Promise<void>;
}
export interface Output {
  step(title: string): void;
  info(message: string): void;
  warn(message: string): void;
  success(message: string): void;
  /** Printed verbatim (QR codes, scripts to copy). */
  block(text: string): void;
}

// ---- environment --------------------------------------------------------------------------------------------------

export interface Clock {
  now(): number;
  sleep(ms: number): Promise<void>;
}
export interface Random {
  bytes(n: number): Uint8Array;
}
export interface SystemInfo {
  home: string;
  tmpdir: string;
  uid: number;
  platform: string;
  /** os.release(): on a Mac the Darwin version, 22 for macOS 13. */
  osRelease: string;
  /** `arm64` or `amd64` (Go naming). */
  arch: string;
  hostname: string;
  cwd: string;
  env: Readonly<Record<string, string | undefined>>;
  pid: number;
  processAlive(pid: number): boolean;
}

export interface Io {
  fs: Fs;
  wrangler: (opts: { apiToken: string | null; accountId: string | null }) => Wrangler;
  cloudflare: (token: string) => CloudflareApi;
  fly: (config: FlyProviderConfig) => SetupFly;
  flyctl: FlyCtl;
  router: (routerUrl: string) => RouterClient;
  lunafold: LunafoldCli;
  launchd: Launchd;
  ssh: Ssh;
  gh: Gh;
  icloud: ICloud;
  npm: Npm;
  go: GoBuilder;
  downloader: Downloader;
  prompt: Prompter;
  browser: Browser;
  out: Output;
  clock: Clock;
  random: Random;
  sys: SystemInfo;
}
