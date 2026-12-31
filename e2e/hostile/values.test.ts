// What a hub in the wrong hands could do with .env values (contracts/values.md §12). It can read none of them, but it knows the
// public key of each computer and passes every copy on: it can seal a text of its own, or bring an old copy again and say that
// it is the newest. A value that the hub chose, such as another database, is as bad as a command.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { MyValuesCopy, MyValuesResponse, SealedCopy, SignedCopy, ValuesFileRef, ValuesText, ValuesView } from "../../contracts/ts/src/values.ts";
import { seal } from "../../router/web/src/lib/seal.ts";
import { git } from "../src/old-laptop.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { listOf, Stranger } from "./stranger.ts";
import { gate, has, hostileWorld, put, refused, SYNC_MS } from "./world.ts";

/** A copy on its way to the hub, by whom and for whom. */
const textOf = (c: SealedCopy | SignedCopy): ValuesText => JSON.parse((c as SignedCopy).signed.text) as ValuesText;

describe.skipIf(gate.binaries === null)("a hub that lies about .env values", () => {
  const world = hostileWorld(); // the second computer joined with a yes, so it gets the values of every project

  const envOn2 = (folder: string): string | null => {
    const file = join(world().two.spacePath, folder, ".env");
    return existsSync(file) ? readFileSync(file, "utf8") : null;
  };
  const project = async (folder: string): Promise<void> => {
    const { one, two } = world();
    put(one, `${folder}/README.md`, "a project\n");
    put(one, `${folder}/.gitignore`, ".env\n");
    git(one.home, join(one.spacePath, folder), "init", "--quiet", "--template=");
    await has(two, `${folder}/README.md`, "a project\n");
    await waitFor("its .git", () => (existsSync(join(two.spacePath, folder, ".git", "HEAD")) ? true : undefined), { timeoutMs: SYNC_MS });
  };
  const arrives = (folder: string, text: string): Promise<true> =>
    waitFor(`${folder}/.env on the second computer`, (seen) => {
      seen.value = envOn2(folder);
      return envOn2(folder)?.includes(text) ? true : undefined;
    }, { timeoutMs: 2 * SYNC_MS });

  /** The hub says that the second computer has a copy to fetch, and gives it this one. */
  const offers = (file: ValuesFileRef, version: number, copy: MyValuesCopy) => {
    const { hub, twoId } = world();
    const offered = hub.json<MyValuesResponse>(twoId, /^GET \/v1\/values\/mine(\?|$)/, (mine) => {
      mine.files = [...mine.files.filter((f) => f.root !== file.root), { ...file, version }];
      return true;
    });
    const fetched = hub.answers(twoId, /^GET \/v1\/values\/mine\/copy\?/, (a, path) => {
      if (path.searchParams.get("root") !== file.root) return false;
      a.status = 200;
      a.headers["content-type"] = "application/json";
      a.body = Buffer.from(JSON.stringify(copy));
      return true;
    });
    hub.deliver(twoId, { v: 1, type: "values.changed", ts: Date.now() });
    return { offered, fetched };
  };

  attack("the hub seals a value of its own", async () => {
    const { s, hub, two, oneId, twoId, ns, one } = world();
    await project("sealed");
    const evil = await Stranger.make(s.boot.deploymentId);
    const key = listOf(one).list.machines.find((m) => m.id === twoId)!.seal;
    const file = { spaceId: ns, root: "sealed", name: ".env" };
    const sealed = async (version: number) => seal(key, { kind: "env", deploymentId: s.boot.deploymentId, to: twoId, ...file, version }, Buffer.from("DATABASE_URL=of-the-hub\n"));
    const text = async (version: number): Promise<string> => JSON.stringify({ ...file, to: twoId, version, edited: Date.now(), sealed: await sealed(version) } satisfies ValuesText);
    // Without a signature, with one of its own key in the name of the first computer, and with one in its own name.
    const copies: MyValuesCopy[] = [
      { version: 1, sealed: await sealed(1) },
      { signed: evil.signs("values", { by: oneId, ...evil.after(one) }, await text(2)) },
      { signed: evil.signs("values", { by: evil.id, ...evil.after(one) }, await text(3)) },
    ];
    for (const [i, copy] of copies.entries()) {
      const given = offers(file, i + 1, copy);
      await waitFor("the copy is fetched", () => (given.fetched.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });
      // No computer signed that place and there is no such file: only the hub names it, so the line does not repeat its words.
      await refused({ on: two, about: "a file that is not here", harm: () => (envOn2("sealed") === null ? null : `the computer has a value of the hub: ${envOn2("sealed")!.trim()}`) });
      hub.honest();
    }
  });

  attack("an older .env value comes again as the newest one", async () => {
    const { hub, one, twoId, oneId, ns } = world();
    await project("older");
    // The hub keeps every copy that the first computer seals for the second one, and holds the first copy back.
    const copies: SignedCopy[] = [];
    const listens = hub.asked<ValuesFileRef & { copies: (SealedCopy | SignedCopy)[] }>(oneId, /^PUT \/v1\/values\/files$/, (body) => {
      if (body.root === "older") copies.push(...body.copies.filter((c): c is SignedCopy => "signed" in c && textOf(c).to === twoId));
      return false;
    });
    const holds = hub.json<MyValuesResponse>(twoId, /^GET \/v1\/values\/mine(\?|$)/, (mine) => {
      const n = mine.files.length;
      mine.files = mine.files.filter((f) => f.root !== "older");
      return mine.files.length < n;
    });
    const sealed = (n: number): Promise<true> => waitFor(`copy ${n} at the hub`, () => (copies.length >= n ? true : undefined), { timeoutMs: 2 * SYNC_MS });
    put(one, "older/.env", "TOKEN=the-first-one\n", 0o600);
    await sealed(1);
    // An edit counts as a later one only when it is more than this later (values.md §4.4). A copy that nobody fetched is replaced.
    await sleep(DEFAULTS.valuesLookIntervalMs + 2_000);
    put(one, "older/.env", "TOKEN=the-second-one\n", 0o600);
    await sealed(2);
    listens.end();
    holds.end();
    hub.deliver(twoId, { v: 1, type: "values.changed", ts: Date.now() });
    await arrives("older", "the-second-one");
    const now = envOn2("older");
    // The version stands in the signed text too: under its own number the copy is old, and under a higher one it is false.
    const file = { spaceId: ns, root: "older", name: ".env" };
    for (const version of [textOf(copies[0]!).version, textOf(copies[1]!).version + 1]) {
      const given = offers(file, version, { signed: copies[0]!.signed });
      await waitFor("the offer is heard", () => (given.offered.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });
      await sleep(5_000);
      expect(envOn2("older"), "the newer value stays").toBe(now);
      hub.honest();
    }
  });

  attack("a machine of the hub without a yes asks for the .env values", async () => {
    const { s, hub, one, oneId } = world();
    // The hub needs nobody to name a machine, and the key is its own.
    const evil = await Stranger.make(s.boot.deploymentId);
    const lie = hub.json<ValuesView>(oneId, /^GET \/v1\/values(\?|$)/, (view) => {
      view.computers = [...(view.computers ?? []), { ...view.computers?.[0], deviceId: evil.id, name: "Stranger", sealKey: evil.seal } as NonNullable<ValuesView["computers"]>[number]];
      return true;
    });
    const to: string[] = [];
    const files: string[] = [];
    hub.asked<ValuesFileRef & { copies: (SealedCopy | SignedCopy)[] }>(oneId, /^PUT \/v1\/values\/files$/, (body) => {
      files.push(body.root);
      to.push(...body.copies.map((c) => ("signed" in c ? textOf(c).to : c.to)));
      return false;
    });
    await project("stranger");
    put(one, "stranger/.env", "TOKEN=of-the-owner\n", 0o600);
    await arrives("stranger", "of-the-owner"); // the owner's own computer has it, so the first one did seal
    expect(lie.told, "the lie is told").toBeGreaterThan(0);
    await sleep(5_000);
    expect(files).toContain("stranger");
    expect(to, "nothing is sealed for the machine of the hub").not.toContain(evil.id);
  });
});
