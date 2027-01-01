// Forwarded ports (stream.md §12, files-api.md §13.1, D-520 to D-529), through the real hub, daemon and server program. A
// web app that runs in the server's folder shows up with its program and folder, and one command brings it to localhost on
// the computer: its pages, a big download and upload, and a WebSocket after a quiet half minute. A request for another name
// or from another site never reaches it, also not on a connection that is already open, and no network reaches the port. It
// goes and comes back with the app, the web page opens and closes one too, who kills what has the port frees it and hits
// nothing else, and a computer that the owner removes loses it.
import { execFileSync } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { once } from "node:events";
import { mkdirSync, writeFileSync } from "node:fs";
import { connect } from "node:net";
import { networkInterfaces } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { WebSocket } from "ws";
import type { Forward, PortsStatus } from "../../contracts/ts/src/index.ts";
import { E2E_ROOT, harnessEnv, port } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { step } from "../src/scenario.ts";
import { SPACE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const QUIET_MS = 30_000;

if (gate.binaries === null) {
  it.skip(`forwarded ports wait for: ${gate.missing.join("; ")}`, () => {});
}

const hash = (b: Uint8Array) => createHash("sha256").update(b).digest("hex");

/** Whether something takes connections there. */
const listens = (at: number, host = "127.0.0.1") =>
  new Promise<boolean>((resolve) => {
    const c = connect({ host, port: at, timeout: 5_000 });
    const say = (yes: boolean) => () => (c.destroy(), resolve(yes));
    c.on("connect", say(true)).on("error", say(false)).on("timeout", say(false));
  });

/** Sends requests on one connection, each after the answer to the one before, and returns the status of each. */
async function statuses(at: number, requests: string[]): Promise<number[]> {
  const c = connect({ host: "127.0.0.1", port: at });
  let got = "";
  c.on("data", (d: Buffer) => (got += d.toString("latin1")));
  const all = () => [...got.matchAll(/HTTP\/1\.1 (\d{3})/g)].map((m) => Number(m[1]));
  try {
    for (const [i, r] of requests.entries()) {
      c.write(r);
      await waitFor("an answer", () => (all().length > i ? true : undefined), { timeoutMs: 15_000, intervalMs: 20 });
    }
    return all();
  } finally {
    c.destroy();
  }
}

describe.skipIf(gate.binaries === null)("an app of the server at localhost on the computer", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("shows it, opens it with one command, keeps others out, and follows the app", async () => {
    const s = stack();
    const { laptop, runner, phone } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    const machineId = s.machine.device.deviceId;
    const [first, second] = [port(env.portBase, "app"), port(env.portBase, "secondApp")];
    const folder = join(runner.spaceRoot(SPACE_NAME), "web");
    const run = (at: number) =>
      new ManagedProcess(`app ${at}`, { command: process.execPath, args: [join(E2E_ROOT, "test/fixtures/web-app.mjs"), String(at)], env: {}, cwd: folder, logFile: join(s.logsDir, `app-${at}.log`) });
    const asked = async (at: number) => Number(await (await fetch(`http://127.0.0.1:${at}/asked`)).text());
    const apps: ManagedProcess[] = [];
    try {
      await step("two apps on the server show up on the computer and on the phone", "D-526, D-527", async () => {
        await phone.web("POST", "/v1/machine/start", {});
        await waitFor("the server is online", async () => ((await phone.devices()).find((d) => d.deviceId === machineId)?.presence === "online" ? true : undefined), { timeoutMs: 60_000 });
        mkdirSync(folder, { recursive: true });
        writeFileSync(join(folder, "index.html"), "<h1>It works</h1>\n");
        apps.push(run(first), run(second));
        const want = [first, second].map((at) => ({ port: at, program: "node", spaceId: s.space.spaceId, cwd: "web" }));
        const shown = (st: PortsStatus) => st.machines.find((m) => m.deviceId === machineId)?.ports?.filter((p) => p.port === first || p.port === second);
        await waitFor("both ports with their program and folder", async (seen) => {
          seen.value = shown(JSON.parse(await laptop.cliOk("ports", "--json")) as PortsStatus);
          return JSON.stringify(seen.value) === JSON.stringify(want) ? true : undefined;
        }, { timeoutMs: 40_000 });
        expect(shown((await phone.status()).ports as PortsStatus)).toEqual(want);
      });

      let at = first + 1; // the server's app has the number itself: everything runs on this computer (D-524)
      let url = `http://localhost:${at}`;
      const page = async (from = url) => (await fetch(from)).text();
      await step("one command opens the page", "D-520, D-524", async () => {
        const said = await laptop.cliOk("ports", "open", String(first));
        expect(said).toBe(`${url}\nPort ${first} is in use on this computer.\n`);
        expect(await page()).toContain("It works");
      });

      const ws = new WebSocket(`ws://localhost:${at}/`, { origin: url });
      const since = Date.now();
      const echo = async (text: string) => {
        ws.send(text);
        expect(String((await once(ws, "message", { signal: AbortSignal.timeout(15_000) }))[0])).toBe(text);
      };
      await step("its WebSocket works, and 64 MiB each way", "D-522", async () => {
        await once(ws, "open", { signal: AbortSignal.timeout(15_000) });
        await echo("hello");
        const down = await fetch(`${url}/download`);
        expect(hash(new Uint8Array(await down.arrayBuffer()))).toBe(down.headers.get("x-sha256"));
        const body = randomBytes(64 * 2 ** 20);
        expect(await (await fetch(`${url}/upload`, { method: "POST", body })).text()).toBe(hash(body));
      });

      await step("no other name, no page of another site and no network reaches the app", "D-525", async () => {
        const before = await asked(first);
        const ask = (host: string, more = "") => `GET / HTTP/1.1\r\nHost: ${host}\r\n${more}\r\n`;
        expect(await statuses(at, [ask("evil.example")])).toEqual([403]);
        expect(await statuses(at, [ask(`localhost:${at}`, "Upgrade: websocket\r\nConnection: Upgrade\r\nOrigin: https://evil.example\r\n")])).toEqual([403]);
        expect(await asked(first)).toBe(before);
        // A browser posts the form of a page elsewhere through a connection that the app's own page opened.
        const form = `POST / HTTP/1.1\r\nHost: localhost:${at}\r\nOrigin: https://evil.example\r\nContent-Type: text/plain\r\nContent-Length: 2\r\n\r\nhi`;
        expect(await statuses(at, [ask(`localhost:${at}`), form])).toEqual([200, 403]);
        expect(await asked(first)).toBe(before + 1);
        for (const a of Object.values(networkInterfaces()).flat()) {
          if (a !== undefined && !a.internal && a.family === "IPv4") expect(await listens(at, a.address), a.address).toBe(false);
        }
      });

      await step("the web page opens and closes a port of this computer", "D-529", async () => {
        await phone.stepUp();
        const made = (await phone.web<Forward>("POST", "/v1/forwards", { port: second })).body;
        const open = await waitFor("the second port is open", async (seen) => {
          const f = (await phone.web<PortsStatus>("GET", "/v1/ports")).body.forwards.find((x) => x.forwardId === made.forwardId);
          seen.value = f;
          return f?.state === "open" ? f : undefined;
        }, { timeoutMs: 15_000 });
        expect(open.localPort).toBe(second + 1);
        expect(await page(`http://localhost:${second + 1}`)).toContain("It works");
        await phone.web("DELETE", `/v1/forwards/${made.forwardId}`);
        await waitFor("nothing listens for it any more", async () => ((await listens(second + 1)) ? undefined : true), { timeoutMs: 10_000 });
      });

      await step("the WebSocket still works after a quiet half minute", "D-521", async () => {
        await sleep(Math.max(0, since + QUIET_MS - Date.now()));
        await echo("still here");
        ws.close();
      });

      await step("the port goes with the app and comes back with it, with no command", "D-523", async () => {
        await apps[0]!.stop();
        await waitFor("the port is closed", async () => ((await listens(at)) ? undefined : true), { timeoutMs: 40_000 });
        apps[0] = run(first);
        await waitFor("the port is open again", async () => ((await listens(at)) ? true : undefined), { timeoutMs: 40_000 });
        expect(await page()).toContain("It works");
      });

      await step("who kills what has the port frees it, and the daemon goes on", "D-524", async () => {
        const daemon = laptop.daemon?.pid;
        const holds = execFileSync("ps", ["-axo", "pid=,ppid=,args="], { encoding: "utf8" })
          .split("\n")
          .map((line) => line.trim().split(/\s+/))
          .find(([, parent, ...args]) => Number(parent) === daemon && args.slice(-2).join(" ") === "daemon ports");
        expect(holds, "a process of its own").toBeDefined();
        process.kill(Number(holds![0]), "SIGKILL");
        const moved = await waitFor("the forward listens elsewhere", async (seen) => {
          const f = (JSON.parse(await laptop.cliOk("ports", "--json")) as PortsStatus).forwards.find((x) => x.port === first);
          seen.value = f;
          return f?.state === "open" && f.localPort !== null && f.localPort !== at ? f.localPort : undefined;
        }, { timeoutMs: 15_000 });
        expect(await listens(at), "the freed port").toBe(false);
        [at, url] = [moved, `http://localhost:${moved}`];
        expect(await page()).toContain("It works");
        expect(laptop.daemon?.running).toBe(true);
      });

      await step("a computer that the owner removes loses the port in the middle of a download", "auth.md §11", async () => {
        let [bytes, ended] = [0, false];
        const read = async () => {
          for await (const piece of (await fetch(`${url}/endless`)).body!) bytes += piece.length;
        };
        void read().catch(() => {}).then(() => (ended = true));
        await waitFor("the download runs", () => (bytes > 0 ? true : undefined), { timeoutMs: 15_000 });
        await s.device("Mac-mini"); // the last computer of a list stays on it
        await s.list!.remove(s.boot.laptop.device.deviceId);
        await waitFor("the download ends", () => (ended ? true : undefined), { timeoutMs: 10_000 });
        await waitFor("the port is closed", async () => ((await listens(at)) ? undefined : true), { timeoutMs: 10_000 });
      });
    } finally {
      for (const a of apps) await a.stop();
    }
  });
});
