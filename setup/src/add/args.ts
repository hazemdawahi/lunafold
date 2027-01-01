// The options of `npx lunafold add <[user@]host>` (machine.md §6.7). They are its own: args.ts of setup never sees them.
import { parseArgs } from "node:util";
import type { Awake } from "../contract.ts";
import { DEFAULTS, MACHINE_IMAGE_REF, SERVER_ADDRESS } from "./io.ts";

export interface AddOptions {
  /** As ssh takes it, and as the owner typed it: `[user@]host`, or a name of his ssh configuration. */
  address: string;
  name?: string;
  /** Agrees to what changes on the server, without the question. The folder has a question of its own (trust.md §17). */
  yes: boolean;
  /** The agents get an API key, and no sign-in opens. */
  key: boolean;
  /** `--gpu` or `--no-gpu`; neither: what the server shows decides, and the owner where NVIDIA's driver is missing. */
  gpu?: boolean;
  verbose: boolean;
  /** For who runs from a checkout, as for `init`: the repository, and the image. */
  dev?: string;
  image?: string;
}

const WAYS = `Adds a server over SSH, from a computer of your workspace:

  npx lunafold add user@server

It asks you once before the server gets your folder.
`;

export const USAGE = `${WAYS}
Options:
  --name <name>    what the server is called (default: the name in its address)
  --yes            agree to what changes on the server, not to the folder
  --gpu            set up the server's GPU, also after a no
  --no-gpu         leave the server's GPU alone
  --verbose        show what the other programs say
  --dev <repo>     take install.sh from a checkout of Lunafold
  --image <ref>    the server image with its digest, together with --dev
`;

const NAME = new RegExp(`^[A-Za-z0-9_-](?:[A-Za-z0-9 _-]{0,${DEFAULTS.deviceNameMaxChars - 2}}[A-Za-z0-9_-])?$`);

/**
 * What stands after `add`. Without options there is a text to print and the status to end with. `--key` is there only with
 * `sessions` of our own, and stands in no help. `--gpu` is there only while `gpu_driver` is `awake` (launch.md §7).
 */
export function parseAdd(argv: readonly string[], sessions: boolean, awake: Awake = () => true): AddOptions | { text: string; status: 0 | 2 } {
  const wrong = (why: string) => ({ text: `${why}\n`, status: 2 as const });
  const inConfig = (what: string, line: string) => wrong(`${what} goes into ~/.ssh/config, as ${line} line under the server's Host line.`);
  let parsed;
  try {
    parsed = parseArgs({
      args: [...argv],
      allowPositionals: true,
      options: {
        name: { type: "string" },
        yes: { type: "boolean", short: "y" },
        ...((sessions ? { key: { type: "boolean" } } : {}) as { key: { type: "boolean" } }),
        ...((awake("gpu_driver") ? { gpu: { type: "boolean" } } : {}) as { gpu: { type: "boolean" } }),
        "no-gpu": { type: "boolean" },
        verbose: { type: "boolean" },
        dev: { type: "string" },
        image: { type: "string" },
        help: { type: "boolean", short: "h" },
      },
    });
  } catch (e) {
    // As `ssh` takes them.
    if (argv.some((a) => /^-i/.test(a))) return inConfig("A key", "an IdentityFile");
    if (argv.some((a) => /^-p/.test(a))) return inConfig("Another port", "a Port");
    return wrong(`${(e as Error).message.split(". ")[0]}. This shows every option: npx lunafold add --help`);
  }
  const { help, name, yes = false, key = false, verbose = false, dev, image } = parsed.values;
  const no = parsed.values["no-gpu"] === true;
  const gpu = no ? false : parsed.values.gpu;
  const [typed, ...more] = parsed.positionals;
  if (help) return { text: awake("gpu_driver") ? USAGE : USAGE.replace(/^ {2}--gpu .*\n/m, ""), status: 0 };
  if (typed === undefined) return { text: WAYS, status: 2 };
  // Not repeated: it can be a key.
  if (more.length > 0) return wrong(key ? "--key takes no value: the key is pasted later, or stands in the environment." : "Add one server at a time.");
  if (/^[^:[\]]+:\d+$|\]:\d+$/.test(typed)) return inConfig("Another port", "a Port");
  // ssh knows an IPv6 address only without its brackets.
  const address = typed.replace(/\[(.*)\]$/, "$1");
  if (!SERVER_ADDRESS.test(address) || hostOf(address) === "") return wrong("That is not an address of a server. It looks like user@server.");
  // As it stands on the dashboard and on the website.
  if (address === "user@server") return wrong("Put your own server's user and address in place of user@server.");
  if (name !== undefined && !NAME.test(name)) {
    return wrong(`--name takes letters, digits, spaces, _ and -, at most ${DEFAULTS.deviceNameMaxChars} of them.`);
  }
  if (no && parsed.values.gpu) return wrong("Take one of --gpu and --no-gpu.");
  if (image !== undefined && dev === undefined) return wrong("--image goes with --dev.");
  if (image !== undefined && !MACHINE_IMAGE_REF.test(image)) return wrong("--image needs a digest: <repository>:<version>@sha256:<64 hex digits>");
  return { address, name, yes, key, gpu, verbose, dev, image };
}

/** The host in an address, without its user. */
export const hostOf = (address: string): string => address.slice(address.lastIndexOf("@") + 1);

/** The server's own name in an address, as a device name; null for an IP address. */
export function nameIn(address: string): string | null {
  const host = hostOf(address);
  if (host.includes(":") || /^[\d.]+$/.test(host)) return null;
  const name = (host.split(".")[0] ?? "").replace(/[^A-Za-z0-9_-]/g, "-").slice(0, DEFAULTS.deviceNameMaxChars);
  return /[A-Za-z0-9]/.test(name) ? name : null;
}
