import { parseArgs } from "node:util";
import { MACHINE_IMAGE_REF, type Plan } from "./contract.ts";
import { SetupError } from "./errors.ts";
import { validateHost, validateWorkerName } from "./lib/names.ts";
import type { MachineChoice, Storage } from "./state.ts";

export interface Options {
  command: "init" | "uninstall" | "help" | "version";
  dryRun: boolean;
  recover: boolean;
  /** init --adapter: only Claude's ACP adapter (agents.md §2.1), `lunafold doctor`'s fix when it is missing. */
  adapter: boolean;
  /** False with init --no-modify-path: setup prints the PATH line instead of adding it to the shell profile (D-126). */
  modifyPath: boolean;
  folder?: string;
  spaceName?: string;
  deviceName?: string;
  plan?: Plan;
  accountId?: string;
  workerName?: string;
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

export const USAGE = `Usage:
  npx lunafold@<version> init [options]     set up Lunafold (re-running is safe)
  npx lunafold@<version> init --recover     take the deployment back (lost passkeys, suspected takeover)
  npx lunafold@<version> init --adapter     install or repair only Claude's ACP adapter on this Mac
  npx lunafold@<version> uninstall [--purge] remove Lunafold from this Mac

Options:
  --dry-run              print every step, change nothing
  --folder <path>        folder to sync (default: current directory)
  --space-name <name>    display name of the space (default: folder name)
  --device-name <name>   this Mac's device name (default: host name)
  --plan free|paid       Cloudflare Workers plan
  --account-id <id>      Cloudflare account (when you have several)
  --worker-name <name>   Worker name (default: lunafold)
  --domain <host>        serve the router on a custom domain of a zone in your account
  --storage r2|s3        r2 binding (default) or R2's S3 API with a bucket-scoped token
  --machine fly|own|none cloud machine
  --fly-plan free|paid   Fly plan
  --region <code>        Fly region (default: nearest)
  --own-host <ssh host>  install on your Linux machine over SSH
  --own-one-liner        print a command to paste on your Linux machine instead
  --dev <repo>           build the laptop binary from a Lunafold checkout
  --image <ref>          machine image <repository>:<version>@sha256:<digest> (dev mode)
  --no-modify-path       leave your shell profile alone; setup prints the PATH line to add instead
`;

const oneOf = <T extends string>(flag: string, value: string | undefined, allowed: readonly T[]): T | undefined => {
  if (value === undefined) return undefined;
  if (!(allowed as readonly string[]).includes(value)) {
    throw new SetupError("usage", `--${flag} must be one of ${allowed.join(", ")}.`);
  }
  return value as T;
};

export function parseOptions(argv: readonly string[]): Options {
  let parsed;
  try {
    parsed = parseArgs({
      args: [...argv],
      allowPositionals: true,
      strict: true,
      options: {
        "dry-run": { type: "boolean" },
        recover: { type: "boolean" },
        adapter: { type: "boolean" },
        "no-modify-path": { type: "boolean" },
        folder: { type: "string" },
        "space-name": { type: "string" },
        "device-name": { type: "string" },
        plan: { type: "string" },
        "account-id": { type: "string" },
        "worker-name": { type: "string" },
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
    throw new SetupError("usage", (e as Error).message, "Run `npx lunafold --help`.");
  }
  const v = parsed.values;
  const [command, ...rest] = parsed.positionals;
  if (rest.length > 0) throw new SetupError("usage", `Unexpected argument: ${rest[0]}`);
  let cmd: Options["command"];
  if (v.version) cmd = "version";
  else if (v.help || command === undefined || command === "help") cmd = "help";
  else if (command === "init" || command === "uninstall") cmd = command;
  else throw new SetupError("usage", `Unknown command: ${command}`, "Run `npx lunafold --help`.");

  if (v["account-id"] !== undefined && !/^[0-9a-f]{32}$/.test(v["account-id"])) {
    throw new SetupError("usage", "--account-id must be 32 lowercase hex characters.");
  }
  if (v["worker-name"] !== undefined) {
    const err = validateWorkerName(v["worker-name"]);
    if (err) throw new SetupError("usage", `--worker-name: ${err}`);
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
  if (v["no-modify-path"] && (v.adapter || cmd === "uninstall")) {
    throw new SetupError("usage", "--no-modify-path goes with init without --adapter: `npx lunafold@<version> init --no-modify-path`.");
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

  const opts: Options = {
    command: cmd,
    dryRun: v["dry-run"] ?? false,
    recover: v.recover ?? false,
    adapter: v.adapter ?? false,
    modifyPath: !(v["no-modify-path"] ?? false),
    ownOneLiner: v["own-one-liner"] ?? false,
    purge: v.purge ?? false,
  };
  const set = <K extends keyof Options>(key: K, value: Options[K] | undefined) => {
    if (value !== undefined) opts[key] = value;
  };
  set("folder", v.folder);
  set("spaceName", v["space-name"]);
  set("deviceName", v["device-name"]);
  set("plan", oneOf("plan", v.plan, ["free", "paid"] as const));
  set("accountId", v["account-id"]);
  set("workerName", v["worker-name"]);
  set("domain", v.domain?.toLowerCase());
  set("storage", oneOf("storage", v.storage, ["r2", "s3"] as const));
  set("machine", oneOf("machine", v.machine, ["fly", "own", "none"] as const));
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
