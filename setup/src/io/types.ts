// Every external effect of setup goes through one of these interfaces. Real implementations live next to this file,
// dry-run ones in dry-run.ts, fakes in test/helpers/.
import type {
  BootstrapRequest,
  BootstrapResponse,
  CreateDeviceRequest,
  CreateEnrollmentCodeRequest,
  DeploymentStatus,
  Device,
  DeviceTokenResponse,
  EnrollmentCodeResponse,
  FirstLook,
  FolderProjects,
  FolderSize,
  MachineProvider,
  MachineProviderSetup,
  MachineStatus,
  Passkey,
  Plan,
  RoomCheck,
  SetupCodeResponse,
  Space,
  StorageKind,
} from "../contract.ts";
import type { DataServer, LineLeft } from "../lib/data-key.ts";

// ---- processes and files --------------------------------------------------------------------------------------

export interface ExecOptions {
  /** The complete environment of the child (never merged with process.env implicitly). */
  env?: Record<string, string>;
  /** Written to the child's stdin, then stdin is closed. Secrets travel only this way, never in argv. */
  stdin?: string;
  cwd?: string;
  /**
   * Hands the terminal to the child (an agent's own sign-in, ssh): it gets it in its normal state, and setup's keys are
   * back when it ends (`Keys.lend`). stdout/stderr are then not captured.
   */
  inherit?: boolean;
  /** With `inherit`: its stdout is its answer to setup and is captured. The rest of the terminal stays its own. */
  answers?: true;
  timeoutMs?: number;
  /** Gets the child's output as it arrives, each piece with the stream it came from; it is captured as well. */
  onOutput?: (text: string, stream: "stdout" | "stderr") => void;
  /** Aborted: the child and all that it started are stopped, and `run` answers when they are gone. Not with `inherit`. */
  signal?: AbortSignal;
  /** It only looks and changes nothing: a dry run asks it too. */
  reads?: true;
  /**
   * A program that may go on without setup (xdg-open can be the browser itself): after this long `run` answers 0, and
   * nothing that ends setup's programs reaches it, neither then nor before. Its output is not read.
   */
  letGoAfterMs?: number;
  /**
   * The child's stdin stays open for as long as setup lives and closes with it, also when setup is killed: a program that
   * waits for that end is not left behind.
   */
  tied?: true;
}
export interface ExecResult {
  code: number;
  stdout: string;
  stderr: string;
  /** The child ran past `timeoutMs` and was stopped. */
  timedOut?: boolean;
  /** `signal` stopped the child. */
  stopped?: boolean;
}
export interface Exec {
  run(cmd: string, args: readonly string[], opts?: ExecOptions): Promise<ExecResult>;
  /** Absolute path of `cmd` on PATH, or null. */
  which(cmd: string): Promise<string | null>;
  /**
   * Ends every program that runs, but one that has the terminal, with all that it started, and waits until they are
   * gone. For the end of a run, from a signal too: after it only the exit work starts programs, any other call is not
   * answered. `now`: with SIGKILL, which is out when this returns, for a caller that does not wait.
   */
  stopAll(now?: boolean): Promise<void>;
}

export interface FileStat {
  isFile: boolean;
  isDirectory: boolean;
  mode: number;
  size: number;
  /** Which one it is: another that takes its place has another. */
  id: string;
}
/** What `path` itself is: a link is not followed. */
export interface LinkStat extends FileStat {
  isLink: boolean;
  uid: number;
}
export interface Fs {
  /** null when the file does not exist. */
  readText(path: string): Promise<string | null>;
  readBytes(path: string): Promise<Uint8Array | null>;
  /** Temp file in the same directory + rename; the file gets `mode`. */
  writeFileAtomic(path: string, data: string | Uint8Array, mode: number): Promise<void>;
  /** Creates the file, whole from its first moment, only if it does not exist; false when it does. */
  createExclusive(path: string, data: string, mode: number): Promise<boolean>;
  /** mkdir -p, then chmod `mode` on the last directory. Without a mode: as the person's own programs make one. */
  mkdir(path: string, mode?: number): Promise<void>;
  /** rm -rf; no error when missing. */
  remove(path: string): Promise<void>;
  /** rmdir(2): takes an empty folder away. Anything else stays, without an error. */
  removeEmpty(path: string): Promise<void>;
  /** Follows symlinks; null when missing. */
  stat(path: string): Promise<FileStat | null>;
  /** null when missing. */
  lstat(path: string): Promise<LinkStat | null>;
  /**
   * Writes the file itself, through a symlink, so it keeps its owner, mode and hard links; a file this user may not
   * write fails (EACCES). A missing file is created with `mode`.
   */
  writeInPlace(path: string, data: string | Uint8Array, mode: number): Promise<void>;
  readdir(path: string): Promise<string[]>;
  /** A fresh directory `<prefix>XXXXXX`, mode 0700. */
  mkdtemp(prefix: string): Promise<string>;
  copyDir(src: string, dst: string): Promise<void>;
  /** The disk that holds `path`, in bytes; `free`: what this user may still write. null: it does not say. */
  space(path: string): Promise<{ total: number; free: number } | null>;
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
  /** What this sign-in may do (`tokenPermissions`): the person can leave some out on Cloudflare's page. Absent for an API token. */
  permissions?: string[];
}
export interface SignInOptions {
  /** The permissions to ask for: `SIGN_IN_PERMISSIONS` (constants.ts). */
  permissions: readonly string[];
  /**
   * `browser`: Cloudflare's page answers to port 8976 on this computer, for 120 s. `device`: the link holds a code and
   * opens on any device, for 300 s (SSH, or no display). wrangler sets both times.
   */
  way: "browser" | "device";
  /** Gets the link once, as soon as there is one; `device`: the code that the page shows too. wrangler opens nothing itself. */
  onLink: (link: string, code: string | null) => void;
  /** Stops the sign-in at once. */
  signal: AbortSignal;
}
export type SignInEnd =
  | { end: "signed_in" | "timed_out" | "refused" | "port_in_use" | "stopped" }
  /** Anything else wrangler ended with; `why`: its last useful line, cleaned, or null. */
  | { end: "failed"; status: number; why: string | null };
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
/** How one wrangler runs: with an API token, or with the sign-in that lies in `home`, the folder of this run alone. */
export interface WranglerMode {
  apiToken: string | null;
  accountId: string | null;
  /** wrangler's HOME and XDG_CONFIG_HOME, never the person's own (config.md §4); null with an API token, and for `version`. */
  home: string | null;
}
/** The pinned wrangler CLI (config.md §4). Its output is never shown but for `--verbose`. One instance per mode. */
export interface Wrangler {
  /** What the tool says that it is; null when it is not there or does not start. It gets no sign-in. */
  version(): Promise<string | null>;
  whoami(): Promise<WranglerWhoami>;
  /** The sign-in in the browser. Every way it can end is an answer, not an error. */
  login(opts: SignInOptions): Promise<SignInEnd>;
  /** Ends the sign-in at Cloudflare; stopped after `setupSignOutTimeoutMs`. An error says only that it did not work. */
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
export interface AccountWorker {
  name: string;
  createdAt: number | null;
}
/** What a deployed Worker is set up with (config.md §4). A secret is there by its name alone. */
export interface WorkerSettings {
  /** Its plain variables. A hub is a Worker that has LUNAFOLD_ORIGIN, whatever its name. */
  vars: Record<string, string>;
  /** All the others: a bucket, a Durable Object, a secret. */
  bindings: { name: string; type: string; bucket?: string }[];
}
/** What the settings of a hub say about its storage (config.md §4); `bucket`: `BUCKET`, or `S3_BUCKET`; `own`: it has `BLOBS`. */
export interface WorkerStorage {
  kind: StorageKind;
  bucket: string | null;
  own: boolean;
}
/** Cloudflare REST calls setup needs beyond wrangler (cloudflare.md §2, §5). */
export interface CloudflareApi {
  /** Cloudflare answers this computer, whatever it says. An error where it does not. It needs no login. */
  reached(): Promise<void>;
  /** Every Worker of the account, all pages (`GET /accounts/{id}/workers/workers`). */
  listWorkers(accountId: string): Promise<AccountWorker[]>;
  /**
   * What the Worker that runs is set up with (`GET /accounts/{id}/workers/scripts/{name}/settings`); null when there is
   * no such Worker, or Cloudflare does not say. A credential that may not ask is an error.
   */
  workerSettings(accountId: string, name: string): Promise<WorkerSettings | null>;
  /** The account's workers.dev subdomain, or null when none is registered yet. */
  getWorkersSubdomain(accountId: string): Promise<string | null>;
  subdomainAvailable(accountId: string, name: string): Promise<boolean>;
  createWorkersSubdomain(accountId: string, name: string): Promise<void>;
  /** false too for a name with nothing in it, which an upload that was cut leaves: the next upload fills it. */
  workerExists(accountId: string, name: string): Promise<boolean>;
  /** Takes a Worker away, with all that it holds. */
  deleteWorker(accountId: string, name: string): Promise<void>;
  /** Where a deployed hub keeps its files; null: Cloudflare does not say. */
  workerStorage(accountId: string, name: string): Promise<WorkerStorage | null>;
  /** The first page of the account's buckets. An account without R2 answers with the error `CF.r2NotEntitled`. */
  listBuckets(accountId: string): Promise<R2Bucket[]>;
  /** Creates the bucket; "exists" when the account already has a bucket of that name. */
  createBucket(accountId: string, name: string): Promise<"created" | "exists">;
  getBucket(accountId: string, name: string): Promise<R2Bucket | null>;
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
  /** true when `GET /v1/health` answers 200 `{ok: true}`. Cloudflare's limit for the day is an error: it holds until the next one. */
  health(): Promise<boolean>;
  /** The router's own time in ms: the `Date` of that answer. An `ApiError` where no router answers. */
  clock(): Promise<number>;
  /** `GET /v1/health` with the admin token: the router's `version` (files-api.md §14.2), null when it reports none. */
  version(admin: string): Promise<string | null>;
  bootstrap(bootstrapToken: string, req: BootstrapRequest): Promise<BootstrapResponse>;
  createSetupCode(admin: string): Promise<SetupCodeResponse>;
  listPasskeys(admin: string): Promise<Passkey[]>;
  /** `GET /v1/devices`, revoked devices included. */
  listDevices(admin: string): Promise<Device[]>;
  createDevice(admin: string, req: CreateDeviceRequest): Promise<DeviceTokenResponse>;
  /** `POST /v1/devices/{id}/rotate-token` with the admin token (machine devices, auth.md §6): the new token. */
  rotateDeviceToken(admin: string, deviceId: string): Promise<string>;
  createEnrollmentCode(admin: string, req: CreateEnrollmentCodeRequest): Promise<EnrollmentCodeResponse>;
  /** `POST /v1/machine/stop` (drains first). */
  stopMachine(admin: string): Promise<void>;
  /** `GET /v1/status` with this computer's token (files-api.md §14.1). A run that no longer holds it asks `Look.hub`. */
  status(deviceToken: string): Promise<DeploymentStatus>;
  /** `PATCH /v1/spaces/{id}`: the workspace's name; `davName` stays. */
  renameSpace(admin: string, spaceId: string, name: string): Promise<Space>;
  /**
   * Any other route: the JSON of a 2xx answer, unchecked, else an `ApiError`. `add` and `join` keep their own typed
   * calls over it in their folders.
   */
  call(method: string, path: string, token: string | null, body?: unknown): Promise<unknown>;
}

// ---- local tools --------------------------------------------------------------------------------------------------

/**
 * What `lunafold trust` is asked (contracts/trust.md §14 to §17). `first`: list 1 of a new workspace. `new`: a new first list
 * after `--recover`. `join`: this computer into a workspace that is there. `server`: a server into the list.
 */
export type TrustCall = "first" | "new" | "join" | "server";
/** `code` is a word that setup may know; the two sentences are for the person as they are. */
export interface TrustNo {
  ok: false;
  code: string;
  what: string;
  fix?: string;
}
export type TrustAnswer = ({ ok: true } & Record<string, unknown>) | TrustNo;

export interface RunningJob {
  id: string;
  name: string;
}

/** The installed `lunafold` binary (A3's CLI). */
export interface LunafoldCli {
  /** `lunafold keychain set device-token`, token on stdin. */
  keychainSetDeviceToken(bin: string, token: string): Promise<void>;
  /**
   * `lunafold trust <call>` with `asks` as JSON on stdin. It has the terminal and opens the local page: keys, the recovery code,
   * the number and the yes are between it and the person. Setup never sees a key, a code or a password, and gets one answer.
   */
  trust(bin: string, call: TrustCall, asks: Record<string, unknown>): Promise<TrustAnswer>;
  /** `lunafold yes --waiting`, with the terminal: asks what waits for the person now, and says nothing where nothing does. */
  waiting(bin: string): Promise<void>;
  /**
   * `lunafold projects --keep-here <path>` (keep-here.md §9): it is in the program's list, or this fails with the reason. With a
   * `SetupError` when that folder cannot stay alone, whatever is tried.
   */
  keepHere(bin: string, path: string): Promise<void>;
  /**
   * `lunafold hooks install`: the hooks, and Lunafold's tools in the agents that take them (config.md §7). One line for each
   * agent whose settings could not be changed; the hooks are there all the same.
   */
  hooksInstall(bin: string): Promise<string[]>;
  hooksUninstall(bin: string): Promise<string[]>;
  /** `lunafold __running`: the commands of other computers that run on this one now (jobs.md §14.6). [] too when there is no answer. */
  running(bin: string): Promise<RunningJob[]>;
  /** `lunafold status --json`: the program that runs may not read this linked folder. false too when there is no answer. */
  mayNotRead(bin: string, folder: string): Promise<boolean>;
  /**
   * `lunafold agent login claude --on <host>`, attached to the terminal: Claude's own sign-in on a server (agents.md
   * §3.10). `ifNeeded` (`--if-needed`): at once done when the server is signed in or uses an API key. true when it exits
   * 0; what Claude shows is never read.
   */
  agentLogin(bin: string, host: string, ifNeeded: boolean): Promise<boolean>;
  /** `lunafold at-home <ip/prefix> <gateway mac>`: this computer is on that server's own network for sure (lib/at-home.ts). */
  atHome(bin: string, ip: string, gateway: string): Promise<boolean>;
  /** `lunafold data-link connect` (lib/data-key.ts): "" once big files go straight to the server, else one word on why not. */
  openDataWay(bin: string, script: string, server: DataServer): Promise<string>;
  /** `lunafold data-link disconnect`: ends that for every server, and names the lines that stay. null: no answer. */
  closeDataWays(bin: string, script: string, servers: readonly DataServer[]): Promise<LineLeft[] | null>;
}

/** `lunafold first-look` (architecture.md §4.2): what this computer knows. It writes nothing. null: no answer, or one that setup cannot read. */
export interface Look {
  /** `first-look --cwd <dir> [--folder <dir>]`: with `folder` only that one is looked at. No config, token or hub needed. */
  first(bin: string, q: { cwd: string; folder?: string }): Promise<FirstLook | null>;
  /** `first-look --size <dir> --max-bytes <n>` */
  size(bin: string, folder: string, maxBytes: number): Promise<FolderSize | null>;
  /** `first-look --projects <dir>`: at most `setupKeepListMax`, the last used first. */
  projects(bin: string, folder: string): Promise<FolderProjects | null>;
  /** `first-look --room <dir>` (state.md §2.6): what of the linked folder goes up, and whether it has room. Within `setupRoomCheckMs`. */
  room(bin: string, folder: string): Promise<RoomCheck | null>;
  /**
   * `first-look --hub`: `GET /v1/status` with the token this computer keeps, for a run that no longer holds it. A token that
   * is gone comes anew by itself while this computer is on the list. `refused`: this computer has to come in again. `no_key`:
   * the place of the token is locked. `copied`: this computer is a copy of a machine that goes on beside it. `gone`: for a
   * long while nothing at the hub's address was the hub.
   */
  hub(bin: string): Promise<DeploymentStatus | "refused" | "no_key" | "copied" | "gone" | null>;
}

/**
 * The background program: a launchd agent, a systemd user unit, or a line in the shell's profile (config.md §7).
 * `platformOf(io).service(ctx)` gives it.
 */
export interface Service {
  /** Writes what starts it at login, with `path` as its PATH; false when all of it was there already. Starts nothing. */
  install(path: string): Promise<boolean>;
  start(): Promise<void>;
  /** After the program, what starts it or the token changed. Starts it when it does not run. */
  restart(): Promise<void>;
  /** No error when it does not run. */
  stop(): Promise<void>;
  /** Stops it and takes away what `install` wrote, nothing else. On Windows the commands for what stays, which can need an administrator. */
  remove(): Promise<string[] | void>;
  running(): Promise<boolean>;
  /** false: it starts only when a terminal opens, and stops with the last session (Linux without a user manager). */
  startsAtLogin(): Promise<boolean>;
}
export interface Launchd {
  isLoaded(label: string): Promise<boolean>;
  /** false for one that is loaded and was stopped, as `lunafold daemon stop` leaves it. */
  runs(label: string): Promise<boolean>;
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
  /** The same for a script that only looks: what it printed, "" when ssh would have to ask something or it did not work. */
  look(host: string, script: string): Promise<string>;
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
/** The owner's npm, for the lockfile installs of the ACP adapter (agents.md §2.1) and of Cloudflare's tool (config.md §7). */
export interface Npm {
  /** Absolute path of `npm` on PATH, else of the one whose `npx` started setup, or null. */
  which(): Promise<string | null>;
  /**
   * Runs npm with exactly `env` as its environment. `silent` hears again and again whether npm waits for its registry and
   * nothing came for setupHelpAfterMs; after setupHttpTimeoutMs of that npm is stopped (`ExecResult.stopped`).
   */
  run(args: readonly string[], opts: { env: Record<string, string>; cwd: string; timeoutMs: number; silent?: ((is: boolean) => void) | undefined }): Promise<ExecResult>;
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
/** Questions. Each one takes the terminal for itself (`Keys.lend`); the end of the input is an error, never an Enter. */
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
  /** The person sees a browser of this computer: not over SSH, and on Linux only with a display. */
  readonly here: boolean;
  /** false: no browser took it, so the caller shows the link. */
  open(url: string): Promise<boolean>;
  /** The same for a link that lets in whoever has it: no other user of this computer gets to read it. */
  openSecret(url: string): Promise<boolean>;
}

/** `end`: the input is over. `interrupt`: Ctrl-C, which ends the run by its signal as well, whoever listens. */
export type Key = "enter" | "f" | "k" | "interrupt" | "end";
/** Keys while something runs. All others, and a pasted text, are swallowed. Without a terminal none comes. */
export interface Keys {
  /**
   * The newest listener hears a key, until the function it got back is called. One that answers `false` has no use for
   * that key: then the listener before it hears it.
   */
  listen(listener: (key: Key) => void | false): () => void;
  /**
   * Runs `work` (a question, another program) with the terminal in its normal state, then listens again. Setup's own lines
   * wait until then. `waits`: the waiting line stays, and lines come at once, for a program that takes long and whose text
   * comes through `Output.raw`.
   */
  lend<T>(work: () => Promise<T>, waits?: boolean): Promise<T>;
  /** Echo on, cursor visible, nobody listens. May run twice, and from a signal. */
  close(): void;
}

/** What went wrong, in the person's words. `add` and `join` use it too. */
export interface Problem {
  what: string;
  /** Only when it adds something. */
  why?: string;
  /** One command or one step. */
  fix?: string;
}
/**
 * One line that says what goes on, with the seconds from the third on; where nothing can move, its words once. Lines
 * printed meanwhile stand above it. The first of the four ends counts, any later one does nothing.
 */
export interface Wait {
  /** Other words for the same wait. */
  say(words: string): void;
  done(line: string): void;
  warn(line: string): void;
  fail(problem: Problem): void;
  /** Ends it without a line of its own: another wait, a question or a program follows. */
  clear(): void;
}
/** A wait under a code to scan. */
export interface CodeWait extends Wait {
  /** Another link in place of the one that ended. */
  renew(link: string): void;
  /** From now on the link itself in place of the code. */
  bare(): void;
}
/**
 * Setup's screen. In a text, `words between backticks` are a command: like a link, it is never broken over two lines.
 * Text from outside (a folder, an account, a device, a server's answer) loses its control characters here.
 */
export interface Output {
  /** The first line of a run: "Lunafold <version>". */
  title(version: string): void;
  /** A new part of the run; with `at` it shows its place ("1 of 2") and the moon so far. */
  step(title: string, at?: { n: number; of: number }): void;
  info(message: string): void;
  warn(message: string): void;
  success(message: string): void;
  fail(problem: Problem): void;
  /** Printed verbatim (scripts to copy). */
  block(text: string): void;
  /**
   * What another program that has the terminal says, such as its question for a password: no line end is added, and the
   * waiting line stands back until the next line begins. With `screen` the terminal is all its own: nothing is taken out.
   */
  raw(text: string, screen?: boolean): void;
  /** Without words nothing turns until it ends, whatever else is waited for: a person has something to read and to do. */
  wait(words: string): Wait;
  /**
   * `link` as a code to scan that fits the window, else the link itself, with `words` as the waiting line under it. Of
   * `over` one line stands above: `scan` over the code, `open` over the bare link.
   */
  code(link: string, words: string, over?: { scan: string; open?: string }): CodeWait;
  /** The row of moons with the last line. `full`: all is done; else the row ends one short of the full moon. */
  finish(full: boolean, line: string): void;
  /** What another program printed: shown only with `--verbose`, without what may be secret. */
  program(name: string, text: string): void;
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
  /** When this computer was started: a process id from before says nothing. */
  bootedAt: number;
}

export interface IoOptions {
  /** `--verbose`: `Output.program` prints. */
  verbose?: boolean;
  /** The folder that Lunafold syncs, once it is known: no program of setup is looked for inside it. */
  linked?: () => string | undefined;
}
export interface Io {
  /** Any program of this computer. Its PATH has no folder of a project or of npx in it (lib/clean-path.ts). */
  exec: Exec;
  fs: Fs;
  wrangler: (mode: WranglerMode) => Wrangler;
  cloudflare: (token: string) => CloudflareApi;
  fly: (config: FlyProviderConfig) => SetupFly;
  flyctl: FlyCtl;
  router: (routerUrl: string) => RouterClient;
  lunafold: LunafoldCli;
  look: Look;
  launchd: Launchd;
  ssh: Ssh;
  gh: Gh;
  icloud: ICloud;
  npm: Npm;
  go: GoBuilder;
  downloader: Downloader;
  prompt: Prompter;
  keys: Keys;
  browser: Browser;
  out: Output;
  clock: Clock;
  random: Random;
  sys: SystemInfo;
}
