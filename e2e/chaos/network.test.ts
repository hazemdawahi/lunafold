// Chaos: network faults (docs/PLAN.md "Chaos test", agent 2; docs/chaos/chaos-network.md). The laptop and the runner
// reach the router through TCP fault proxies (chaos/lib/proxy.ts); the laptop's test hook /v1/test/network cuts its
// network as a whole. Each scenario waits for a proven point (a turn running, an upload in flight, …), injects the
// fault, checks it landed there, and checks the invariants after recovery: no lost or partial file, every event once
// and in order on every side, one runner, convergence.
import { randomBytes } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import type { Binaries } from "../src/binaries.ts";
import { harnessEnv } from "../src/paths.ts";
import type { CanonicalEvent } from "../src/phone.ts";
import { agentText, continueOnMachine, findTranscript, localTree, renderMap, routerTree, sameTree, sha256, step, treeString, unmatchedViewerPrompts, waitForSameFiles } from "../src/scenario.ts";
import type { Stack } from "../src/stack.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { deliveredSeqs, expectContiguousSeqs, expectNoDuplicateInserts, expectPromptsRanOnce, expectRenderIsTranscript, expectViewerSawLogOnce, turnSpans } from "./lib/network-checks.ts";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { idempotencyKey } from "../src/http.ts";
import { Viewer } from "../src/viewer.ts";
import { DavClient } from "../src/webdav.ts";
import { createSessionOn, KeptConnection, lastContiguousSeq, OFFLINE_AFTER_MS, promptVia, useNetworkRig, viewerVia, waitSession, waitTurnEnded, waitTurnStarted } from "./lib/network-stack.ts";
import { expectCleanFor, localUnder, makeWorld, tickName, ticksIn, ticksPrompt, writesIn } from "./lib/power-world.ts";
import type { LinkInfo } from "./lib/proxy.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;

if (gate.binaries === null) {
  it.skip(`chaos network waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("chaos network: the laptop's link to the router", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let sessionId = "";
  const prompts: string[] = [];

  /** Laptop folder and router hold the same files (the machine is not running in these scenarios). */
  async function laptopAndRouterAgree(): Promise<Map<string, string>> {
    const { stack: s } = rig();
    const laptop = s.laptop;
    if (laptop === null) throw new Error("no laptop");
    return waitFor(
      "the same files on the laptop and the router",
      async (seen) => {
        const r = await routerTree(s.phone, s.spaceNs);
        const l = localTree(laptop.spacePath);
        seen.value = { router: treeString(r), laptop: treeString(l) };
        return sameTree(r, l) ? r : undefined;
      },
      { timeoutMs: SYNC_MS, intervalMs: 500 },
    );
  }

  /** Everything the phone sees of the session is the laptop's transcript, once and in order. */
  async function expectSessionLogClean(): Promise<CanonicalEvent[]> {
    const { stack: s } = rig();
    const laptop = s.laptop;
    if (laptop === null) throw new Error("no laptop");
    const transcript = findTranscript(laptop.claudeConfigDir, sessionId);
    expect(transcript, "the laptop's transcript").not.toBeNull();
    // The tailer sends a turn's records after the turn (transcriptSyncDebounceMs): wait until the router has them all.
    const events = await waitFor(
      "the router holds every transcript record",
      async (seen) => {
        const evs = await s.phone.allEvents(sessionId);
        try {
          expectRenderIsTranscript(evs, transcript as string);
          return evs;
        } catch (err) {
          seen.value = (err as Error).message.slice(0, 500);
          return undefined;
        }
      },
      { timeoutMs: 45_000, intervalMs: 500 },
    );
    expectContiguousSeqs(events);
    expectNoDuplicateInserts(events);
    turnSpans(events);
    expectPromptsRanOnce(events, prompts);
    const v = s.viewers[0];
    if (v === undefined) throw new Error("no viewer");
    await waitFor("the viewer has every event", () => (v.sessionEvents(sessionId).length >= events.length ? true : undefined), { timeoutMs: 30_000 });
    expectViewerSawLogOnce(v, sessionId, events);
    return events;
  }

  /** Prompts the session and waits until the turn runs on the laptop and wrote its first file. */
  async function startLaptopTurn(text: string, firstFile: string): Promise<{ promptId: string; turnId: string; epoch: number }> {
    const { stack: s } = rig();
    const laptop = s.laptop;
    if (laptop === null) throw new Error("no laptop");
    const laptopId = s.boot.laptop.device.deviceId;
    const { prompt } = await s.phone.prompt(sessionId, text);
    prompts.push(prompt.promptId);
    const started = await waitTurnStarted(s.phone, sessionId, prompt.promptId);
    expect(started.deviceId, "the turn runs on the laptop").toBe(laptopId);
    await waitFor("the turn wrote its first file on the laptop", () => (localTree(laptop.spacePath).has(firstFile) ? true : undefined), { timeoutMs: 30_000, intervalMs: 50 });
    const ss = await s.phone.session(sessionId);
    expect([ss.state, ss.runnerDeviceId], "the turn is running on the laptop").toEqual(["running", laptopId]);
    return { promptId: prompt.promptId, turnId: String(started.data.turnId), epoch: Number(started.epoch) };
  }

  it("setup: the phone starts a session on the laptop", async () => {
    const { stack: s } = rig();
    const laptopId = s.boot.laptop.device.deviceId;
    await s.viewer(["sessions", "status"]);
    await waitFor("laptop presence online", async () => ((await s.phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), { timeoutMs: 30_000 });
    sessionId = await createSessionOn(s.phone, s.space.spaceId, "fake:write notes/start.md the session starts\nfake:echo ready", laptopId);
    await s.viewers[0]?.subscribeSession(sessionId, 0);
  });

  it("N1: the laptop loses its network for 5 s mid-turn; it costs only delay", async () => {
    const { stack: s } = rig();
    const laptop = s.laptop;
    const provider = s.provider;
    if (laptop === null || provider === null) throw new Error("no laptop");
    const laptopId = s.boot.laptop.device.deviceId;
    const turn = await step("a turn runs on the laptop", "daemon, fake agent", () =>
      startLaptopTurn("fake:write notes/n1-before.md before the drop\nfake:sleep 8000\nfake:write notes/n1-after.md after the drop\nfake:echo n1 done", "notes/n1-before.md"),
    );
    const cutAt = await step("the network goes off mid-turn for 5 s (test hook)", "A3 test hook /v1/test/network (N7)", async () => {
      expect(localTree(laptop.spacePath).has("notes/n1-after.md"), "the turn has not reached its last write").toBe(false);
      const at = Date.now();
      await laptop.control.network(false);
      await waitFor("the daemon sees the router gone", async () => ((await laptop.control.status()).router.connected ? undefined : true), { timeoutMs: 5_000, intervalMs: 100 });
      await sleep(Math.max(0, at + 5_000 - Date.now()));
      await laptop.control.network(true);
      return at;
    });
    await step("the turn ends on the laptop under the same lease", "modes.md §5.5 (lease kept), handoff.md §9 row 4", async () => {
      const ended = await waitTurnEnded(s.phone, sessionId, turn.turnId);
      expect([ended.deviceId, ended.data.stopReason, Number(ended.epoch)]).toEqual([laptopId, "end_turn", turn.epoch]);
      // The fault landed mid-turn: the turn's last write happened after the network went off.
      expect(statSync(join(laptop.spacePath, "notes/n1-after.md")).mtimeMs).toBeGreaterThan(cutAt);
      const events = await s.phone.allEvents(sessionId);
      const startSeq = events.find((e) => e.type === "turn.started" && e.data.turnId === turn.turnId)?.seq ?? 0;
      expect(events.filter((e) => e.type === "handoff" && e.seq > startSeq), "no handoff").toEqual([]);
      expect(provider.requests.filter((r) => r.path === "/start"), "the machine was never started").toEqual([]);
      const status = await laptop.control.status();
      expect(status.leases.find((l) => l.sessionId === sessionId)?.epoch, "the laptop kept its lease").toBe(turn.epoch);
      const ss = await s.phone.session(sessionId);
      expect([ss.epoch, ss.lastHolderDeviceId], "the router kept the laptop's lease").toEqual([turn.epoch, laptopId]);
    });
    await step("files and events converge with nothing lost or doubled", "A1 sync retry, A2 tailer, router events", async () => {
      const files = await laptopAndRouterAgree();
      expect([...files.keys()].filter((p) => p.startsWith("notes/n1-")).sort()).toEqual(["notes/n1-after.md", "notes/n1-before.md"]);
      await expectSessionLogClean();
    });
  });

  it("N3: the laptop's connections are reset (RST) mid-turn; it reconnects and the turn goes on", async () => {
    const { stack: s, laptopProxy } = rig();
    const laptop = s.laptop;
    if (laptop === null) throw new Error("no laptop");
    const laptopId = s.boot.laptop.device.deviceId;
    const turn = await step("a streaming turn runs on the laptop", "daemon, fake agent", () =>
      startLaptopTurn("fake:write notes/n3-before.md before the reset\nfake:stream 24 250\nfake:write notes/n3-after.md after the reset\nfake:echo n3 done", "notes/n3-before.md"),
    );
    const resetAt = await step("every open link of the laptop gets an RST", "proxy", async () => {
      expect(localTree(laptop.spacePath).has("notes/n3-after.md"), "the turn has not reached its last write").toBe(false);
      const at = Date.now();
      const touched = laptopProxy.reset();
      expect(touched.length, "links reset").toBeGreaterThan(0);
      return at;
    });
    await step("the daemon reconnects through a new link", "wsclient reconnect (stream.md §4.3)", async () => {
      await waitFor(
        "a reconnect after the reset",
        async (seen) => {
          const st = await laptop.control.status();
          seen.value = st.router;
          return st.router.connected && (st.router.lastConnectedAt ?? 0) >= resetAt ? true : undefined;
        },
        { timeoutMs: 30_000, intervalMs: 100 },
      );
      expect(laptopProxy.links().some((l) => l.openedAt >= resetAt), "a new link after the reset").toBe(true);
    });
    await step("the turn's events in flight (the router stored them, its acks held on the way back), then an RST; the laptop re-sends them", "stream.md §4.1 (unacked → resend after reconnect), §8.5 dedupe", async () => {
      const head = (await s.phone.allEvents(sessionId)).at(-1)?.seq ?? 0;
      expect(laptopProxy.setFlow("down", { mode: "stall" }, { future: false }).length, "open links stalled router → laptop").toBeGreaterThan(0);
      // The tailer sends the turn's records at its end: the router stores them, the acks never reach the laptop.
      await waitFor("the router stored an event whose ack the laptop never got", async () => ((await s.phone.allEvents(sessionId)).some((e) => e.seq > head && e.deviceId === laptopId) ? true : undefined), { timeoutMs: 30_000, intervalMs: 100 });
      const at = Date.now();
      expect(laptopProxy.reset().length, "links reset").toBeGreaterThan(0);
      await waitFor("a reconnect after the second reset", async (seen) => {
        const st = await laptop.control.status();
        seen.value = st.router;
        return st.router.connected && (st.router.lastConnectedAt ?? 0) >= at ? true : undefined;
      }, { timeoutMs: 30_000, intervalMs: 100 });
    });
    await step("the turn ends on the laptop under the same lease", "welcome.leases confirms the lease (handoff.md §9)", async () => {
      const ended = await waitTurnEnded(s.phone, sessionId, turn.turnId);
      expect([ended.deviceId, ended.data.stopReason, Number(ended.epoch)]).toEqual([laptopId, "end_turn", turn.epoch]);
      expect(statSync(join(laptop.spacePath, "notes/n3-after.md")).mtimeMs).toBeGreaterThan(resetAt);
      const events = await s.phone.allEvents(sessionId);
      const startSeq = events.find((e) => e.type === "turn.started" && e.data.turnId === turn.turnId)?.seq ?? 0;
      expect(events.filter((e) => e.type === "handoff" && e.seq > startSeq), "no handoff").toEqual([]);
    });
    await step("files and events converge with nothing lost or doubled", "A1 sync retry, A2 tailer, router dedupe (stream.md §8.5)", async () => {
      const files = await laptopAndRouterAgree();
      expect([...files.keys()].filter((p) => p.startsWith("notes/n3-")).sort()).toEqual(["notes/n3-after.md", "notes/n3-before.md"]);
      await expectSessionLogClean();
    });
  });

  it("N4: the laptop's links go half-open (no FIN, no RST) mid-turn; the daemon notices by its timeouts and the turn goes on", async () => {
    const { stack: s, laptopProxy } = rig();
    const laptop = s.laptop;
    if (laptop === null) throw new Error("no laptop");
    const laptopId = s.boot.laptop.device.deviceId;
    const turn = await step("a turn runs on the laptop", "daemon, fake agent", () =>
      startLaptopTurn(
        "fake:write notes/n4-before.md before the half-open\nfake:sleep 4000\nfake:write notes/n4-during.md while half-open\nfake:sleep 36000\nfake:write notes/n4-after.md after the reconnect\nfake:echo n4 done",
        "notes/n4-before.md",
      ),
    );
    const cut = await step("every open link of the laptop goes half-open", "proxy", async () => {
      expect(localTree(laptop.spacePath).has("notes/n4-during.md"), "the turn has not reached its second write").toBe(false);
      const at = Date.now();
      const links = laptopProxy.halfOpen();
      expect(links.length, "half-open links").toBeGreaterThan(0);
      return { at, links };
    });
    const reconnectedAt = await step("the daemon notices without a FIN or RST and reconnects through a new link", "wsclient watchdog offlineAfterMs (stream.md §3), ackTimeoutMs (§4.1)", async () => {
      const at = await waitFor(
        "a reconnect after the half-open",
        async (seen) => {
          const st = await laptop.control.status();
          seen.value = st.router;
          return st.router.connected && (st.router.lastConnectedAt ?? 0) >= cut.at ? Date.now() : undefined;
        },
        { timeoutMs: 45_000, intervalMs: 250 },
      );
      // Only a timeout can have told it: no FIN or RST ever reached it on the half-open links.
      expect(at - cut.at, "noticed by a timeout, not a close").toBeGreaterThanOrEqual(10_000);
      for (const l of laptopProxy.links().filter((x) => cut.links.includes(x.id))) {
        expect(l.flow, `link ${l.id} stayed half-open`).toEqual({ up: "drop", down: "drop" });
      }
      return at;
    });
    await step("the turn ends on the laptop under the same lease", "lease kept: reconnect before the self-fence (modes.md §5.5)", async () => {
      const ended = await waitTurnEnded(s.phone, sessionId, turn.turnId, 60_000);
      expect([ended.deviceId, ended.data.stopReason, Number(ended.epoch)]).toEqual([laptopId, "end_turn", turn.epoch]);
      expect(statSync(join(laptop.spacePath, "notes/n4-after.md")).mtimeMs).toBeGreaterThan(reconnectedAt);
      const events = await s.phone.allEvents(sessionId);
      const startSeq = events.find((e) => e.type === "turn.started" && e.data.turnId === turn.turnId)?.seq ?? 0;
      expect(events.filter((e) => e.type === "handoff" && e.seq > startSeq), "no handoff").toEqual([]);
      const warnings = ((await s.phone.status()) as { warnings?: { code: string }[] }).warnings ?? [];
      expect(warnings.filter((w) => w.code === "duplicate_instance"), "the same instance reconnecting is no duplicate").toEqual([]);
    });
    await step("files and events converge with nothing lost or doubled", "A1, A2, router dedupe", async () => {
      const files = await laptopAndRouterAgree();
      expect([...files.keys()].filter((p) => p.startsWith("notes/n4-")).sort()).toEqual(["notes/n4-after.md", "notes/n4-before.md", "notes/n4-during.md"]);
      await expectSessionLogClean();
    });
  });

  it("N7: the laptop's link breaks mid-upload and mid-download; no partial file ever shows and the transfers finish", async () => {
    const { stack: s, laptopProxy } = rig();
    const laptop = s.laptop;
    if (laptop === null) throw new Error("no laptop");
    const upBytes = () => laptopProxy.links().reduce((n, l) => n + l.bytes.up, 0);
    const downBytes = () => laptopProxy.links().reduce((n, l) => n + l.bytes.down, 0);

    await step("upload: a 24 MB file is cut mid-upload by an RST", "A1 upload retry; router commit (files-api.md §5, §6)", async () => {
      const big = randomBytes(24 * 1024 * 1024);
      const hash = sha256(big);
      const path = "notes/n7-up.bin";
      laptopProxy.slow(4_000_000, "up");
      const before = upBytes();
      const seen = new RouterWatch(s, path);
      writeFileSync(join(laptop.spacePath, path), big);
      // In flight: the file's bytes are going up through the proxy.
      await waitFor(
        "the upload is in flight",
        (last) => {
          last.value = { up: upBytes() - before };
          return upBytes() - before > 4 * 1024 * 1024 ? true : undefined;
        },
        { timeoutMs: 30_000, intervalMs: 20 },
      );
      expect(seen.entries, "the router has nothing of the file yet").toEqual([]);
      const moving = (await laptop.control.status()).spaces[0];
      expect(moving?.state, "the state while the bytes go up").toBe("syncing");
      expect(moving?.pendingUploads, "files that go up").toBeGreaterThanOrEqual(1);
      const sent = upBytes() - before;
      expect(sent, "cut before the whole file went up").toBeLessThan(big.length);
      expect(laptopProxy.reset().length).toBeGreaterThan(0);
      laptopProxy.setFlow("both", { mode: "pass" });
      const final = await waitFor("the router has the whole file", async () => {
        const e = (await s.phone.tree(s.spaceNs)).get(path);
        return e !== undefined && e.size === big.length ? e : undefined;
      }, { timeoutMs: 120_000, intervalMs: 250 });
      seen.stop();
      expect(sha256(await s.phone.download(s.spaceNs, path)), "the router's copy").toBe(hash);
      expect(seen.entries.filter((e) => e.size !== big.length || e.contentId !== final.contentId), "partial versions the router showed").toEqual([]);
    });

    await step("download: a 12 MB file from the phone is cut mid-download by an RST", "A1 download retry (state.md §6), temp file + rename", async () => {
      const big = randomBytes(12 * 1024 * 1024);
      const hash = sha256(big);
      const path = "notes/n7-down.bin";
      laptopProxy.slow(1_500_000, "down");
      const before = downBytes();
      const put = await s.dav.put(path, big, { ifNoneMatch: "*" });
      expect(put.status).toBe(201);
      const partial: string[] = [];
      const local = join(laptop.spacePath, path);
      const watch = setInterval(() => {
        if (!existsSync(local)) return;
        const h = sha256(readFileSync(local));
        if (h !== hash) partial.push(`${statSync(local).size} bytes`);
      }, 100);
      try {
        await waitFor(
          "the download is in flight",
          async (last) => {
            const st = await laptop.control.status();
            last.value = { pending: st.spaces[0]?.pendingDownloads, down: downBytes() - before };
            return downBytes() - before > 3 * 1024 * 1024 ? true : undefined;
          },
          { timeoutMs: 30_000, intervalMs: 50 },
        );
        expect(existsSync(local), "the laptop does not have the file yet").toBe(false);
        const moving = (await laptop.control.status()).spaces[0];
        expect(moving?.state, "the state while the bytes come down").toBe("syncing");
        expect(moving?.pendingDownloads, "files that come down").toBeGreaterThanOrEqual(1);
        expect(laptopProxy.reset().length).toBeGreaterThan(0);
        laptopProxy.setFlow("both", { mode: "pass" });
        await waitFor("the laptop has the whole file", () => (existsSync(local) && sha256(readFileSync(local)) === hash ? true : undefined), { timeoutMs: 120_000, intervalMs: 250 });
      } finally {
        clearInterval(watch);
      }
      expect(partial, "partial files the laptop showed").toEqual([]);
    });
    await step("laptop and router agree", "A1", async () => {
      const files = await laptopAndRouterAgree();
      expect(files.has("notes/n7-up.bin") && files.has("notes/n7-down.bin")).toBe(true);
    });
  });

  // Reliability audit, gap 34 (D-322, files-api.md §1): the blob uploads of a commit have no time limit together.
  // Before, the missing check and every put of a batch shared 2 minutes. The proxy slows each link by itself, and the
  // daemon sends up to uploadConcurrency (4) pieces of 4 MiB at a time, each on a link of its own: at 300 kB per
  // second the 50 pieces of this file go up in 13 waves of about 14 s. At 2 minutes the waves in flight were cut, the
  // router stores nothing of a cut request, the space read `error`, and the file landed in pieces across rounds; a
  // link slow enough for one piece to need 2 minutes started the same pieces again, for ever (the unit tests in
  // app/internal/sync/blobput_sync_test.go show that one). Not slower here: a link of this proxy on loopback buffers
  // more than offlineAfterMs of data at 60 kB per second, and the client's no-progress limit (D-99) then gives up a
  // put while its last bytes drain, after the router stored it.
  it("N11: an upload that needs more than 2 minutes (200 MiB at 300 kB per second per link) lands in one pass, and the status never reads error", async () => {
    const { stack: s, laptopProxy } = rig();
    const laptop = s.laptop;
    if (laptop === null) throw new Error("no laptop");
    const upBytes = () => laptopProxy.links().reduce((n, l) => n + l.bytes.up, 0);
    const big = randomBytes(200 * 1024 * 1024);
    const path = "notes/n11-slow.bin";
    const states: string[] = [];
    try {
      // The case also runs alone: the first rounds of a new laptop fail until the router's welcome.
      await waitFor("the laptop's space reads idle", async () => ((await laptop.control.status()).spaces[0]?.state === "idle" ? true : undefined), { timeoutMs: 60_000, intervalMs: 500 });
      await step("a 200 MiB file goes up at 300 kB per second per link and lands within 6 minutes", "A1 upload (state.md §2.2, files-api.md §1); D-322", async () => {
        laptopProxy.slow(300_000, "up");
        const before = upBytes();
        mkdirSync(join(laptop.spacePath, "notes"), { recursive: true }); // the case also runs alone
        writeFileSync(join(laptop.spacePath, path), big);
        const entry = await waitFor("the router has the whole file", async (seen) => {
          const st = await laptop.control.status();
          const state = st.spaces[0]?.state ?? "none";
          states.push(state);
          seen.value = { state, sentMiB: Math.round((upBytes() - before) / 104857.6) / 10 };
          if (state === "error") throw new Error(`the space reads error after ${states.length} s of a working upload, ${upBytes() - before} bytes sent`);
          const e = (await s.phone.tree(s.spaceNs)).get(path);
          return e !== undefined && e.size === big.length ? e : undefined;
        }, { timeoutMs: 360_000, intervalMs: 1_000 });
        expect(entry.size).toBe(big.length);
        expect(states.filter((x) => x === "error"), "status samples that read error").toEqual([]);
        // The audit's bound. A piece can be sent twice: the last bytes of a put wait in the socket buffers while the
        // client waits for the answer, and the client's no-progress limit (D-99) can give the put up just before it.
        console.log(`[e2e] N11: ${((upBytes() - before) / big.length).toFixed(2)} times the file sent up`);
        expect(upBytes() - before, "bytes sent up").toBeLessThan(1.3 * big.length);
      });
      expect(sha256(await s.phone.download(s.spaceNs, path, 180_000)), "the router's copy").toBe(sha256(big));
    } finally {
      laptopProxy.setFlow("both", { mode: "pass" });
      // The next cases download every file of the space at each look (routerTree), each within 30 s: this one goes.
      rmSync(join(laptop.spacePath, path), { force: true });
      await waitFor("the file is gone from the router", async () => ((await s.phone.tree(s.spaceNs)).has(path) ? undefined : true), { timeoutMs: SYNC_MS, intervalMs: 500 });
    }
  }, 660_000); // the 6 minute wait above, the idle wait before it, the download and the delete: past the suite's 5 minutes

  it("N5: the phone's viewer socket is reset, stalled and half-open mid-turn; it resumes from its cursor with no gap and no duplicate; a prompt whose answer is cut runs once", async () => {
    const { stack: s, phoneProxy } = rig();
    const laptopId = s.boot.laptop.device.deviceId;
    const pv = await viewerVia(s, phoneProxy);
    await pv.subscribeSession(sessionId, 0);
    const reopen = async (): Promise<number> => {
      const since = lastContiguousSeq(pv, sessionId);
      await pv.connect();
      await pv.subscribe(["sessions", "status"]);
      await pv.subscribeSession(sessionId, since);
      return since;
    };
    const midTurn = async (text: string): Promise<{ promptId: string; turnId: string }> => {
      const { prompt } = await s.phone.prompt(sessionId, text);
      prompts.push(prompt.promptId);
      const started = await waitFor("the phone's viewer saw the turn start", () => (pv.sessionEvents(sessionId) as CanonicalEvent[]).find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId), { timeoutMs: 30_000, intervalMs: 50 });
      expect(started.deviceId).toBe(laptopId);
      return { promptId: prompt.promptId, turnId: String((started.data as { turnId: unknown }).turnId) };
    };
    const viewerCaughtUp = async (turnId: string): Promise<void> => {
      await waitTurnEnded(s.phone, sessionId, turnId);
      const events = await expectSessionLogClean();
      await waitFor("the phone's viewer has every event", () => (pv.sessionEvents(sessionId).length >= events.length ? true : undefined), { timeoutMs: 30_000 });
      expectViewerSawLogOnce(pv, sessionId, events);
    };

    await step("reset: an RST mid-turn; the viewer re-subscribes from its last contiguous seq", "stream.md §4.3, §6 session.subscribe sinceSeq", async () => {
      const t = await midTurn("fake:write notes/n5-a1.md one\nfake:sleep 2500\nfake:write notes/n5-a2.md two\nfake:sleep 2500\nfake:echo n5a done");
      expect(phoneProxy.reset().length).toBeGreaterThan(0);
      await waitFor("the viewer socket closed", () => (pv.closed !== null ? true : undefined), { timeoutMs: 10_000, intervalMs: 20 });
      // A gap to replay: the router logged an event while the phone was away.
      const cursor = lastContiguousSeq(pv, sessionId);
      await waitFor("the router logged an event the phone missed", async () => ((await s.phone.allEvents(sessionId)).some((e) => e.seq > cursor) ? true : undefined), { timeoutMs: 10_000, intervalMs: 100 });
      expect(await reopen(), "re-subscribed from its cursor").toBe(cursor);
      await viewerCaughtUp(t.turnId);
    });

    await step("stall: frames to the phone held for 5 s mid-turn, then released in order", "router → viewer ordering (stream.md §8.8)", async () => {
      const t = await midTurn("fake:write notes/n5-b1.md one\nfake:sleep 2000\nfake:write notes/n5-b2.md two\nfake:sleep 2000\nfake:echo n5b done");
      const welcomes = pv.frames.filter((f) => f.type === "welcome").length;
      phoneProxy.stall("down");
      await sleep(5_000);
      phoneProxy.heal();
      await viewerCaughtUp(t.turnId);
      expect(pv.frames.filter((f) => f.type === "welcome").length, "the same socket carried on").toBe(welcomes);
    });

    await step("half-open: no FIN or RST; the phone notices after offlineAfterMs of silence and resumes", "stream.md §3 (offlineAfterMs), §4.3", async () => {
      const t = await midTurn("fake:write notes/n5-c1.md one\nfake:sleep 3000\nfake:write notes/n5-c2.md two\nfake:sleep 3000\nfake:echo n5c done");
      const links = phoneProxy.halfOpen();
      expect(links.length).toBeGreaterThan(0);
      // The page closes a socket that brought nothing (not even a pong) for offlineAfterMs.
      await waitFor("offlineAfterMs of silence on the viewer socket", () => (Date.now() - pv.lastFrameAt > OFFLINE_AFTER_MS ? true : undefined), { timeoutMs: OFFLINE_AFTER_MS + 30_000, intervalMs: 250 });
      await pv.close();
      await reopen();
      await viewerCaughtUp(t.turnId);
    });

    await step("a prompt whose answer is cut is retried with its idempotency key and runs once", "files-api.md §1 idempotencyKey, §10.6; modes.md §7", async () => {
      const key = idempotencyKey();
      const text = "fake:write notes/n5-d.md sent around the drop\nfake:echo n5d done";
      const conn = new KeptConnection(s, phoneProxy);
      let started: CanonicalEvent;
      try {
        const before = new Set(phoneProxy.links().map((l) => l.id));
        expect((await conn.send("GET", "/v1/sessions")).status, "the connection is up").toBe(200);
        const kept = phoneProxy.openLinks().filter((l) => !before.has(l.id)).map((l) => l.id);
        expect(kept, "one kept-alive connection").toHaveLength(1);
        const held = (l: LinkInfo): boolean => l.id === kept[0];
        phoneProxy.setFlow("down", { mode: "stall" }, { future: false, filter: held }); // the router's answer never reaches the phone
        let settled = false;
        const first = conn
          .send("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/prompt`, { idempotencyKey: key, content: [{ type: "text", text }] })
          .then(
            (r) => ({ ok: true as const, r }),
            (err: unknown) => ({ ok: false as const, err }),
          )
          .finally(() => {
            settled = true;
          });
        started = await waitFor("the router took the prompt", async () => (await s.phone.allEvents(sessionId)).find((e) => e.type === "turn.started" && JSON.stringify(e.data.prompt).includes("n5-d.md")), { timeoutMs: 30_000, intervalMs: 100 });
        expect(settled, "the phone has no answer yet").toBe(false);
        expect(phoneProxy.reset(held), "the held connection is reset").toEqual(kept);
        const lost = await first;
        expect(lost.ok, "the first answer was cut").toBe(false);
      } finally {
        conn.close();
      }
      const again = await promptVia(s, phoneProxy, sessionId, key, text);
      expect(again.prompt.promptId, "the retry names the same prompt").toBe(started.data.promptId);
      prompts.push(again.prompt.promptId);
      await viewerCaughtUp(String(started.data.turnId));
      const runs = (await s.phone.allEvents(sessionId)).filter((e) => e.type === "turn.started" && JSON.stringify(e.data.prompt).includes("n5-d.md"));
      expect(runs.length, "turns for the prompt").toBe(1);
    });
  });

  it("N2a: the laptop loses its network longer than the lease mid-turn and nobody picks another machine; the reply goes on there, with every step and every file it had", async () => {
    const w = await makeWorld(rig().stack);
    const { laptop, laptopId, phone, provider } = w;
    const dir = "n2a";
    const mine = join(laptop.spacePath, "notes/start.md");
    const starts = () => provider.requests.filter((r) => r.path === "/start").length;
    const written = () => ticksIn(localUnder(laptop.spacePath, dir), dir).regular;
    const before = starts();
    const turn = await step("a turn that writes a file a second runs on the laptop", "daemon, fake agent", () => startLaptopTurn(ticksPrompt(dir, 120, 1_000), `${dir}/${tickName(1)}`));
    const cut = await step("the network goes off: the reply stops at the laptop's own fence, the session waits for it, and the owner edits a file", "self-fence and expiry (modes.md §5.5), D-450", async () => {
      await laptop.control.network(false);
      await waitSession(phone, sessionId, "the session waits for the laptop", (ss) => ss.lease === null && ss.pausedReason === "laptop_away", DEFAULTS.leaseTtlMs + 30_000);
      const last = written().at(-1);
      await sleep(3_000);
      expect(written().at(-1), "the reply has stopped").toBe(last);
      writeFileSync(mine, "edited while offline");
      return last;
    });
    await step("the network comes back: the laptop goes on by itself", "D-450; state.md §8.2, §13.4", async () => {
      await laptop.control.network(true);
      await laptop.waitConnected();
      await waitSession(phone, sessionId, "the reply went on on the laptop", (ss) => ss.state === "idle" && ss.lastHolderDeviceId === laptopId && ss.epoch > turn.epoch, 90_000);
      expect((await phone.allEvents(sessionId)).some((e) => e.type === "turn.started" && e.deviceId === laptopId && e.data.source === "continuation"), "a continuation on the laptop").toBe(true);
      expect(starts(), "no machine was started for it").toBe(before);
    });
    await step("nothing of the reply or of the owner's work is lost, doubled or a conflict", "A1, A2, router", async () => {
      const files = await laptopAndRouterAgree();
      const ticks = ticksIn(files, dir);
      expect([ticks.regular, ticks.bad], "every file the reply wrote").toEqual([Array.from({ length: cut ?? 0 }, (_, i) => i + 1), []]);
      expect(writesIn(findTranscript(laptop.claudeConfigDir, sessionId) as string, dir), "the conversation knows every write").toEqual(ticks.regular);
      expect(readFileSync(mine, "utf8")).toBe("edited while offline");
      await expectCleanFor(w, dir, sessionId, [files]);
      await expectCleanFor(w, "notes", sessionId, [files]);
      await expectSessionLogClean();
    });
  });

  it("N2: the laptop loses its network longer than the lease mid-turn; the owner taps Continue before the lease has run out, the machine goes on once it has, the laptop comes back without a second runner", async () => {
    const { stack: s } = rig();
    const laptop = s.laptop;
    const runner = s.runner;
    if (laptop === null || runner === null) throw new Error("no devices");
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const machineRoot = runner.spaceRoot(s.space.davName);
    const cutByRouter = (events: CanonicalEvent[]) => turnSpans(events).filter((t) => t.deviceId === laptopId && t.endedBy === "router").map((t) => t.turnId);
    const cutBefore = cutByRouter(await s.phone.allEvents(sessionId)); // N2a's
    const turn = await step("a long turn runs on the laptop and its first file reached the router", "daemon, A1", async () => {
      const t = await startLaptopTurn("fake:write notes/n2-before.md before the long drop\nfake:sleep 50000\nfake:write notes/n2-late.md the fenced turn must never write this\nfake:echo n2 never", "notes/n2-before.md");
      await waitFor("n2-before.md reached the router", async () => ((await s.phone.tree(s.spaceNs)).has("notes/n2-before.md") ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 250 });
      return t;
    });
    const cutAt = await step("the network goes off mid-turn (test hook)", "A3 test hook", async () => {
      expect((await s.phone.session(sessionId)).state).toBe("running");
      const at = Date.now();
      await laptop.control.network(false);
      return at;
    });
    await step("the session waits for the laptop and the owner taps Continue; the router expires the lease, then the machine goes on", "modes.md §4.1 (run-on, D-452), §5.5 expiry; handoff.md §4", async () => {
      await continueOnMachine(s.phone, sessionId, machineId);
      const tapped = await s.phone.session(sessionId);
      expect([(tapped.lease as { holderDeviceId?: string } | null)?.holderDeviceId, tapped.epoch], "tapped while the laptop's lease still stands").toEqual([laptopId, turn.epoch]);
      await waitSession(s.phone, sessionId, "the session continued on the machine", (ss) => ss.where === "cloud" && ss.lastHolderDeviceId === machineId && ss.state === "idle", 150_000);
      const events = await s.phone.allEvents(sessionId);
      const ended = events.find((e) => e.type === "turn.ended" && e.data.turnId === turn.turnId);
      expect([ended?.deviceId, ended?.data.stopReason], "the router ended the cut turn").toEqual(["router", "lease_lost"]);
      const handoff = events.filter((e) => e.type === "handoff").at(-1);
      expect(handoff?.data).toMatchObject({ from: { deviceId: laptopId, where: "laptop" }, to: { deviceId: machineId, where: "cloud" }, continued: true });
      expect(events.some((e) => e.type === "turn.started" && e.deviceId === machineId && e.data.source === "continuation"), "a continuation on the machine").toBe(true);
    });
    await step("the laptop fenced itself: its cut turn never made its last write", "self-fence (modes.md §5.5)", async () => {
      // The turn's sleep ended 50 s after it started: an unfenced agent would have written n2-late.md by now.
      await sleep(Math.max(0, cutAt + 55_000 - Date.now()));
      expect(localTree(laptop.spacePath).has("notes/n2-late.md"), "the laptop ran the cut turn on").toBe(false);
      expect(localTree(machineRoot).has("notes/n2-before.md"), "the machine has the turn's first file").toBe(true);
    });
    await step("the network comes back; the laptop drops the lost lease and runs nothing", "welcome.leases (handoff.md §9)", async () => {
      await laptop.control.network(true);
      await laptop.waitConnected();
      await waitFor("laptop presence online", async () => ((await s.phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), { timeoutMs: 30_000 });
      const st = await laptop.control.status();
      expect(st.leases.filter((l) => l.sessionId === sessionId && l.epoch <= turn.epoch), "the laptop holds no old lease").toEqual([]);
      // D-450 (modes.md §1): the owner put the session there, so it stays with the laptop back; nothing moves it.
      const ss = await waitSession(s.phone, sessionId, "the session stays on the machine and offers Switch to laptop", (x) => x.canSwitchToLaptop === true && x.where === "cloud", 30_000);
      expect(ss.epoch, "a new epoch").toBeGreaterThan(turn.epoch);
      expect(ss.lastHolderDeviceId, "the machine holds or last held the session").toBe(machineId);
    });
    await step("Switch to laptop, then the next prompt runs on the laptop", "bring-back (handoff.md §6), modes.md §4", async () => {
      const res = await s.phone.switchToLaptop(sessionId, "turn_end");
      expect(res.status, "Switch to laptop is accepted").toBe(202);
      const { prompt } = await s.phone.prompt(sessionId, "fake:write notes/n2-back.md back on the laptop\nfake:echo n2 back");
      prompts.push(prompt.promptId);
      const started = await waitTurnStarted(s.phone, sessionId, prompt.promptId, 90_000);
      expect(started.deviceId).toBe(laptopId);
      await waitSession(s.phone, sessionId, "the turn ran on the laptop", (ss) => ss.state === "idle" && ss.lastHolderDeviceId === laptopId, 60_000);
    });
    await step("one runner throughout; files converge on three sides; the phone saw every event once", "A1, A2, router", async () => {
      const events = await waitFor(
        "every viewer prompt's transcript copy reached the router",
        async (seen) => {
          const evs = await s.phone.allEvents(sessionId);
          const unmatched = unmatchedViewerPrompts(renderMap(evs));
          seen.value = unmatched;
          return unmatched.length === 0 ? evs : undefined;
        },
        { timeoutMs: 45_000, intervalMs: 500 },
      );
      expectContiguousSeqs(events);
      expectNoDuplicateInserts(events);
      expect(cutByRouter(events), "turns the router cut").toEqual([...cutBefore, turn.turnId]);
      expectPromptsRanOnce(events, prompts);
      const v = s.viewers[0];
      if (v === undefined) throw new Error("no viewer");
      await waitFor("the viewer has every event", () => (v.sessionEvents(sessionId).length >= events.length ? true : undefined), { timeoutMs: 30_000 });
      expectViewerSawLogOnce(v, sessionId, events);
      const files = await waitForSameFiles({ laptop: laptop.spacePath, machine: machineRoot }, s.phone, s.spaceNs, SYNC_MS);
      expect(files.has("notes/n2-late.md"), "the cut turn's last write").toBe(false);
      expect(files.has("notes/n2-before.md") && files.has("notes/n2-back.md")).toBe(true);
      const spaceConflicts = (await s.phone.web<{ items: unknown[] }>("GET", `/v1/ns/${s.spaceNs}/conflicts`)).body.items;
      expect(spaceConflicts, "project files: nothing diverged (n2-before.md was uploaded before the cut)").toEqual([]);
      const warnings = ((await s.phone.status()) as { warnings?: { code: string }[] }).warnings ?? [];
      console.info(`[chaos-network] N2 warnings after the return: ${JSON.stringify(warnings.map((w) => w.code))}`);
    });
  });

  it("N6: the machine's connections are reset (RST) mid-turn; it reconnects and the turn goes on", async () => {
    const { stack: s, runnerProxy } = rig();
    const runner = s.runner;
    const laptop = s.laptop;
    if (runner === null || laptop === null) throw new Error("no devices");
    const machineId = s.machine.device.deviceId;
    const machineRoot = runner.spaceRoot(s.space.davName);
    const turn = await step("the owner picks the machine; a streaming turn runs there", "run-on (modes.md §4.1, D-452); runner, fake agent", async () => {
      await s.phone.runOn(sessionId, machineId);
      const { prompt } = await s.phone.prompt(sessionId, "fake:write notes/n6-before.md before the reset\nfake:stream 24 250\nfake:write notes/n6-after.md after the reset\nfake:echo n6 done");
      prompts.push(prompt.promptId);
      const started = await waitTurnStarted(s.phone, sessionId, prompt.promptId, 90_000);
      expect(started.deviceId).toBe(machineId);
      await waitFor("the turn wrote its first file on the machine", () => (localTree(machineRoot).has("notes/n6-before.md") ? true : undefined), { timeoutMs: 30_000, intervalMs: 50 });
      expect(localTree(machineRoot).has("notes/n6-after.md"), "the turn has not reached its last write").toBe(false);
      return { turnId: String(started.data.turnId), epoch: Number(started.epoch) };
    });
    const resetAt = await step("every open link of the machine gets an RST; its socket reconnects and its events flow again", "proxy; wsclient reconnect (stream.md §4.3)", async () => {
      const at = Date.now();
      expect(runnerProxy.reset().length).toBeGreaterThan(0);
      // Events go only over the device socket, and "n6 done" comes after n6-after.md, written after the reset (next step).
      // The agent's own words, not the prompt's transcript copy (which quotes them and may predate the reset).
      await waitFor("an event the machine made after the reset reached the router", async () => ((await s.phone.allEvents(sessionId)).some((e) => e.deviceId === machineId && agentText([e]).includes("n6 done")) ? true : undefined), { timeoutMs: 30_000, intervalMs: 250 });
      expect(runnerProxy.openLinks().some((l) => l.openedAt >= at && l.bytes.down > 0), "through a new link").toBe(true);
      return at;
    });
    await step("the turn ends on the machine under the same lease", "welcome.leases (handoff.md §9)", async () => {
      const ended = await waitTurnEnded(s.phone, sessionId, turn.turnId);
      expect([ended.deviceId, ended.data.stopReason, Number(ended.epoch)]).toEqual([machineId, "end_turn", turn.epoch]);
      expect(statSync(join(machineRoot, "notes/n6-after.md")).mtimeMs).toBeGreaterThan(resetAt);
      const events = await s.phone.allEvents(sessionId);
      const startSeq = events.find((e) => e.type === "turn.started" && e.data.turnId === turn.turnId)?.seq ?? 0;
      expect(events.filter((e) => e.type === "handoff" && e.seq > startSeq), "no handoff").toEqual([]);
    });
    await step("files and events converge; every event once", "A1, A2, router dedupe", async () => {
      const events = await waitFor(
        "every viewer prompt's transcript copy reached the router",
        async () => {
          const evs = await s.phone.allEvents(sessionId);
          return unmatchedViewerPrompts(renderMap(evs)).length === 0 && evs.some((e) => agentText([e]).includes("n6 done")) ? evs : undefined;
        },
        { timeoutMs: 45_000, intervalMs: 500 },
      );
      expectContiguousSeqs(events);
      expectNoDuplicateInserts(events);
      turnSpans(events);
      expectPromptsRanOnce(events, prompts);
      const v = s.viewers[0];
      if (v === undefined) throw new Error("no viewer");
      await waitFor("the viewer has every event", () => (v.sessionEvents(sessionId).length >= events.length ? true : undefined), { timeoutMs: 30_000 });
      expectViewerSawLogOnce(v, sessionId, events);
      const files = await waitForSameFiles({ laptop: laptop.spacePath, machine: machineRoot }, s.phone, s.spaceNs, SYNC_MS);
      expect(files.has("notes/n6-before.md") && files.has("notes/n6-after.md")).toBe(true);
    });
  });

  it("N10a: the machine's connections are reset mid-handoff (Switch to laptop when the reply ends); the reply ends once and the session moves at its end", async () => {
    const { stack: s, runnerProxy } = rig();
    const runner = s.runner;
    const laptop = s.laptop;
    if (runner === null || laptop === null) throw new Error("no devices");
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const machineRoot = runner.spaceRoot(s.space.davName);
    const turn = await step("a turn runs on the machine", "run-on (modes.md §4.1); runner, fake agent", async () => {
      await s.phone.runOn(sessionId, machineId);
      const { prompt } = await s.phone.prompt(sessionId, "fake:write notes/n10-before.md before the handoff\nfake:sleep 8000\nfake:write notes/n10-after.md after the reset\nfake:echo n10 done");
      prompts.push(prompt.promptId);
      const started = await waitTurnStarted(s.phone, sessionId, prompt.promptId, 90_000);
      expect(started.deviceId).toBe(machineId);
      await waitFor("the turn wrote its first file on the machine", () => (localTree(machineRoot).has("notes/n10-before.md") ? true : undefined), { timeoutMs: 30_000, intervalMs: 50 });
      return { turnId: String(started.data.turnId), epoch: Number(started.epoch) };
    });
    const resetAt = await step("the session stays on the machine with the laptop present; Switch to laptop when the reply ends revokes the busy machine at its end; mid-handoff, every machine link gets an RST", "modes.md §1 (D-450), handoff.md §6 (bring-back when: turn_end); proxy", async () => {
      const stays = await waitSession(s.phone, sessionId, "the session stays on the machine and offers Switch to laptop", (x) => x.canSwitchToLaptop === true && x.where === "cloud", 15_000);
      const held = stays.lease as { status?: string; holderDeviceId?: string } | null;
      expect([held?.status, held?.holderDeviceId], "no revoke: the machine keeps the session").toEqual(["active", machineId]);
      const res = await s.phone.switchToLaptop(sessionId, "turn_end");
      expect(res.status, "Switch to laptop is accepted").toBe(202);
      expect(res.body.session?.switchAtTurnEnd, "the switch waits for the reply's end").toBe(true);
      // The handoff has begun (the router shows the session in `handoff`, the machine's lease `revoking`) and is not
      // complete: the machine's reply still runs.
      await waitSession(s.phone, sessionId, "the machine's lease is being revoked while its turn runs", (x) => {
        const lease = x.lease as { status?: string; holderDeviceId?: string } | null;
        return lease?.status === "revoking" && lease.holderDeviceId === machineId;
      }, 15_000);
      expect(localTree(machineRoot).has("notes/n10-after.md"), "the turn has not reached its last write").toBe(false);
      expect((await s.phone.allEvents(sessionId)).some((e) => e.type === "turn.ended" && e.data.turnId === turn.turnId), "the turn has not ended").toBe(false);
      const at = Date.now();
      expect(runnerProxy.reset().length, "machine links reset").toBeGreaterThan(0);
      return at;
    });
    await step("the turn ends once on the machine under its lease, after the reset", "handoff.md §5; §12 (lease.revoke re-sent until acked, one release per session and epoch)", async () => {
      const ended = await waitTurnEnded(s.phone, sessionId, turn.turnId);
      expect([ended.deviceId, ended.data.stopReason, Number(ended.epoch)]).toEqual([machineId, "end_turn", turn.epoch]);
      expect(statSync(join(machineRoot, "notes/n10-after.md")).mtimeMs).toBeGreaterThan(resetAt);
    });
    await step("at the reply's end the machine releases and the session moves to the laptop, the reply not continued", "handoff.md §6 (bring-back when: turn_end)", async () => {
      const ss = await waitSession(s.phone, sessionId, "the session is back on the laptop", (x) => x.where === "laptop" && x.lastHolderDeviceId === laptopId, 60_000);
      expect(ss.epoch, "a new epoch").toBeGreaterThan(turn.epoch);
      expect(ss.switchAtTurnEnd, "no switch pending any more").toBeUndefined();
      const events = await s.phone.allEvents(sessionId);
      const ended = events.find((e) => e.type === "turn.ended" && e.data.turnId === turn.turnId);
      if (ended === undefined) throw new Error("no turn.ended");
      const handoffs = events.filter((e) => e.type === "handoff" && e.seq > ended.seq);
      expect(handoffs.map((h) => h.data), "one move to the laptop").toMatchObject([{ from: { deviceId: machineId, where: "cloud" }, to: { deviceId: laptopId, where: "laptop" }, reason: "bring_back", continued: false }]);
      expect(events.some((e) => e.type === "turn.started" && e.seq > ended.seq && e.data.source === "continuation"), "no continuation").toBe(false);
      // Released at its turn end (the revoke held across the reset), not by the idle release, which comes
      // leaseIdleReleaseMs after the turn end at the earliest (seen: 30011 ms with the revoke forgotten): half of it is
      // the margin.
      const gap = Number(handoffs[0]?.ts) - Number(ended.ts);
      console.info(`[chaos-network] N10 turn end to return: ${gap} ms`);
      expect(gap, "turn end to return (ms)").toBeLessThan(DEFAULTS.leaseIdleReleaseMs / 2);
    });
    await step("files and events converge; one runner; every event once", "A1, A2, router dedupe", async () => {
      const events = await waitFor(
        "every viewer prompt's transcript copy reached the router",
        async () => {
          const evs = await s.phone.allEvents(sessionId);
          return unmatchedViewerPrompts(renderMap(evs)).length === 0 && evs.some((e) => agentText([e]).includes("n10 done")) ? evs : undefined;
        },
        { timeoutMs: 45_000, intervalMs: 500 },
      );
      expectContiguousSeqs(events);
      expectNoDuplicateInserts(events);
      turnSpans(events);
      expectPromptsRanOnce(events, prompts);
      const v = s.viewers[0];
      if (v === undefined) throw new Error("no viewer");
      await waitFor("the viewer has every event", () => (v.sessionEvents(sessionId).length >= events.length ? true : undefined), { timeoutMs: 30_000 });
      expectViewerSawLogOnce(v, sessionId, events);
      const files = await waitForSameFiles({ laptop: laptop.spacePath, machine: machineRoot }, s.phone, s.spaceNs, SYNC_MS);
      expect(files.has("notes/n10-before.md") && files.has("notes/n10-after.md")).toBe(true);
    });
  });

  it("N10b: the machine's connections are reset right after Switch to laptop now; the reply is cut once and continues on the laptop", async () => {
    const { stack: s, runnerProxy } = rig();
    const runner = s.runner;
    const laptop = s.laptop;
    if (runner === null || laptop === null) throw new Error("no devices");
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const machineRoot = runner.spaceRoot(s.space.davName);
    const turn = await step("a long turn runs on the machine", "run-on (modes.md §4.1); runner, fake agent", async () => {
      await s.phone.runOn(sessionId, machineId);
      const { prompt } = await s.phone.prompt(sessionId, "fake:write notes/n10b-before.md before the switch\nfake:sleep 30000\nfake:write notes/n10b-late.md the switch cut the reply before this\nfake:echo n10b done");
      prompts.push(prompt.promptId);
      const started = await waitTurnStarted(s.phone, sessionId, prompt.promptId, 90_000);
      expect(started.deviceId).toBe(machineId);
      await waitFor("the turn wrote its first file on the machine", () => (localTree(machineRoot).has("notes/n10b-before.md") ? true : undefined), { timeoutMs: 30_000, intervalMs: 50 });
      return { turnId: String(started.data.turnId), epoch: Number(started.epoch), seq: started.seq };
    });
    await step("the session stays there; Switch to laptop now revokes the busy machine; right after, every machine link gets an RST", "modes.md §1 (D-450), handoff.md §6 (bring-back when: now), §12; proxy", async () => {
      await waitSession(s.phone, sessionId, "the session stays on the busy machine and offers Switch to laptop", (x) => x.canSwitchToLaptop === true && x.where === "cloud" && x.state === "running", 15_000);
      const res = await s.phone.switchToLaptop(sessionId, "now");
      expect(res.status, "Switch to laptop is accepted").toBe(202);
      expect(res.body.session?.switchAtTurnEnd, "now does not wait for the reply's end").toBeUndefined();
      expect(runnerProxy.reset().length, "machine links reset").toBeGreaterThan(0);
    });
    await step("the reply is cut once and continues on the laptop: one bring_back handoff, continued", "handoff.md §6; §12 (lease.revoke re-sent until acked, one release per session and epoch)", async () => {
      const ss = await waitSession(s.phone, sessionId, "the session continued on the laptop", (x) => x.where === "laptop" && x.lastHolderDeviceId === laptopId && x.state === "idle", 90_000);
      expect(ss.epoch, "a new epoch").toBeGreaterThan(turn.epoch);
      const events = await s.phone.allEvents(sessionId);
      const ends = events.filter((e) => e.type === "turn.ended" && e.data.turnId === turn.turnId);
      expect(ends.length, "the reply ended once").toBe(1);
      expect(["handoff", "lease_lost"], `cut by the switch: ${String(ends[0]?.data.stopReason)}`).toContain(String(ends[0]?.data.stopReason));
      const handoffs = events.filter((e) => e.type === "handoff" && e.seq > turn.seq);
      expect(handoffs.map((h) => h.data), "one move to the laptop").toMatchObject([{ from: { deviceId: machineId, where: "cloud" }, to: { deviceId: laptopId, where: "laptop" }, reason: "bring_back", continued: true }]);
      expect(events.some((e) => e.type === "turn.started" && e.seq > turn.seq && e.deviceId === laptopId && e.data.source === "continuation"), "the laptop continued the reply").toBe(true);
    });
    await step("files and events converge; one runner; every event once", "A1, A2, router dedupe", async () => {
      const events = await waitFor(
        "every viewer prompt's transcript copy reached the router",
        async () => {
          const evs = await s.phone.allEvents(sessionId);
          return unmatchedViewerPrompts(renderMap(evs)).length === 0 ? evs : undefined;
        },
        { timeoutMs: 45_000, intervalMs: 500 },
      );
      expectContiguousSeqs(events);
      expectNoDuplicateInserts(events);
      turnSpans(events);
      expectPromptsRanOnce(events, prompts);
      expect(agentText(events).includes("n10b done"), "the cut reply's last line").toBe(false);
      const v = s.viewers[0];
      if (v === undefined) throw new Error("no viewer");
      await waitFor("the viewer has every event", () => (v.sessionEvents(sessionId).length >= events.length ? true : undefined), { timeoutMs: 30_000 });
      expectViewerSawLogOnce(v, sessionId, events);
      const files = await waitForSameFiles({ laptop: laptop.spacePath, machine: machineRoot }, s.phone, s.spaceNs, SYNC_MS);
      expect(files.has("notes/n10b-before.md"), "the reply's first file").toBe(true);
      expect(files.has("notes/n10b-late.md"), "the cut reply's last write").toBe(false);
    });
  });
});

describe.skipIf(gate.binaries === null)("chaos network: machine start failures and credentials", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let sessionId = "";
  const prompts: string[] = [];

  it("setup: a session on the laptop", async () => {
    const { stack: s } = rig();
    const laptopId = s.boot.laptop.device.deviceId;
    await s.viewer(["sessions", "status"]);
    await waitFor("laptop presence online", async () => ((await s.phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), { timeoutMs: 30_000 });
    sessionId = await createSessionOn(s.phone, s.space.spaceId, "fake:echo ready", laptopId);
    await s.viewers[0]?.subscribeSession(sessionId, 0);
  });

  it("N8: the machine crashes while booting, then the provider refuses every start; the session waits or pauses with the reason and runs its prompt once after the fix", async () => {
    const { stack: s } = rig();
    const provider = s.provider;
    const runner = s.runner;
    if (provider === null || runner === null) throw new Error("no provider");
    const machineId = s.machine.device.deviceId;
    const machineRoot = runner.spaceRoot(s.space.davName);
    const starts = () => provider.requests.filter((r) => r.method === "POST" && r.path === "/start").length;

    await step("crash while booting: the first start exits 1 before any hello; the router retries and the prompt runs once", "handoff.md §8, modes.md §8 (machineStartRetryDelaysMs), machine.md §3.4 machine_crashed", async () => {
      provider.crashNextStarts = 1;
      expect((await s.phone.runOn(sessionId, machineId)).status, "the owner picks the machine").toBe(202);
      const { prompt } = await s.phone.prompt(sessionId, "fake:write notes/n8-a.md on the machine after a crash\nfake:echo n8a done");
      prompts.push(prompt.promptId);
      const errors = new Set<string>();
      await waitFor("the first start crashed", async () => {
        const m = await s.phone.machine();
        if (m.lastError !== null) errors.add(m.lastError.code);
        const first = provider.processes[0];
        return first !== undefined && first.exit !== null ? true : undefined;
      }, { timeoutMs: 30_000, intervalMs: 100 });
      expect(provider.processes[0]?.exit?.code, "the crashed start").toBe(1);
      const started = await waitFor("the prompt runs on the machine", async () => {
        const m = await s.phone.machine();
        if (m.lastError !== null) errors.add(m.lastError.code);
        return (await s.phone.allEvents(sessionId)).find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId);
      }, { timeoutMs: 90_000, intervalMs: 250 });
      expect(started.deviceId).toBe(machineId);
      expect(starts(), "the crashed start and the retry").toBe(2);
      expect([...errors], "the phone saw why the first start failed").toContain("machine_crashed");
      await waitTurnEnded(s.phone, sessionId, String(started.data.turnId));
      await waitFor("n8-a.md on the machine", () => (localTree(machineRoot).has("notes/n8-a.md") ? true : undefined), { timeoutMs: 30_000 });
    });

    await step("the provider refuses every start: after the retries the machine is failed and the session paused(machine_start_failed), its prompt kept", "handoff.md §8, modes.md §3.2, §8", async () => {
      await s.phone.machineAction("stop", { force: true });
      await waitFor("the machine stopped", async () => ((await s.phone.machine()).state === "stopped" && provider.current === null ? true : undefined), { timeoutMs: 90_000, intervalMs: 250 });
      provider.refuseStart = { status: 503, code: "provider_error", message: "chaos: the provider refuses to start the machine", retryable: true };
      const before = starts();
      const { prompt } = await s.phone.prompt(sessionId, "fake:write notes/n8-b.md after the provider was fixed\nfake:echo n8b done");
      prompts.push(prompt.promptId);
      const paused = await waitSession(s.phone, sessionId, "the session pauses with machine_start_failed", (ss) => ss.state === "paused" && ss.pausedReason === "machine_start_failed", 150_000);
      expect([paused.queueLength, paused.continueOn], "the prompt is kept, and the page offers the laptop, which takes nothing by itself").toEqual([1, s.boot.laptop.device.deviceId]);
      const m = await s.phone.machine();
      expect([m.state, m.lastError?.code], "the phone shows why").toEqual(["failed", "provider_error"]);
      expect(starts() - before, "the first start and machineStartRetryDelaysMs retries").toBe(1 + DEFAULTS.machineStartRetryDelaysMs.length);
      const events = await s.phone.allEvents(sessionId);
      expect(events.filter((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId), "nothing ran").toEqual([]);

      provider.refuseStart = null;
      await s.phone.web("POST", `/v1/sessions/${encodeURIComponent(sessionId)}/retry`, {});
      const started = await waitTurnStarted(s.phone, sessionId, prompt.promptId, 90_000);
      expect(started.deviceId).toBe(machineId);
      await waitTurnEnded(s.phone, sessionId, String(started.data.turnId));
      await waitFor("n8-b.md on the machine", () => (localTree(machineRoot).has("notes/n8-b.md") ? true : undefined), { timeoutMs: 30_000 });
      const all = await waitFor("the conversation of every reply is there", async () => {
        const evs = await s.phone.allEvents(sessionId);
        return unmatchedViewerPrompts(renderMap(evs)).length === 0 ? evs : undefined;
      }, { timeoutMs: 45_000, intervalMs: 500 });
      expectPromptsRanOnce(all, prompts);
      expectContiguousSeqs(all);
      expectNoDuplicateInserts(all);
      turnSpans(all);
    });
  });

  it("N9: credentials: an app password revoked mid-WebDAV, a web session revoked mid-stream, a device token rotated while connected, an admin token rotated", async () => {
    const { stack: s, phoneProxy, laptopProxy } = rig();
    const laptop = s.laptop;
    if (laptop === null) throw new Error("no laptop");
    const laptopId = s.boot.laptop.device.deviceId;

    await step("app password revoked during a WebDAV session: the in-flight PUT lands whole or not at all; then 401; a new password works at once", "auth.md §7, §11; webdav.md", async () => {
      expect([201, 405], "notes/ exists (405 already_exists, webdav.md §7.1)").toContain(await s.dav.mkcol("notes"));
      expect((await s.dav.put("notes/n9-a.txt", "written before the revocation\n", { ifNoneMatch: "*" })).status).toBe(201);
      const lock = await s.dav.lock("notes/n9-a.txt");
      expect(lock.status).toBe(200);
      const slowDav = new DavClient(phoneProxy.httpsUrl(), s.space.davName, s.appPassword.password);
      const big = randomBytes(2 * 1024 * 1024);
      phoneProxy.slow(256 * 1024, "up");
      const upBefore = phoneProxy.links().reduce((n, l) => n + l.bytes.up, 0);
      const inFlight = slowDav.put("notes/n9-big.bin", big, { ifNoneMatch: "*" }).then(
        (r) => r.status,
        (err: unknown) => `error: ${String(err)}`,
      );
      await waitFor("the PUT's body is going up", () => (phoneProxy.links().reduce((n, l) => n + l.bytes.up, 0) - upBefore > 512 * 1024 ? true : undefined), { timeoutMs: 30_000, intervalMs: 20 });
      await s.phone.stepUp();
      await s.phone.web("DELETE", `/v1/app-passwords/${s.appPassword.appPasswordId}`);
      phoneProxy.setFlow("both", { mode: "pass" });
      const status = await inFlight;
      const routerHas = (await s.phone.tree(s.spaceNs)).get("notes/n9-big.bin");
      if (status === 201) expect(sha256(await s.phone.download(s.spaceNs, "notes/n9-big.bin"))).toBe(sha256(big));
      else expect(routerHas, `PUT ended ${String(status)}: nothing of it may land`).toBeUndefined();
      console.info(`[chaos-network] N9 in-flight PUT at revocation: ${String(status)}`);
      expect((await s.dav.put("notes/n9-after.txt", "x", { ifNoneMatch: "*" })).status, "the revoked password").toBe(401);
      expect((await s.dav.get("notes/n9-a.txt")).status).toBe(401);
      // Its lock went with it: the laptop's edit of the locked file lands.
      writeFileSync(join(laptop.spacePath, "notes/n9-a.txt"), "edited on the laptop after the revocation\n");
      await waitFor("the laptop's edit reached the router", async () => {
        const e = (await s.phone.tree(s.spaceNs)).get("notes/n9-a.txt");
        return e !== undefined && sha256(await s.phone.download(s.spaceNs, "notes/n9-a.txt")) === sha256("edited on the laptop after the revocation\n") ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 500 });
      const fresh = await s.phone.createAppPassword("E2E phone WebDAV (after revocation)");
      const dav2 = new DavClient(s.router.url, s.space.davName, fresh.password);
      expect((await dav2.put("notes/n9-new.txt", "with the new password\n", { ifNoneMatch: "*" })).status).toBe(201);
      await waitFor("the new file reached the laptop", () => (localTree(laptop.spacePath).has("notes/n9-new.txt") ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 250 });
    });

    await step("web session revoked mid-stream: the viewer is closed 4401; signed in again it resumes from its cursor", "auth.md §5 (401, close 4401), stream.md §4.3", async () => {
      const v = s.viewers[0];
      if (v === undefined) throw new Error("no viewer");
      const { prompt } = await s.phone.prompt(sessionId, "fake:write notes/n9-b.md while signed out\nfake:sleep 3000\nfake:echo n9b done");
      prompts.push(prompt.promptId);
      await waitFor("the viewer saw the turn start", () => ((v.sessionEvents(sessionId) as CanonicalEvent[]).some((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId) ? true : undefined), { timeoutMs: 60_000, intervalMs: 50 });
      await s.phone.web("POST", "/v1/auth/logout", {});
      await waitFor("the viewer socket is closed 4401", () => (v.closed !== null ? true : undefined), { timeoutMs: 15_000, intervalMs: 50 });
      expect(v.closed?.code).toBe(4401);
      await s.phone.signIn();
      const cookie = s.phone.sessionCookie;
      if (cookie === null) throw new Error("no new web session");
      const since = lastContiguousSeq(v, sessionId);
      const v2 = new Viewer(s.router.url, s.router.origin, cookie, s.certs.caPem);
      s.viewers.push(v2);
      await v2.connect();
      await v2.subscribeSession(sessionId, since);
      const started = (await s.phone.allEvents(sessionId)).find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId);
      await waitTurnEnded(s.phone, sessionId, String(started?.data.turnId));
      const events = await waitFor("the router has the turn's records", async () => {
        const evs = await s.phone.allEvents(sessionId);
        return unmatchedViewerPrompts(renderMap(evs)).length === 0 && evs.some((e) => agentText([e]).includes("n9b done")) ? evs : undefined;
      }, { timeoutMs: 45_000, intervalMs: 500 });
      await waitFor("the new viewer caught up", () => {
        const got = new Set(v2.sessionEvents(sessionId).map((e) => e.seq));
        return events.every((e) => e.seq <= since || got.has(e.seq)) ? true : undefined;
      }, { timeoutMs: 30_000 });
      const seen = [...deliveredSeqs(v, sessionId).filter((q) => q <= since), ...deliveredSeqs(v2, sessionId)];
      expect(seen, "old socket up to its cursor, then the new one: every seq once, in order").toEqual(events.map((e) => e.seq));
    });

    await step("device token rotated while connected: the old one works until the new one is used, then the daemon reloads it and carries on", "auth.md §11 (tokenRotationOverlapMs), daemon reloadToken", async () => {
      const oldToken = laptop.deviceToken();
      const rotated = await s.phone.bearer<{ token: string }>(oldToken, "POST", `/v1/devices/${laptopId}/rotate-token`, {});
      const newToken = rotated.body.token;
      expect(newToken).not.toBe(oldToken);
      await laptop.storeToken(newToken); // as the daemon stores it (config.md §2): the running daemon still holds the old one
      expect((await s.phone.bearer(oldToken, "GET", `/v1/ns/${s.spaceNs}/entries?path=`)).status, "the old token before the new one is used").toBe(200);
      expect((await s.phone.bearer(newToken, "GET", `/v1/ns/${s.spaceNs}/entries?path=`)).status).toBe(200);
      const refused = await s.phone.bearer<unknown>(oldToken, "GET", `/v1/ns/${s.spaceNs}/entries?path=`, undefined, [401]);
      expect(refused.status, "the old token once the new one was used").toBe(401);
      const at = Date.now();
      laptopProxy.reset();
      await waitFor("the daemon reconnected with the new token", async (seen) => {
        const st = await laptop.control.status();
        seen.value = st.router;
        return st.router.connected && (st.router.lastConnectedAt ?? 0) >= at ? true : undefined;
      }, { timeoutMs: 60_000, intervalMs: 250 });
      writeFileSync(join(laptop.spacePath, "notes/n9-token.md"), "written after the rotation\n");
      await waitFor("the laptop's file reached the router", async () => ((await s.phone.tree(s.spaceNs)).has("notes/n9-token.md") ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 500 });
    });

    await step("admin token rotated: the old one is refused at once with unauthorized, the new one works", "auth.md §4, §11", async () => {
      const oldAdmin = s.boot.admin.token;
      const rotated = await s.phone.bearer<{ token: string }>(oldAdmin, "POST", "/v1/admin/rotate-token", {});
      const refused = await s.phone.bearer<unknown>(oldAdmin, "GET", "/v1/devices", undefined, [401]);
      expect(refused.status).toBe(401);
      expect((await s.phone.bearer(rotated.body.token, "GET", "/v1/devices")).status).toBe(200);
    });
  });
});

/** Polls the router's entry for one path and keeps every version it saw (to catch a partial commit). */
class RouterWatch {
  readonly entries: { size: number | undefined; contentId: string | null | undefined }[] = [];
  private stopped = false;

  constructor(s: Stack, path: string) {
    void (async () => {
      while (!this.stopped) {
        try {
          const e = (await s.phone.tree(s.spaceNs)).get(path);
          if (e !== undefined && !this.stopped) this.entries.push({ size: e.size, contentId: e.contentId });
        } catch {
          // a failed read is retried
        }
        await sleep(250);
      }
    })();
  }

  stop(): void {
    this.stopped = true;
  }
}
