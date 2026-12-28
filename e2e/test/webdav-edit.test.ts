// MUST (contracts/README.md §6.9): a phone edit over WebDAV lands on both devices. The phone (a WebDAV app with an
// app password) creates a file, edits a file the laptop wrote (GET, then PUT If-Match) and renames one; each change
// reaches the laptop's space folder and the cloud machine's space root. Each step names what it depends on.
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { expectNothingToResolve, localTree, routerTree, sha256, step, treeString, waitForSameFiles } from "../src/scenario.ts";
import { brings } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;

if (gate.binaries === null) {
  it.skip(`WebDAV edit waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("WebDAV edit from the phone lands on both devices", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("creates, edits and renames files over WebDAV; the laptop and the machine follow", async () => {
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
      await waitFor("the machine device is online", async () => ((await s.phone.devices()).find((d) => d.deviceId === s.machine.device.deviceId)?.presence === "online" ? true : undefined), {
        timeoutMs: 60_000,
      });
    });

    await step("a first command in the linked folder: from now on the server has everything", "server-projects.md §2", () => brings(laptop, ""));

    const laptopText = "written on the laptop\n";
    await step("a file the laptop writes reaches the router and the machine", "A1 sync on the laptop (upload) and the machine (materialize)", async () => {
      const p = join(laptop.spacePath, "notes", "laptop.md");
      mkdirSync(dirname(p), { recursive: true });
      writeFileSync(p, laptopText);
      await onBoth("notes/laptop.md on both devices", (t) => t.get("notes/laptop.md") === sha256(laptopText));
    });

    const phoneText = "written on the phone\n";
    await step("the phone creates a file over WebDAV; it lands on both devices", "router WebDAV PUT; sync.head to devices; A1 download", async () => {
      expect((await s.dav.put("notes/phone.md", phoneText, { ifNoneMatch: "*" })).status).toBe(201);
      await onBoth("notes/phone.md on both devices", (t) => t.get("notes/phone.md") === sha256(phoneText));
    });

    const edited = "written on the laptop\nedited on the phone\n";
    await step("the phone edits the laptop's file (GET, then PUT If-Match); both devices get the edit", "R2 (WebDAV GET); router conditional PUT; A1", async () => {
      const got = await s.dav.get("notes/laptop.md");
      expect(got.status).toBe(200);
      expect(got.body.toString()).toBe(laptopText);
      const put = await s.dav.put("notes/laptop.md", edited, { ifMatch: got.etag ?? "" });
      expect([200, 204]).toContain(put.status);
      await onBoth("the edit on both devices", (t) => t.get("notes/laptop.md") === sha256(edited));
    });

    await step("the phone renames a file (MOVE); both devices follow", "router WebDAV MOVE (one commit: delete + put movedFrom); A1 applies moves", async () => {
      expect(await s.dav.move("notes/phone.md", "notes/renamed.md", { overwrite: false })).toBe(201);
      await onBoth("the rename on both devices", (t) => !t.has("notes/phone.md") && t.get("notes/renamed.md") === sha256(phoneText));
    });

    await step("files match on the laptop, the machine and the router", "A1 on both devices; router index", async () => {
      const files = await waitForSameFiles({ laptop: laptop.spacePath, machine: machineRoot }, s.phone, s.spaceNs, SYNC_MS);
      expect([...files.keys()].sort()).toEqual(["notes/laptop.md", "notes/renamed.md"]);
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
