// `~/.lunafold/setup-state.json`: non-secret progress of `npx lunafold init` (config.md §1). Fields are private to C2.
// No token, key or password ever enters this file.
import type { Plan, StorageKind } from "./contract.ts";
import { SetupError } from "./errors.ts";
import type { Fs } from "./io/types.ts";
import type { KnownServer } from "./lib/which-server.ts";

export type MachineChoice = "fly" | "own" | "none";
/** `do`: in the hub itself. `r2`: in a bucket bound to it. `s3`: in a bucket behind R2's S3 API. */
export type Storage = StorageKind;
/** `oauth`: a `claude setup-token` token, which only a setup from before D-355 took. */
export type CredentialKind = "oauth" | "api_key";

export interface SetupState {
  version: 1;
  /** setup version of the last run that changed something. */
  setupVersion?: string;
  /**
   * `made`: setup made the folder itself. `named`: the person named it. `id`: which folder it was when this computer's
   * settings named it (`FileStat.id`).
   */
  folder?: { path: string; name: string; caseInsensitive: boolean; made?: true; named?: true; id?: string };
  /** The folder that this computer had in the hub it left: `join` takes it again while it is that very folder (D-725). */
  hadFolder?: { path: string; id?: string; deploymentId: string };
  /** The hub was taken back with `--recover`, and its new first list of machines is not there yet. */
  listAnew?: true;
  /** This computer has a hub and asked to come in anew (join/run.ts): the program may have its new key and token already. */
  comesIn?: true;
  /** Another computer sent the first list of this hub, and the person was told so. */
  taken?: true;
  /**
   * What the person picked to stay on this computer only (keep-here.md §9), by its paths in that folder. The program's own list
   * has it from right before the program starts for the first time, and then it is gone from here.
   */
  keepHere?: { folder: string; paths: string[] };
  deviceName?: string;
  cloudflare?: {
    plan: Plan;
    accountId: string;
    accountName: string;
    /**
     * Where the hub keeps its files (config.md §4). Absent until setup knows it; `do` until the deploy that adds a bucket
     * has worked, with that bucket's name in `bucket` (steps/storage.ts).
     */
    storage?: Storage;
    /** The hub has the class of its own storage, beside a bucket too. */
    ownStorage?: true;
    /** The workers.dev name that setup registered, for an account that had none. */
    addressName?: string;
  };
  bucket?: { name: string; privateCheckedAt?: number };
  /**
   * The first uploads that this computer began and never heard to end: each can have left its name in that account, with
   * nothing in it (config.md §7). They outlive the record of the hub below. `typed`: `--worker-name` gave the name, so
   * somebody else can have it by now.
   */
  begun?: { name: string; accountId: string; typed?: true }[];
  router?: {
    workerName: string;
    host: string;
    customDomain: boolean;
    /** `--worker-name` gave the name, so somebody else can have chosen the same one. */
    chosen?: true;
    zoneId?: string;
    /** The computer that made the hub (`LUNAFOLD_MADE_ON`, config.md §4). */
    madeOn?: string;
    /** `--recover` found this hub and has not taken it back yet: until then it is not this computer's (`hasHub`). */
    recovering?: true;
    alwaysUseHttps?: "api" | "owner";
    deployedVersion?: string;
    /** sha256 of the generated wrangler.json; a change means redeploy. */
    deployedConfigSha256?: string;
    /** When this computer last uploaded the hub, or found that a run which was cut had done it. */
    deployedAt?: number;
    flyTokenSetAt?: number;
    s3SecretsSetAt?: number;
  };
  /** `bySetup`: a code of setup itself brought in the server of `own`, so its device has no `addedVia`. An add writes this anew, without it. */
  machine?: { provider: MachineChoice; name: string; bySetup?: true };
  fly?: {
    plan: Plan;
    orgSlug: string;
    region: string;
    /** Stored before `createApp` so a retry after a crash reuses the name. */
    app?: string;
    volumeId?: string;
    machineId?: string;
    image?: string;
    /** The image setup last started the machine with, so its first start installed the agent software (D-110). */
    firstStartImage?: string;
    deployTokenExpiresAt?: number;
    spendAlertConfirmedAt?: number;
  };
  /**
   * `onlineAt`: when the router last showed the machine online after its install or update (D-339); absent until then.
   * `signIn`: Claude's own sign-in on a server over SSH (D-355). `wanted` once the owner chose his Claude plan, and again
   * after each install or update, until setup has seen the server signed in, or on an API key that he set later; absent
   * for a server that setup gave a credential. `deviceId`: its id in the hub, by which this computer opens the sign-ins
   * for it (files-api.md §12.1) and tells it from the other servers; absent until setup knows it. With several servers
   * this is the one that this computer set up or added last.
   */
  own?: { mode: "ssh" | "oneliner"; host?: string; deviceId?: string; image?: string; onlineAt?: number; signIn?: "wanted" | "confirmed" };
  /** Each address that this computer added, with the id of its server (machine.md §6.7); absent while there is none. `knownServers` reads it, with `own`. */
  servers?: KnownServer[];
  /** The credential setup gave the machine; Claude's own sign-in takes it out of the server's settings (machine.md §6). */
  credential?: { kind: CredentialKind; setAt: number };
  /** `arch`: its processor, for a disk that was copied to a computer with another one. */
  binary?: { version: string; sha256: string; source: "release" | "dev"; arch?: string; installedAt: number };
  /**
   * The ACP adapter versions a running daemon may use (agents.md §2.1): the one setup last started it with and those of
   * the binaries installed since, which launchd may have started; `binary`: the SHA-256 of the last of them. Absent
   * until setup starts the daemon, and dropped when a run finds another binary (a setup that keeps no such record
   * installed it, and may have restarted the daemon with it).
   */
  adapterVersionsInUse?: { binary: string; versions: string[] };
  /** The version of Cloudflare's tool that setup installed (config.md §7). */
  tool?: string;
  bootstrap?: {
    deploymentId: string;
    laptopDeviceId: string;
    machineDeviceId: string | null;
    spaceId: string;
    spaceName: string;
    at: number;
  };
  /** The shell profile setup added its PATH line to, and whether setup created it (uninstall then deletes it). */
  pathLine?: { profile: string; created: boolean };
  /** The same for the line that starts the background program where no systemd user manager answers (config.md §7). */
  startLine?: { profile: string; created: boolean };
  /**
   * This computer joined a hub that another one made: update and uninstall here leave the hub alone. `plan` stands here,
   * because a joined computer keeps nothing of the Cloudflare account. `place`: where the folder lies on the computer that
   * made the hub, for a run that was cut before it had its own.
   */
  joined?: { plan: Plan; place: string | null };
  /** init --no-modify-path ran: later runs leave the shell profile alone too and print the PATH line (D-126). */
  noModifyPath?: true;
  /** The last lines of the first setup are still to come: a run was cut after the dashboard. */
  lastLines?: true;
  /** Completion times of the post-bootstrap steps. */
  done: {
    keychain?: number;
    machineSecrets?: number;
    config?: number;
    hooks?: number;
    launchd?: number;
    /** Of run/phone.ts, which no run reaches: the page of the hub asks for its passkey itself. */
    passkey?: number;
    /** This computer was in its workspace's list of machines (contracts/trust.md §14, §15). */
    trust?: number;
  };
}

export const emptyState = (): SetupState => ({ version: 1, done: {} });

/** This computer has a hub: it uploaded one, or brought one back to its end. */
export const hasHub = ({ bootstrap, router }: SetupState): boolean =>
  bootstrap !== undefined || (router?.deployedAt !== undefined && router.recovering !== true);

/** This computer began the upload of a hub under this name there, so what has it with nothing in it is its own. */
export const begunHere = ({ begun }: SetupState, accountId: string, name: string): boolean =>
  begun?.some((b) => b.accountId === accountId && b.name === name) === true;

/** That hub is whole: nothing of a cut upload is there any more. */
export function uploadEnded(state: SetupState, accountId: string, name: string): void {
  const left = state.begun?.filter((b) => b.accountId !== accountId || b.name !== name) ?? [];
  if (left.length > 0) state.begun = left;
  else delete state.begun;
}

/**
 * This computer was set up to its end: a run of today only looks after it. One that was cut between the dashboard and the
 * program, or that `uninstall` left with its hub, is not: its next run ends as a first one does.
 */
export const isSetUp = ({ bootstrap, done }: SetupState): boolean =>
  bootstrap !== undefined && done.trust !== undefined && done.launchd !== undefined;

/**
 * This computer was set up in a workspace from before the lists of machines, which no run takes over (contracts/trust.md §20).
 * Setup of 0.1.3 started the program before anybody made a passkey, so a program that has its key says it too (D-1763). A
 * recovery of today ends the key together with the list (steps/bootstrap.ts), so one that was cut there is not taken for it.
 */
export const fromBefore = ({ bootstrap, done, joined }: SetupState): boolean =>
  bootstrap !== undefined &&
  done.trust === undefined &&
  (done.passkey !== undefined || (done.launchd !== undefined && (joined !== undefined || done.keychain !== undefined)));

export async function loadState(fs: Fs, path: string): Promise<SetupState> {
  const text = await fs.readText(path);
  if (text === null) return emptyState();
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new SetupError(
      "state_invalid",
      `${path} is not valid JSON.`,
      "fix or delete the file. Without it setup starts over.",
    );
  }
  if (typeof parsed !== "object" || parsed === null || (parsed as { version?: unknown }).version !== 1) {
    throw new SetupError("state_invalid", `${path} has an unknown format.`, "delete the file to start over.");
  }
  const state = parsed as SetupState;
  state.done ??= {};
  return state;
}

export async function saveState(fs: Fs, path: string, state: SetupState): Promise<void> {
  await fs.writeFileAtomic(path, `${JSON.stringify(state, null, 2)}\n`, 0o600);
}
