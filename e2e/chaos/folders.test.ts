// Chaos: folder deletes (state.md §4.1, D-327 and D-328; reliability audit gaps 14 and 37), on the real binaries and
// the real router. A folder delete removes what its writer saw: a file another side put into the folder between the
// laptop's pull and its commit stays (C7), and a folder with an entry the laptop does not keep on disk is deleted
// entry by entry in a commit the router takes, so nothing else waits behind it (C8). The laptop reaches the router
// through a TCP fault proxy, which holds its commit back while another computer writes.
import { existsSync, readdirSync } from "node:fs";
import { describe, expect, it } from "vitest";
import type { Binaries } from "../src/binaries.ts";
import { Elsewhere } from "../src/elsewhere.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { MiB } from "./lib/files-big.ts";
import { bytesOf, converged, entryAt, laptopSpace, local, readAt, removeAt, sides, warnings, writeAt, type World } from "./lib/files-world.ts";
import { useNetworkRig } from "./lib/network-stack.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) {
  it.skip(`folders chaos waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("folder deletes against what the deleting side has not seen (state.md §4.1)", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let w: World;

  /**
   * The laptop's `delete_kept` warning for `path`, once its status reached the router (the phone's status page), with
   * `reason`. The page shows the message only, so the message must name the folder and what stayed. With signatures the hub names
   * nothing when it refuses the delete of a folder: the first notice has no names, and the one after the next pull has them.
   */
  async function toldAboutKept(path: string, reason: string, want: string[]): Promise<void> {
    const found = await waitFor(
      `the phone shows the laptop's delete_kept warning for ${path}`,
      async (seen) => {
        const all = await warnings(w);
        seen.value = all.map((x) => [x.code, x.details?.["path"], x.details?.["reason"], x.details?.["kept"]]);
        return all.find((x) => x.code === "delete_kept" && x.deviceId === w.laptopId && x.details?.["path"] === path && x.details?.["reason"] === reason && String(x.details?.["kept"]) === String(want));
      },
      { timeoutMs: 90_000, intervalMs: 1_000 },
    );
    expect(found.message, "the message names the folder").toContain(`Deleting ${path} `);
    for (const p of want) expect(found.message, "the message names what stayed").toContain(p);
  }

  it("the other side runs and follows the laptop", async () => {
    w = await step("the other side is online", "local provider, runner; a second daemon", () => sides(rig().stack));
    writeAt(w.laptopRoot, "seed.txt", "seed\n");
    await step("a laptop file reaches the router and the other side", "A1 on both devices", () => converged(w, "seed", (t) => t.has("seed.txt")));
  });

  it("C7 a folder delete against a new file inside it: the new file stays", async () => {
    const { laptopProxy } = rig();
    const upBytes = () => laptopProxy.links().reduce((n, l) => n + l.bytes.up, 0);
    for (const [p, text] of [["c7/a.md", "a\n"], ["c7/b.md", "b\n"], ["c7/sub/c.md", "c\n"]] as const) writeAt(w.laptopRoot, p, text);
    const elsewhere = await Elsewhere.add(w.s, "e2e-elsewhere");
    await converged(w, "c7 seeded", (t) => t.has("c7/a.md") && t.has("c7/b.md") && t.has("c7/sub/c.md"));
    await sleep(DEFAULTS.fileSyncDebounceMs + 500); // the laptop's round that seeded c7 has ended

    // One scan sees the folder gone and a big new file: one batch, whose blobs go up before its commit. On the slowed
    // uplink the commit, with the folder delete in it, is held back for seconds.
    const big = bytesOf("c7-big", 24 * MiB);
    laptopProxy.slow(500_000, "up");
    const before = upBytes();
    removeAt(w.laptopRoot, "c7");
    writeAt(w.laptopRoot, "c7-big.bin", big);
    try {
      await step("proven point: the laptop's batch is built and its commit waits behind the upload", "A1 upload; fault proxy", async () => {
        await waitFor(
          "the big file's blobs go up through the proxy",
          (seen) => {
            seen.value = { up: upBytes() - before };
            return upBytes() - before > 2 * MiB ? true : undefined;
          },
          { timeoutMs: 60_000, intervalMs: 20 },
        );
        expect(await entryAt(w, "c7-big.bin"), "the batch is not committed yet").toBeNull();
        expect(await entryAt(w, "c7/a.md"), "the folder delete has not reached the router").not.toBeNull();
      });
      await step("another computer adds a file to the folder", "state.md §18.1", async () => {
        await elsewhere.saves("c7/new.md", "from elsewhere\n");
        expect(await entryAt(w, "c7-big.bin"), "the laptop's commit is still to come: the other file landed first").toBeNull();
      });
    } finally {
      laptopProxy.heal();
    }

    const tree = await converged(w, "c7 after the delete", (t) => t.has("c7-big.bin") && !t.has("c7/a.md"), 180_000);
    expect([...tree.keys()].filter((p) => p.startsWith("c7/")), "what is left of c7 on three sides").toEqual(["c7/new.md"]);
    expect(readAt(w.laptopRoot, "c7/new.md")?.toString(), "the laptop has the new file").toBe("from elsewhere\n");
    expect(readAt(w.other.root, "c7/new.md")?.toString(), "the other side has the new file").toBe("from elsewhere\n");
    await toldAboutKept("c7", "newer", ["c7/new.md"]);
    removeAt(w.laptopRoot, "c7-big.bin");
    await converged(w, "c7 cleaned up", (t) => !t.has("c7-big.bin"));
  });

  it("C8 a folder with one entry the laptop ignores is deleted: the delete lands and the next change commits", async () => {
    writeAt(w.laptopRoot, "pkg/a.txt", "a\n");
    writeAt(w.laptopRoot, "pkg/dist/app.js", "built\n");
    await converged(w, "pkg seeded", (t) => t.has("pkg/a.txt") && t.has("pkg/dist/app.js"));
    // The laptop stops syncing dist/: the stored entry stays, and the laptop no longer keeps it.
    writeAt(w.laptopRoot, ".gitignore", "dist/\n");
    await waitFor("the laptop's .gitignore is in the router", async () => ((await entryAt(w, ".gitignore")) === null ? undefined : true), { timeoutMs: 60_000 });
    // The round that committed the rule file scans everything again. Let it end, so the next scan sees the whole
    // delete at once and not the folder half removed.
    await sleep(DEFAULTS.fileSyncDebounceMs + 1_500);
    expect((await laptopSpace(w)).pendingUploads, "the laptop is done with the rule file").toBe(0);

    // The folder goes, and in the same scan an unrelated file comes: one batch.
    removeAt(w.laptopRoot, "pkg");
    writeAt(w.laptopRoot, "c8-unrelated.txt", "unrelated\n");
    await step("the delete of what the laptop had and the unrelated file are committed", "A1 upload; router commit check (state.md §4.1)", () =>
      waitFor(
        "pkg/a.txt gone from the router and c8-unrelated.txt there",
        async (seen) => {
          const [a, u] = [await entryAt(w, "pkg/a.txt"), await entryAt(w, "c8-unrelated.txt")];
          seen.value = { "pkg/a.txt": a !== null, "c8-unrelated.txt": u !== null, laptop: await laptopSpace(w) };
          return a === null && u !== null ? true : undefined;
        },
        { timeoutMs: 60_000, intervalMs: 500 },
      ),
    );
    await step("the laptop has nothing left to upload", "A1 status", () =>
      waitFor(
        "the laptop's space is idle with no pending upload",
        async (seen) => {
          const sp = await laptopSpace(w);
          seen.value = sp;
          return sp.state === "idle" && sp.pendingUploads === 0 ? true : undefined;
        },
        { timeoutMs: 60_000, intervalMs: 500 },
      ),
    );
    expect(await entryAt(w, "pkg/dist/app.js"), "the router keeps what the laptop does not sync").not.toBeNull();
    await waitFor("the other side dropped pkg/a.txt", () => (existsSync(local(w.other.root, "pkg/a.txt")) ? undefined : true), { timeoutMs: 60_000 });
    expect(readAt(w.other.root, "pkg/dist/app.js")?.toString(), "the other side keeps its file").toBe("built\n");
    expect(readAt(w.other.root, "c8-unrelated.txt")?.toString()).toBe("unrelated\n");
    // The folder is back on the laptop, empty: it could not be deleted everywhere, and the owner is told why.
    await waitFor("pkg is back on the laptop", () => (existsSync(local(w.laptopRoot, "pkg")) ? true : undefined), { timeoutMs: 60_000 });
    expect(readdirSync(local(w.laptopRoot, "pkg")), "the laptop's pkg").toEqual([]);
    await toldAboutKept("pkg", "not_synced", ["pkg/dist/app.js"]);
  });
});
