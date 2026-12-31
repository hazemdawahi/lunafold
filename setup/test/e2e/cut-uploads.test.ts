// What a first upload that was cut leaves in the account, and what this computer still knows of it (config.md §7): its own
// name stops none of its runs, a drawn one is filled by the next setup, and uninstall names each that is left.
import { describe, expect, it } from "vitest";
import type { Io } from "../../src/io/types.ts";
import type { SetupState } from "../../src/state.ts";
import { ACCOUNT_ID } from "../helpers/fake-cloud.ts";
import { HOME, World } from "../helpers/world.ts";
import { JoinWorld } from "../join/world.ts";

const WORK = { id: "b".repeat(32), name: "Work" };
const MINE = { id: ACCOUNT_ID, name: "Owner's Account" };
/** The hub that another computer made. */
const THEIRS = "lunafold-k3x9a2";

/** One computer for both: `init` meets the hub that it makes itself, `join` the one that another computer made. */
class Computer extends JoinWorld {
  private joins = false;
  override io(): Io {
    return this.joins ? super.io() : World.prototype.io.call(this);
  }
  override async join(...args: Parameters<JoinWorld["join"]>): Promise<number | null> {
    this.joins = true;
    try {
      return await super.join(...args);
    } finally {
      this.joins = false;
    }
  }

  /** What the record keeps of uploads that were cut. */
  get begun(): SetupState["begun"] {
    return (this.state() as unknown as SetupState).begun;
  }
  /** All that `uninstall` says. */
  async taken(...args: string[]): Promise<string> {
    const from = this.out.length;
    await this.uninstall(args);
    return this.out.slice(from).join("\n");
  }
}

const cutWords = (name: string, account = ACCOUNT_ID): string =>
  "The upload of your hub was cut. Its name can still be in your Cloudflare account. If no other computer uses it, delete it:\n" +
  "Cloudflare asks you to sign in again for it. It may warn of containers: Lunafold made none.\n" +
  `  CLOUDFLARE_ACCOUNT_ID=${account} \\\n    npx wrangler delete --name ${name}`;
const typedWords = (name: string): string =>
  `The upload of your hub was cut. The name ${name} can still be in your Cloudflare account. Look at what it is before you delete it.`;
const count = (text: string, part: string): number => text.split(part).length - 1;

/** `init` was cut in its upload half a minute ago: Cloudflare has the name, with nothing in it. */
async function cut(...args: string[]): Promise<{ w: Computer; name: string }> {
  const w = new Computer();
  w.prompt.on(/^Remove /, true);
  w.cf.workers.clear();
  w.cf.emptyDeploys = 2;
  await expect(w.init(args)).rejects.toMatchObject({ code: "wrangler_failed" });
  const name = w.hub;
  expect(w.worker(name).deploys).toBe(0);
  w.t += 30_000;
  return { w, name };
}

describe("after a first upload that was cut", () => {
  it("`join` here takes the name for no other computer's, and the next `init` fills it", async () => {
    const { w, name } = await cut();
    expect(await w.join([])).toBe(1);
    expect(w.said).toContain("This Cloudflare account has no hub yet.");
    expect(w.said).not.toContain("Another computer");
    expect((w.state() as unknown as SetupState).router).toBeUndefined();
    expect(await w.taken()).toContain(cutWords(name));
    await w.init();
    expect([w.hub, w.cf.workers.size, w.worker().deploys, w.begun]).toEqual([name, 1, 1, undefined]);
    const said = await w.taken();
    expect([count(said, "npx wrangler delete"), said.includes("was cut")]).toEqual([1, false]);
  });

  it.each([[[]], [["--purge"]]])("this computer joins the hub that another one made, and uninstall names what is left: %j", async (args) => {
    const { w, name } = await cut();
    w.put();
    await expect(w.init(["--plan", "free"])).rejects.toMatchObject({ code: "hub_exists" });
    expect(await w.join([])).toBe(0);
    const said = await w.taken(...args);
    expect(said).toContain("Your hub stays, with everything in it: this computer only joined it.");
    expect(said).toContain(cutWords(name));
    expect(said).not.toContain(THEIRS);
  });

  it("another account: `init` makes its hub there, and uninstall names each in its own account", async () => {
    const { w, name } = await cut();
    w.cf.accounts = [WORK];
    w.cf.elsewhere.set(WORK.id, new Map());
    // Cut there too. The next run looks into both accounts, and neither name is another computer's.
    w.cf.emptyDeploys = 0;
    w.cf.failDeploys = 2;
    await expect(w.init()).rejects.toMatchObject({ code: "wrangler_failed" });
    const there = w.hub;
    expect(there).not.toBe(name);
    expect(w.begun).toEqual([
      { name, accountId: ACCOUNT_ID },
      { name: there, accountId: WORK.id },
    ]);
    const both = await w.taken();
    expect(both).toContain(cutWords(name));
    expect(both).toContain(cutWords(there, WORK.id));
    w.cf.accounts = [WORK, MINE];
    await w.init();
    expect([w.hub, w.begun, (w.state() as unknown as SetupState).cloudflare?.accountId]).toEqual([there, [{ name, accountId: ACCOUNT_ID }], WORK.id]);
    const said = await w.taken();
    expect(said).toContain(`  CLOUDFLARE_ACCOUNT_ID=${WORK.id} \\\n    npx wrangler delete --name ${there}`);
    expect(said).toContain(cutWords(name));
    expect(count(said, "was cut")).toBe(1);
  });

  it("another name: it is no other computer's upload that this one waits for, and uninstall names both", async () => {
    const { w, name } = await cut();
    await w.init(["--worker-name", "my-hub"]);
    expect([w.hub, w.worker().deploys, w.begun]).toEqual(["my-hub", 1, [{ name, accountId: ACCOUNT_ID }]]);
    const said = await w.taken();
    expect(said).toContain(cutWords(name));
    expect(said).toContain("npx wrangler delete --name my-hub");
    // And once more, when nothing else is left to say.
    expect(await w.taken("--purge")).toContain(cutWords(name));
  });

  it("a name that `--worker-name` gave can be somebody else's by now: uninstall names it without the line that deletes it", async () => {
    const { w } = await cut("--worker-name", "my-hub");
    expect(w.begun).toEqual([{ name: "my-hub", accountId: ACCOUNT_ID, typed: true }]);
    const said = await w.taken();
    expect(said).toContain(typedWords("my-hub"));
    expect(said).not.toContain("wrangler delete");
    // The record of the hub is gone after a `join`: only who types the name again goes on with it.
    expect(await w.join([])).toBe(1);
    await w.init();
    expect(w.hub).toMatch(/^lunafold-/);
    expect(w.cf.workers.get("my-hub")?.deploys).toBe(0);
    expect(await w.taken()).toContain(typedWords("my-hub"));
  });

  it("a name that `--worker-name` gave was begun here in one account only: in another one it is somebody else's", async () => {
    const { w } = await cut("--worker-name", "my-hub");
    w.cf.accounts = [WORK];
    w.cf.elsewhere.set(WORK.id, new Map());
    w.cf.put("my-hub", {}, { deploys: 0, createdAt: w.t - 60_000 }, WORK.id);
    await expect(w.init(["--worker-name", "my-hub"])).rejects.toMatchObject({ code: "hub_filling" });
    expect(w.cf.elsewhere.get(WORK.id)?.get("my-hub")?.deploys).toBe(0);
  });

  it("`--new` fills its own name too, and draws another one when something is in it by now", async () => {
    const { w, name } = await cut();
    expect(await w.join([])).toBe(1);
    w.cf.put(name, { SOMEBODY: "else" });
    await w.init(["--new"]);
    expect([w.hub === name, w.cf.workers.get(name)?.config.vars]).toEqual([false, { SOMEBODY: "else" }]);
    const again = await cut();
    expect(await again.w.join([])).toBe(1);
    await again.w.init(["--new"]);
    expect([again.w.hub, again.w.cf.workers.size]).toEqual([again.name, 1]);
  });

  // The window was closed when the hub was whole, another computer took it back, and this one joins it.
  it("its hub was whole after all: once this computer has joined it, uninstall gives nobody the line that deletes it", async () => {
    const w = new Computer();
    w.prompt.on(/^Remove /, true);
    w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
    w.fs.writeSync(
      `${HOME}/.lunafold/setup-state.json`,
      JSON.stringify({ version: 1, setupVersion: w.version, done: {}, begun: [{ name: THEIRS, accountId: ACCOUNT_ID }] }),
      0o600,
    );
    expect(await w.join([])).toBe(0);
    expect(w.begun).toBeUndefined();
    const said = await w.taken();
    expect(said).toContain("this computer only joined it");
    expect(said).not.toMatch(/wrangler delete|was cut/);
  });

  it.each([[[]], [["--recover"]]])("its hub was whole after all: uninstall says when to leave it, and nothing more of it once `init` has found it: %j", async (args) => {
    const w = new Computer();
    w.prompt.on(/^Remove /, true);
    w.cf.workers.clear();
    w.cf.cutDeploys = 2;
    await expect(w.init()).rejects.toMatchObject({ code: "wrangler_failed" });
    expect(w.worker().deploys).toBeGreaterThan(0);
    expect(await w.taken()).toContain(cutWords(w.hub));
    // This run stops too, in the upload that brings its own version.
    w.cf.failDeploys = 2;
    await expect(w.init(args)).rejects.toMatchObject({ code: "wrangler_failed" });
    expect(w.begun).toBeUndefined();
    expect(await w.taken()).not.toContain("was cut");
  });
});
