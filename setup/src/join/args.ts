// The arguments of `npx lunafold join` (config.md §7). They are its own: args.ts of setup never sees them.
import { parseArgs } from "node:util";
import { initOptions, type Options } from "../args.ts";

export interface JoinArgs {
  opts: Options;
  /** The workspace's name, or the hub's address. Absent: the only hub of the account. */
  word?: string;
  /** The line that the web app shows: it holds the whole address, so Cloudflare is not asked. */
  door?: { host: string; code: string };
}

const WAYS = `Two ways to add this computer to a workspace:

  npx lunafold join my-workspace
  You sign in to Cloudflare, and your phone asks for a number.

  Or without Cloudflare: open Lunafold on your phone and choose Add a computer.
  It shows a line to type here.
`;

export const USAGE = `${WAYS}
Options:
  --folder <path>       where the workspace goes (default: as on your first computer)
  --account-id <id>     the Cloudflare account, when you have several
  --no-modify-path      leave your shell's profile alone and print its line
  --verbose             show what the programs that setup runs print
  --dev <repo>          build the program from a Lunafold checkout
`;

/** `<host>/<code>`, as the web app shows it; a person who types it may leave out the dash and the capitals. */
const LINE = /^([a-z\d.-]+(?::\d+)?)\/([a-z\d]{4})-?([a-z\d]{4})$/i;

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
  const { help, folder, "account-id": accountId, "no-modify-path": noPath, verbose, dev } = parsed.values;
  if (help) return { text: USAGE, status: 0 };
  if (accountId !== undefined && !/^[0-9a-f]{32}$/.test(accountId)) return wrong("--account-id must be 32 lowercase hex characters.");
  const opts: Options = { ...initOptions(), command: "join", modifyPath: noPath !== true, verbose: verbose === true };
  if (folder !== undefined) opts.folder = folder;
  if (accountId !== undefined) opts.accountId = accountId;
  if (dev !== undefined) opts.dev = dev;

  // The whole command can be pasted behind the start of it. A name with spaces needs no quotes.
  const typed = parsed.positionals.join(" ").trim();
  const word = typed.replace(/^npx\s+(?:-y\s+)?lunafold(?:@\S+)?\s+join\b\s*/, "").replace(/^https:\/\//i, "").replace(/\/$/, "");
  if (word === "") return { opts };
  const [, host, one, two] = LINE.exec(word) ?? [];
  if (host !== undefined) return { opts, door: { host: host.toLowerCase(), code: `${one}-${two}`.toUpperCase() } };
  // Not repeated: it can hold most of a code.
  if (word.includes("/")) return wrong("That is not a line from Lunafold. It ends in a code, as in hub.example.com/K7QM-4XWP.");
  return { opts, word };
}
