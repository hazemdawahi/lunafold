// Ctrl-C while the number stands: the request is taken back, so that no phone asks for a computer that is gone.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, expect, it } from "vitest";

const here = dirname(fileURLToPath(import.meta.url));
const ends: (() => void)[] = [];
afterEach(() => {
  for (const end of ends.splice(0)) end();
});

/** A hub that takes the request and gets no yes. `withdraw`: whether it answers when the request is taken back. */
async function hub(withdraw: boolean) {
  const calls: { call: string; body: Record<string, unknown> }[] = [];
  const server = createServer((req, res) => {
    let text = "";
    req.on("data", (d) => (text += d));
    req.on("end", () => {
      const call = `${req.method} ${req.url}`;
      calls.push({ call, body: text === "" ? {} : (JSON.parse(text) as Record<string, unknown>) });
      const say = (status: number, body?: unknown) => res.writeHead(status, { "content-type": "application/json", date: new Date().toUTCString() }).end(body === undefined ? undefined : JSON.stringify(body));
      const expiresAt = Date.now() + 600_000;
      if (call === "GET /v1/health") return say(200, { ok: true, version: "1.2.3", now: Date.now() });
      if (call === "POST /v1/join-requests") return say(201, { requestId: "jrq_01m9zn3d1c0000000000000002", host: "hub.example.com", expiresAt });
      if (call.endsWith("/withdraw")) return withdraw ? say(204) : undefined;
      return say(200, { state: "asks", expiresAt });
    });
  });
  await new Promise<void>((ready) => server.listen(0, "127.0.0.1", ready));
  ends.push(() => (server.closeAllConnections(), server.close()));
  return { calls, url: `http://127.0.0.1:${(server.address() as AddressInfo).port}` };
}

it.each<[string, boolean, Record<string, string>?]>([
  ["and the hub hears it", true],
  ["and so it does without sessions of our own", true, {}],
  ["and the end does not wait for a hub that is silent", false],
])("Ctrl-C while the number stands takes the request back, %s", async (_, answers, sessions = { LUNAFOLD_SESSIONS: "on" }) => {
  const { calls, url } = await hub(answers);
  const dir = mkdtempSync(join(tmpdir(), "lunafold-join-stop-"));
  ends.push(() => rmSync(dir, { recursive: true, force: true }));
  writeFileSync(join(dir, "package.json"), JSON.stringify({ version: "1.2.3" }));
  const home = join(dir, "home");
  const child = spawn(process.execPath, ["--experimental-transform-types", "--disable-warning=ExperimentalWarning", join(here, "program.ts")], {
    env: { PATH: "/usr/bin:/bin", HOME: home, ROOT: dir, HUB: url, LINE: "hub.example.com/K7QM-4XWP", TMPDIR: dir, ...sessions },
    stdio: ["ignore", "pipe", "pipe"],
  });
  ends.push(() => child.kill("SIGKILL"));
  let text = "";
  let asked = false;
  const end = new Promise<number | null>((resolve) => child.on("close", resolve));
  for (const out of [child.stdout, child.stderr]) {
    out.setEncoding("utf8").on("data", (d: string) => {
      text += d;
      if (asked || !text.includes("Waiting for your yes")) return;
      asked = true;
      child.kill("SIGINT");
    });
  }
  expect(await end, text).toBe(130);
  const claims = calls.filter((c) => c.call.endsWith("/withdraw"));
  expect(claims.map((c) => c.call)).toEqual(["POST /v1/join-requests/jrq_01m9zn3d1c0000000000000002/withdraw"]);
  const claim = String(claims[0]?.body.claim);
  expect(claim).toMatch(/^[\w-]{43}$/);
  // The line is used up: the same command would only say so.
  expect(text.replace(/\s+/g, " ")).toContain("Stopped. Nothing was created or changed. Make a new line in Lunafold, under Add a computer.");
  expect(text).toMatch(/^ {6}\d \d \d$/m);
  expect(text).not.toContain(claim);
  const left = readdirSync(join(home, ".lunafold"));
  expect(left.filter((name) => name !== "setup-state.json")).toEqual([]);
  if (existsSync(join(home, ".lunafold/setup-state.json"))) expect(readFileSync(join(home, ".lunafold/setup-state.json"), "utf8")).not.toContain(claim);
  expect(readdirSync(home)).toEqual([".lunafold"]);
});
