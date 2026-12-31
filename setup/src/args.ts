import { parseArgs } from "node:util";
import { HAS } from "./commands.ts";
import { type Awake, MACHINE_IMAGE_REF, type Plan } from "./contract.ts";
import { SetupError } from "./errors.ts";
import { validateHost, validateSubdomain, validateWorkerName } from "./lib/names.ts";
import type { MachineChoice, Storage } from "./state.ts";

export interface Options {
  /** `join` never comes from here: its own arguments make it (join/args.ts), and the steps that it shares word themselves by it. */
  command: "init" | "join" | "uninstall" | "help" | "version";
  dryRun: boolean;
  recover: boolean;
  /** init --new: a second, separate hub in an account that has one (D-637). */
  newHub: boolean;
  /** Shows what the programs that setup runs print, without what may be secret. */
  verbose: boolean;
  /** init --adapter: only Claude's ACP adapter (agents.md §2.1), `lunafold doctor`'s fix when it is missing. */
  adapter: boolean;
  /** False with init --no-modify-path: setup prints the PATH line instead of adding it to the shell profile (D-126). */
  modifyPath: boolean;
  folder?: string;
  /** What stays on this computer only, a project each, by its name or its path in the folder. */
  keepHere?: string[];
  /** What fits at Cloudflare goes up although not everything does, or a file is too large (run/room.ts). */
  sendWhatFits: boolean;
  spaceName?: string;
  deviceName?: string;
  plan?: Plan;
  accountId?: string;
  workerName?: string;
  /** The workers.dev name of an account that has none yet: every address of its Workers ends in it. */
  subdomain?: string;
  /** Custom domain host (D-47). */
  domain?: string;
  storage?: Storage;
  machine?: MachineChoice;
  flyPlan?: Plan;
  region?: string;
  /** SSH target for an own machine. */
  ownHost?: string;
  /** Print the one-liner for an own machine instead of SSH. */
  ownOneLiner: boolean;
  /** Dev mode: repo root to build the laptop binary from (architecture.md §4.2). */
  dev?: string;
  /** Machine image reference override (dev mode only). */
  image?: string;
  /** uninstall: also remove config.json and setup-state.json. */
  purge: boolean;
}

/**
 * What this version has, and the flags that a person may need; the others work for whoever knows them. `sessions`: with
 * sessions of our own (config.md §3).
 */
export const usage = (sessions: boolean): string => `Usage:
  npx lunafold [init] [options]      set up this computer, or add it to the
                                     workspace you have (safe to run again)
${HAS.join ? "  npx lunafold join [<workspace>]    add this computer to a workspace\n" : ""}${HAS.add ? "  npx lunafold [add] <user@server>   add a server\n" : ""}  npx lunafold --recover             take your hub back; connect devices again
  npx lunafold init --new            make a second hub, separate from the first
${sessions ? "  npx lunafold init --adapter        install or repair only Claude's part here\n" : ""}  npx lunafold uninstall [--purge]   remove Lunafold from this computer

Options:
  --folder <path>        the folder to link (default: setup finds it)
  --keep-here <name>     a project that stays on this computer only
  --send-what-fits       go on although not everything has room at Cloudflare
  --space-name <name>    the workspace's name (default: the folder's name)
  --device-name <name>   this computer's name (default: its host name)
  --account-id <id>      the Cloudflare account, when you have several
  --subdomain <name>     the address name of a new account: <name>.workers.dev
  --domain <host>        the hub's address on a domain of yours in that account
  --plan free|paid       your Cloudflare Workers plan (default: free)
  --storage do|r2|s3     where files are: in the hub, in R2, in R2 by its S3 API
  --no-modify-path       leave your shell's profile alone and print its line
  --dry-run              print every step, change nothing
  --verbose              show what the programs that setup runs print
`;

/** `init` without a flag. `add` and `join` give it to the steps they share with init. */
export const initOptions = (): Options => ({
  command: "init",
  dryRun: false,
  recover: false,
  newHub: false,
  verbose: false,
  adapter: false,
  modifyPath: true,
  sendWhatFits: false,
  ownOneLiner: false,
  purge: false,
});

const oneOf = <T extends string>(flag: string, value: string | undefined, allowed: readonly T[]): T | undefined => {
  if (value === undefined) return undefined;
  if (!(allowed as readonly string[]).includes(value)) {
    throw new SetupError("usage", `--${flag} must be one of ${allowed.join(", ")}.`);
  }
  return value as T;
};

/** `--adapter` is there only with `sessions` of our own, and what is about Fly only while `fly` is `awake` (launch.md §7). */
export function parseOptions(argv: readonly string[], sessions = true, awake: Awake = () => true): Options {
  let parsed;
  try {
    parsed = parseArgs({
      args: [...argv],
      allowPositionals: true,
      strict: true,
      options: {
        "dry-run": { type: "boolean" },
        recover: { type: "boolean" },
        new: { type: "boolean" },
        verbose: { type: "boolean" },
        adapter: { type: "boolean" },
        "no-modify-path": { type: "boolean" },
        folder: { type: "string" },
        "keep-here": { type: "string", multiple: true },
        "send-what-fits": { type: "boolean" },
        "space-name": { type: "string" },
        "device-name": { type: "string" },
        plan: { type: "string" },
        "account-id": { type: "string" },
        "worker-name": { type: "string" },
        subdomain: { type: "string" },
        domain: { type: "string" },
        storage: { type: "string" },
        machine: { type: "string" },
        "fly-plan": { type: "string" },
        region: { type: "string" },
        "own-host": { type: "string" },
        "own-one-liner": { type: "boolean" },
        dev: { type: "string" },
        image: { type: "string" },
        purge: { type: "boolean" },
        help: { type: "boolean", short: "h" },
        version: { type: "boolean", short: "v" },
      },
    });
  } catch (e) {
    throw new SetupError("usage", (e as Error).message, "run `npx lunafold --help`.");
  }
  const v = parsed.values;
  const unknown = v.adapter && !sessions ? "adapter" : awake("fly") ? undefined : (["fly-plan", "region"] as const).find((flag) => v[flag] !== undefined);
  if (unknown !== undefined) throw new SetupError("usage", `Unknown option '--${unknown}'`, "run `npx lunafold --help`.");
  const [command, ...rest] = parsed.positionals;
  if (rest.length > 0) throw new SetupError("usage", `Unexpected argument: ${rest[0]}`);
  let cmd: Options["command"];
  if (v.version) cmd = "version";
  else if (v.help) cmd = "help";
  else if (command === undefined) cmd = "init";
  else if (command === "help" || command === "init" || command === "uninstall") cmd = command;
  else throw new SetupError("usage", `Unknown command: ${command}`, "run `npx lunafold --help`.");

  if (v["account-id"] !== undefined && !/^[0-9a-f]{32}$/.test(v["account-id"])) {
    throw new SetupError("usage", "--account-id must be 32 lowercase hex characters.");
  }
  if (v["worker-name"] !== undefined) {
    const err = validateWorkerName(v["worker-name"]);
    if (err) throw new SetupError("usage", `--worker-name: ${err}`);
  }
  if (v.subdomain !== undefined) {
    const err = validateSubdomain(v.subdomain);
    if (err) throw new SetupError("usage", `--subdomain: ${err}`);
  }
  if (v.domain !== undefined) {
    const err = validateHost(v.domain);
    if (err) throw new SetupError("usage", `--domain: ${err}`);
  }
  if (v.region !== undefined && !/^[a-z]{3}$/.test(v.region)) {
    throw new SetupError("usage", "--region must be a three-letter Fly region code.");
  }
  if (v.adapter && (v.recover || cmd === "uninstall")) {
    throw new SetupError("usage", "--adapter goes with init alone: `npx lunafold@<version> init --adapter`.");
  }
  if (v.new && (v.recover || v.adapter || cmd === "uninstall")) {
    throw new SetupError("usage", "--new goes with init alone: `npx lunafold init --new`.");
  }
  if (v["no-modify-path"] && (v.adapter || cmd === "uninstall")) {
    throw new SetupError("usage", "--no-modify-path goes with init without --adapter: `npx lunafold@<version> init --no-modify-path`.");
  }
  if (v["keep-here"] !== undefined) {
    if (v.recover || v.adapter || cmd === "uninstall") {
      throw new SetupError("usage", "--keep-here goes with init alone: `npx lunafold init --keep-here <name>`.");
    }
    if (v["keep-here"].some((name) => name.trim() === "")) throw new SetupError("usage", "--keep-here needs the name of a project.");
  }
  if (v["send-what-fits"] && (v.adapter || cmd === "uninstall")) {
    throw new SetupError("usage", "--send-what-fits goes with init: `npx lunafold init --send-what-fits`.");
  }
  if (v["own-host"] !== undefined && v["own-one-liner"]) {
    throw new SetupError("usage", "Use either --own-host or --own-one-liner.");
  }
  if (v.image !== undefined && v.dev === undefined) {
    throw new SetupError("usage", "--image is only for dev mode (--dev).");
  }
  if (v.image !== undefined && !MACHINE_IMAGE_REF.test(v.image)) {
    throw new SetupError("usage", "--image must be pinned by digest: <repository>:<version>@sha256:<64 hex digits>.");
  }

  const opts: Options = { ...initOptions(), command: cmd, modifyPath: !(v["no-modify-path"] ?? false) };
  const set = <K extends keyof Options>(key: K, value: Options[K] | undefined) => {
    if (value !== undefined) opts[key] = value;
  };
  set("dryRun", v["dry-run"]);
  set("recover", v.recover);
  set("newHub", v.new);
  set("verbose", v.verbose);
  set("adapter", v.adapter);
  set("ownOneLiner", v["own-one-liner"]);
  set("purge", v.purge);
  set("folder", v.folder);
  set("keepHere", v["keep-here"]);
  set("sendWhatFits", v["send-what-fits"]);
  set("spaceName", v["space-name"]);
  set("deviceName", v["device-name"]);
  set("plan", oneOf("plan", v.plan, ["free", "paid"] as const));
  set("accountId", v["account-id"]);
  set("workerName", v["worker-name"]);
  set("subdomain", v.subdomain);
  set("domain", v.domain?.toLowerCase());
  set("storage", oneOf("storage", v.storage, ["do", "r2", "s3"] as const));
  set("machine", oneOf("machine", v.machine, awake("fly") ? (["fly", "own", "none"] as const) : (["own", "none"] as const)));
  set("flyPlan", oneOf("fly-plan", v["fly-plan"], ["free", "paid"] as const));
  set("region", v.region);
  set("ownHost", v["own-host"]);
  set("dev", v.dev);
  set("image", v.image);
  if (opts.ownHost !== undefined || opts.ownOneLiner) {
    if (opts.machine !== undefined && opts.machine !== "own") {
      throw new SetupError("usage", "--own-host and --own-one-liner need --machine own.");
    }
    opts.machine = "own";
  }
  return opts;
}
