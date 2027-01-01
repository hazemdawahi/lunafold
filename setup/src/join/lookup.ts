// Which hub this computer joins, in the Cloudflare account (config.md §7): the one with the name or the address that was
// typed, or the only one. When that is not clear the run stops and names each: it asks nothing and takes no second best.
import type { Ctx } from "../context.ts";
import { SetupError } from "../errors.ts";
import { uploadEnded } from "../state.ts";
import { guarded } from "../steps/cloudflare.ts";
import { beingFilled, described, type Hub, isOlder, joinWord, lookForHubs, nameOf, olderHub, OUR_NAME, told } from "../steps/router-host.ts";
import { oneLine } from "../ui/look.ts";

export const hostOf = (hub: Hub): string => hub.origin.replace(/^https:\/\//, "").toLowerCase();

/** A name as it is compared: nobody types the capitals, spaces and dashes of a name for sure. */
export const folded = (name: string): string => name.toLowerCase().replace(/[\s_-]/g, "");

/** The hubs that `word` can mean. */
function meant(hubs: Hub[], word: string): Hub[] {
  const byAddress = hubs.filter((h) => hostOf(h) === word.toLowerCase());
  if (byAddress.length > 0) return byAddress;
  return hubs.filter((h) => folded(told(h, "LUNAFOLD_WORKSPACE")) === folded(word) && folded(word) !== "");
}

/** One hub in a list, with its command: by its address where two have one name. */
function entry(ctx: Ctx, hub: Hub, all: Hub[]): string {
  const twice = all.filter((h) => folded(nameOf(h)) === folded(nameOf(hub))).length > 1;
  return `${described(ctx, hub)}:\n\`npx lunafold join ${twice ? hostOf(hub) : joinWord(hub)}\``;
}

/** The hub to join. `word`: what was typed. */
export async function findHub(ctx: Ctx, word: string | undefined): Promise<Hub> {
  const { hubs: all, silent, filling } = await guarded(ctx, () => lookForHubs(ctx), "Looking for your hub");
  const hubs = all.filter((h) => !isOlder(h));
  const fits = word === undefined ? hubs : meant(hubs, word);
  const [hub] = fits;
  if (hub !== undefined && fits.length === 1) {
    // A setup of its own that was cut can have made it: it is whole, and uninstall gives no line that deletes it.
    uploadEnded(ctx.state, hub.account.id, hub.name);
    return hub;
  }

  const where = ctx.session.cloudflareGuess === undefined ? "This Cloudflare account has" : "Your Cloudflare accounts have";
  const unsaid = silent.find((name) => OUR_NAME.test(name));
  if (hub === undefined && unsaid !== undefined) {
    throw new SetupError("hub_unknown", `Cloudflare did not say what ${unsaid} in your account is.`, "run the same command again.", {
      why: "it may be the hub you mean.",
    });
  }
  const [empty] = filling;
  if (hub === undefined && empty !== undefined) throw beingFilled(empty);
  const [first] = hubs;
  const [older] = [...(word === undefined ? [] : meant(all, word)), ...(first === undefined ? all : [])];
  if (hub === undefined && older !== undefined) throw olderHub(ctx, older, first);
  if (first === undefined) {
    throw new SetupError(
      "hub_not_found",
      `${where} no hub yet.`,
      "make one on this computer: `npx lunafold init`\nIs it in another account? Run the same command with `--account-id <id>`.",
    );
  }
  const none = `There is no ${oneLine(word ?? "")} in ${ctx.session.cloudflareGuess === undefined ? "this account" : "your accounts"}.`;
  if (hub === undefined && hubs.length === 1) {
    throw new SetupError("hub_not_found", `${none} There is ${described(ctx, first)}.`, `add this computer to it: \`npx lunafold join ${joinWord(first)}\``);
  }
  const list = hub === undefined ? hubs : fits;
  const what = hub === undefined ? `${none} There are ${hubs.length} hubs.` : `${where} ${list.length} hubs${word === undefined ? "" : ` named ${oneLine(word)}`}.`;
  throw new SetupError("hub_ambiguous", what, ["say which one:", ...list.map((h) => entry(ctx, h, list))].join("\n"));
}
