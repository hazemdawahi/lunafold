// The arguments of `npx lunafold join` (config.md §7). They are its own: args.ts of setup never sees them.
import { parseArgs } from "node:util";
import { initOptions, type Options } from "../args.ts";

export interface JoinArgs {
  opts: Options;
  /** The workspace's name, or the hub's address. Absent: the only hub of the account. */
  word?: string;
}

const WAYS = `Adds this computer to your workspace. \`npx lunafold\` does the same:

  npx lunafold join my-workspace

You sign in to Cloudflare. Then a computer of yours that is on says yes,
or you use your recovery code.
`;

export const USAGE = `${WAYS}
Options:
  --folder <path>       where the workspace goes (default: as on your first computer)
  --keep-here <name>    a project that stays on this computer only
  --send-what-fits      go on although not everything has room at Cloudflare
  --account-id <id>     the Cloudflare account, when you have several
  --no-modify-path      leave your shell's profile alone and print its line
  --verbose             show what the programs that setup runs print
  --dev <repo>          build the program from a Lunafold checkout
`;

/** What stands after `join`. Without arguments to run with there is a text to print and the status to end with. */
export function parseJoinArgs(argv: readonly string[]): JoinArgs | { text: string; status: 0 | 2 } {
  const wrong = (why: string) => ({ text: `${why}\n`, status: 2 as const });
  let parsed;
  try {
    parsed = parseArgs({
      args: [...argv],
      allowPositionals: true,
      options: {
        folder: { type: "string" },
        "keep-here": { type: "string", multiple: true },
        "send-what-fits": { type: "boolean" },
        "account-id": { type: "string" },
        "no-modify-path": { type: "boolean" },
        verbose: { type: "boolean" },
        dev: { type: "string" },
        help: { type: "boolean", short: "h" },
      },
    });
  } catch (e) {
    return wrong(`${(e as Error).message.split(". ")[0]}. This shows every option: npx lunafold join --help`);
  }
  const { help, folder, "keep-here": keepHere, "send-what-fits": sendWhatFits, "account-id": accountId, "no-modify-path": noPath, verbose, dev } = parsed.values;
  if (help) return { text: USAGE, status: 0 };
  if (accountId !== undefined && !/^[0-9a-f]{32}$/.test(accountId)) return wrong("--account-id must be 32 lowercase hex characters.");
  const opts: Options = { ...initOptions(), command: "join", modifyPath: noPath !== true, sendWhatFits: sendWhatFits === true, verbose: verbose === true };
  if (folder !== undefined) opts.folder = folder;
  if (keepHere !== undefined) opts.keepHere = keepHere;
  if (accountId !== undefined) opts.accountId = accountId;
  if (dev !== undefined) opts.dev = dev;

  // The whole command can be pasted behind the start of it. A name with spaces needs no quotes.
  const typed = parsed.positionals.join(" ").trim();
  const word = typed.replace(/^npx\s+(?:-y\s+)?lunafold(?:@\S+)?\s+join\b\s*/, "").replace(/^https:\/\//i, "").replace(/\/$/, "");
  if (word === "") return { opts };
  // Not repeated: it can hold most of a code. A page that gives such a line is no page of ours.
  if (word.includes("/")) return wrong("A line with a code adds no computer any more. Run this alone: npx lunafold");
  return { opts, word };
}
