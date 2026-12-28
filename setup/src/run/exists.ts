// The last line of a stop: what setup made on this computer and in the account, also when it was cut in the middle of it.
// It reads the record and what this run marked (`Ctx.made`) and asks nobody, so it works from a signal.
import { join } from "node:path";
import { NEW_FOLDER } from "../constants.ts";
import type { Ctx, Made } from "../context.ts";
import { tilde } from "../lib/shell-path.ts";
import { platformOf } from "../platform/index.ts";
import { FIRST_AGENT } from "./agents.ts";
import { listed } from "./background.ts";

/** Where nothing is there. */
export const NOTHING = "Nothing was created or changed.";

/** `cut`: Ctrl-C or another signal, so it says how to go on too. After a `stop` that stands above, as its Fix. */
export function whatExists({ io, session, state, made, dryRun }: Ctx, after: "stop" | "cut"): string {
  const { done, folder, cloudflare, bucket, router } = state;
  const { home } = io.sys;
  /** This run is making it or has made it, or an earlier one wrote down that it did. */
  const is = (what: Made, ...marks: unknown[]) => made?.has(what) === true || marks.some((mark) => mark !== undefined);
  const profiles = new Set([state.pathLine, state.startLine].flatMap((line) => (line === undefined ? [] : tilde(home, line.profile))));

  const program = is("program", state.binary);
  const part = is("part", state.adapterVersionsInUse);
  const tool = is("tool", state.tool);
  const settings = is("config", done.config);
  const line = is("profile_line", ...profiles);
  const computer = [
    is("folder", folder?.made) && `the new folder ${tilde(home, folder?.path ?? join(home, NEW_FOLDER))}`,
    (program || settings) && `Lunafold's ${listed([...(program ? ["program"] : []), ...(settings ? ["settings"] : [])])} in ~/.lunafold`,
    (part || tool) && !program && `${part ? `${FIRST_AGENT.name}'s part` : "Cloudflare's tool"} in ~/.lunafold`,
    // Recovery makes a new key and forgets that the old one is stored and that the program was started with it.
    is("token", done.keychain, done.config) && `this computer's key in ${platformOf(io).tokenPlace}`,
    is("hooks", done.hooks) && `hooks for ${FIRST_AGENT.name}`,
    is("background", done.launchd, state.adapterVersionsInUse) && "the program in the background",
    line && `a line in ${profiles.size > 0 ? listed(profiles) : "your shell's profile"}`,
  ].filter((it) => it !== false);
  // A name is written down before the call that makes the storage or the hub, so it does not say that they are there.
  const inAccount = [
    is("address", cloudflare?.addressName) && (cloudflare?.addressName === undefined ? "an address name" : `the address name ${cloudflare.addressName}`),
    is("storage", bucket?.privateCheckedAt) && `the storage ${bucket?.name}`,
    // Cloudflare makes the name first and fills it after: until the upload has ended no more is sure.
    is("hub", router?.deployedAt) && (router?.deployedAt === undefined ? "a name for your hub" : "your hub"),
  ].filter((it) => it !== false);
  const account = state.joined ? [] : inAccount;

  if (dryRun || computer.length + account.length === 0) return NOTHING;
  const place = "in your Cloudflare account";
  let all = `${computer.join(", ")}, and ${place} ${listed(account)}`;
  if (account.length === 0) all = listed(computer);
  else if (computer.length === 0) all = `${place} ${listed(account)}`;
  else if (computer.length + account.length === 2) all = `${computer[0]} and ${account[0]} ${place}`;
  // Uninstall leaves the folder, the settings and the key, and takes the hooks out with the program alone.
  const away = program || part || tool || line;
  if (after === "stop") return `What exists now: ${all}.${away ? " To take it off this computer: `npx lunafold uninstall`" : ""}`;
  return `What exists now: ${all}. ${session.goOn ?? "Run the same command again to go on"}${away ? ", or `npx lunafold uninstall` to take it off this computer" : ""}.`;
}
