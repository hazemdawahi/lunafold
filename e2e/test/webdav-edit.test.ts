// A file app over WebDAV (contracts/webdav.md). Once there is a list of machines nobody without a key changes a file: the app
// finds nothing at its address, and both devices keep what they have (§13). At a hub that has no list yet it creates a file,
// edits one (GET, then PUT If-Match) and renames one.
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { expectNothingToResolve, localTree, routerTree, sha256, step, treeString, waitForSameFiles } from "../src/scenario.ts";
import { serverIsUp } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;

if (gate.binaries === null) {
  it.skip(`WebDAV edit waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("WebDAV beside a list of machines", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("changes no file, and the laptop and the machine go on", async () => {
    const s = stack();
    const laptop = s.laptop;
    const runner = s.runner;
    const stubs = s.stubs;
    if (laptop === null || runner === null || stubs === null) throw new Error("the stack has no devices");
    const machineRoot = runner.spaceRoot(s.space.davName);
    const onBoth = (what: string, ok: (tree: Map<string, string>) => boolean) =>
      waitFor(
        what,
        (seen) => {
          const l = localTree(laptop.spacePath);
          const m = localTree(machineRoot);
          seen.value = { laptop: treeString(l), machine: treeString(m) };
          return ok(l) && ok(m) ? true : undefined;
        },
        { timeoutMs: SYNC_MS, intervalMs: 250 },
      );

    await step("the cloud machine runs and is online", "R1 (provider factory), local provider server, N2 and N4 (runner), machine token (machine.md §5)", async () => {
      const res = await s.phone.machineAction("start");
      expect(res.status).toBe(202);
      await serverIsUp(s); // online is less: a server that starts connects twice, and takes no command before it is ready
    });

    await step("the server is up: it has everything from now on, without a command", "whole-folder.md §1", () => serverIsUp(s));

    const laptopText = "written on the laptop\n";
    await step("a file the laptop writes reaches the router and the machine", "A1 sync on the laptop (upload) and the machine (materialize)", async () => {
      const p = join(laptop.spacePath, "notes", "laptop.md");
      mkdirSync(dirname(p), { recursive: true });
      writeFileSync(p, laptopText);
      await onBoth("notes/laptop.md on both devices", (t) => t.get("notes/laptop.md") === sha256(laptopText));
    });

    await step("the phone creates, reads, edits, renames and deletes nothing", "webdav.md §13", async () => {
      const said = [
        (await s.dav.put("notes/phone.md", "written on the phone\n", { ifNoneMatch: "*" })).status,
        (await s.dav.get("notes/laptop.md")).status,
        (await s.dav.put("notes/laptop.md", "edited on the phone\n")).status,
        await s.dav.move("notes/laptop.md", "notes/renamed.md", { overwrite: false }),
        await s.dav.delete("notes/laptop.md"),
      ];
      expect(said).toEqual([404, 404, 404, 404, 404]);
      writeFileSync(join(laptop.spacePath, "notes", "after.md"), "written after it\n");
      await onBoth("the laptop's next file on both devices", (t) => t.get("notes/after.md") === sha256("written after it\n"));
    });

    await step("files match on the laptop, the machine and the router", "A1 on both devices; router index", async () => {
      const files = await waitForSameFiles({ laptop: laptop.spacePath, machine: machineRoot }, s.phone, s.spaceNs, SYNC_MS);
      expect([...files.keys()].sort()).toEqual(["notes/after.md", "notes/laptop.md"]);
      expect(files.get("notes/laptop.md")).toBe(sha256(laptopText));
    });

    await step("nothing to resolve on the clean path: no conflict copies, conflict branches, guards or conflict warnings", "A1 conflict handling (state.md §8); router conditional writes and guards (files-api.md §8.8)", async () => {
      const daemon = await laptop.control.status();
      await expectNothingToResolve(
        s.phone,
        { space: s.spaceNs, agent: "agt_claude", deviceToken: laptop.deviceToken() },
        [localTree(laptop.spacePath), localTree(machineRoot), await routerTree(s.phone, s.spaceNs)],
        daemon.guards,
      );
    });

    await step("no agent tools were installed", "N4; stand-ins on PATH", async () => {
      expect(stubs.calls().filter((c) => c.tool === "npm" && /\binstall\b/.test(c.args))).toEqual([]);
    });
  });
});

describe("WebDAV at a hub without a list", () => {
  const stack = useStack(() => startStack({ env }));

  it("creates, edits and renames files", async () => {
    const s = stack();
    expect(await s.dav.mkcol("notes")).toBe(201);
    expect((await s.dav.put("notes/phone.md", "written on the phone\n", { ifNoneMatch: "*" })).status).toBe(201);
    const got = await s.dav.get("notes/phone.md");
    expect([got.status, got.body.toString()]).toEqual([200, "written on the phone\n"]);
    expect([200, 204]).toContain((await s.dav.put("notes/phone.md", "edited on the phone\n", { ifMatch: got.etag ?? "" })).status);
    expect(await s.dav.move("notes/phone.md", "notes/renamed.md", { overwrite: false })).toBe(201);
    expect(await routerTree(s.phone, s.spaceNs)).toEqual(new Map([["notes/renamed.md", sha256("edited on the phone\n")]]));
  });
});
