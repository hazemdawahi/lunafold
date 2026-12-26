// What a join adds to setup's ways out: the program that checks the yes, a hub that nobody knows yet, and the disk.
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { nodeFs } from "../../src/io/fs.ts";
import { routerClient } from "../../src/io/router-client.ts";
import { look, lunafoldCli } from "../../src/io/tools.ts";
import type { JoinCheck } from "../../src/io/types.ts";
import { fakeExec } from "../helpers/fake-exec.ts";

const CHECK: JoinCheck = {
  yes: { statement: "{}", clientDataJSON: "e30", authenticatorData: "ZGF0YQ", signature: "c2ln" },
  passkeys: [],
  host: "hub.example.com",
  requestId: "jrq_01m9zn3d1c0000000000000002",
  claim: "claim-that-nobody-sees",
  name: "MacBook-Air",
  number: "482",
  sealPrivate: "a-key-that-nobody-sees",
  now: 1,
};
const hubThat = (answer: () => Response) => routerClient(async () => answer(), "https://hub.example.com", "test");
const json = (status: number, body: unknown, headers: Record<string, string> = {}) => new Response(JSON.stringify(body), { status, headers });

it("the check of the yes: the claim and the seal key go over stdin alone, and only exit 0 with ok is a yes", async () => {
  const { exec, ran } = fakeExec(() => ({ stdout: '{"result":"ok"}\n' }));
  expect(await lunafoldCli(exec).joinCheck("/b/lunafold", CHECK)).toEqual({ result: "ok" });
  expect(ran).toMatchObject([{ cmd: "/b/lunafold", args: ["join-check"], opts: { stdin: JSON.stringify(CHECK), timeoutMs: DEFAULTS.setupHttpTimeoutMs } }]);
  for (const secret of [CHECK.claim, CHECK.sealPrivate]) expect(JSON.stringify([ran[0]?.args, ran[0]?.opts?.env])).not.toContain(secret);
  const says = (code: number, stdout: string) => lunafoldCli(fakeExec(() => ({ code, stdout, stderr: "it broke" })).exec).joinCheck("/b", CHECK);
  expect(await says(0, '{"result":"ok","oldTokenSha256":"0e7e"}')).toEqual({ result: "ok", oldTokenSha256: "0e7e" });
  expect(await says(1, '{"result":"false","reason":"host"}')).toEqual({ result: "false" });
  expect(await says(1, '{"result":"wrong_number"}')).toEqual({ result: "wrong_number" });
  for (const [code, stdout] of [[1, '{"result":"ok"}'], [0, ""], [0, "ok"], [0, '{"result":"yes"}'], [2, "null"]] as const) {
    await expect(says(code, stdout), stdout).rejects.toMatchObject({ code: "join_check_failed" });
  }
});

it("a hub refuses this computer only where the program says so, and it is asked once", async () => {
  const status = '{"deploymentId":"dep_1","devices":[],"spaces":[]}';
  for (const [code, stdout, says] of [[3, "", "refused"], [0, status, JSON.parse(status)], [0, "", null], [1, status, null], [143, "", null]] as const) {
    const { exec, ran } = fakeExec(() => ({ code, stdout }));
    expect(await look(exec).hub("/b")).toEqual(says);
    expect(ran.map((r) => r.args)).toEqual([["first-look", "--hub"]]);
  }
});

it("a folder that takes the place of another is another one", async () => {
  const dir = mkdtempSync(join(tmpdir(), "lunafold-which-"));
  const [fs, dev] = [nodeFs(), join(dir, "dev")];
  await fs.mkdir(dev, 0o755);
  const was = (await fs.stat(dev))?.id;
  writeFileSync(join(dev, "a"), "x");
  expect((await fs.stat(dev))?.id).toBe(was);
  await fs.rename(dev, join(dir, "old"));
  await fs.mkdir(dev, 0o755);
  expect((await fs.stat(dev))?.id).not.toBe(was);
  expect((await fs.stat(join(dir, "old")))?.id).toBe(was);
  rmSync(dir, { recursive: true });
});

it("a hub's clock is its own, and a page that is no hub is told from one that is away", async () => {
  const date = "Wed, 23 Dec 2026 20:00:00 GMT";
  expect(await hubThat(() => json(200, { ok: true }, { date })).clock()).toBe(Date.parse(date));
  await expect(hubThat(() => new Response("<html>", { status: 200 })).clock()).rejects.toMatchObject({ retryable: false });
  await expect(hubThat(() => json(404, {})).clock()).rejects.toMatchObject({ retryable: false });
  await expect(hubThat(() => json(503, {})).clock()).rejects.toMatchObject({ retryable: true });
});

it("an answer without end is cut off", async () => {
  let sent = 0;
  const piece = new Uint8Array(1 << 20).fill(32);
  const endless = new ReadableStream<Uint8Array>({ pull: (to) => (sent++, to.enqueue(piece)) });
  await expect(hubThat(() => new Response(endless)).call("GET", "/v1/join-requests/x", null)).rejects.toMatchObject({ code: "invalid_response", retryable: false });
  expect(sent * piece.byteLength).toBeLessThan(DEFAULTS.commitBodyMaxBytes + 4 * piece.byteLength);
});

it("a refusal says how the request stands", async () => {
  const no = () => json(409, { error: { code: "invalid_state", message: "no", details: { state: "no_passkey" } } });
  await expect(hubThat(no).call("POST", "/v1/join-requests", null, {})).rejects.toMatchObject({ status: 409, code: "invalid_state", state: "no_passkey" });
});

it("the disk says its room, and nothing where there is none", async () => {
  const dir = mkdtempSync(join(tmpdir(), "lunafold-space-"));
  const space = await nodeFs().space(dir);
  expect(space?.free).toBeGreaterThan(0);
  expect(space?.total).toBeGreaterThanOrEqual(space?.free ?? Infinity);
  expect(await nodeFs().space(join(dir, "none"))).toBeNull();
  rmSync(dir, { recursive: true });
});
