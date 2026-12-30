// A server holds the whole folder after a clear yes, and nothing before it or after its removal (contracts/whole-folder.md), with the
// real hub, daemon, command line and runners. One server comes in without the yes, one had everything before there was a yes: both
// wait, and what lies on their disks goes up once the yes is there. One is removed while it is off, and comes back with its old key.
import { execFile } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { requestJson } from "../src/http.ts";
import { runOnce, type Runner } from "../src/instances.ts";
import { ownServer } from "../src/own-server.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { startStack, type AddedServer } from "../src/stack.ts";
import { SERVER_BIN_ENV, SERVER_DATA_ENV } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const LONG_MS = 90_000;
const B = "build-box";
const C = "gpu-box";
const SECRET = "e2e-canary-removed";

if (gate.binaries === null) it.skip(`the yes to the whole folder waits for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("a server that holds the whole folder", () => {
  const t = ownServer(useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", ownServer: { provider: "aws" }, laptopRoom: true })));
  let b: AddedServer;
  let c: AddedServer;

  const rootOf = (r: Runner): string => r.spaceRoot(t.parts().s.space.davName);
  const text = (root: string, path: string): string | null => (existsSync(join(root, path)) ? readFileSync(join(root, path), "utf8") : null);
  const write = (root: string, path: string, words: string): void => {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), words);
  };
  const has = (what: string, root: string, path: string, want: string) =>
    waitFor(what, (seen) => {
      seen.value = text(root, path);
      return seen.value === want ? true : undefined;
    }, { timeoutMs: LONG_MS });
  /** A new file of the computer is on the server that has the yes, and a moment later: then it would be on any other one too. */
  const othersGoOn = async (path: string): Promise<void> => {
    const { s, laptop } = t.parts();
    write(laptop.spacePath, path, `${path}\n`);
    await has("the server with the yes has the file", rootOf(s.runner!), path, `${path}\n`);
    await sleep(3_000);
  };
  const lunafold = async (...args: string[]) => {
    const { laptop } = t.parts();
    const { code, stdout, stderr } = await runOnce(laptop.o.binaries.lunafold, args, laptop.env(), "", join(laptop.spacePath, "shop"));
    return { code, said: stdout + stderr };
  };
  const waitsForYes = async (server: AddedServer, name: string, address: string): Promise<void> => {
    const line = `${name} waits for your yes. To give it: npx lunafold add ${address}`;
    expect((await lunafold("machines")).said).toContain(line);
    const run = await lunafold("run", name, "--", "sh", "-c", "echo ran > ran.txt");
    expect(run.code).not.toBe(0);
    expect(run.said).toContain(line);
    expect(existsSync(join(rootOf(server.runner), "shop", "ran.txt"))).toBe(false);
  };

  it("one that comes in without the yes gets nothing, sends nothing, and has everything after it", async () => {
    const { s, laptop } = t.parts();
    await t.ready();
    write(laptop.spacePath, "shop/one.txt", "one\n");
    write(laptop.spacePath, "blog/post.txt", "a post\n");
    b = await s.addServer(B, laptop, {}, false);
    write(rootOf(b.runner), "shop/left.txt", "a command of before left this\n");
    await othersGoOn("shop/two.txt");

    await step("it waits", "whole-folder.md §2", async () => {
      expect(readdirSync(rootOf(b.runner), { recursive: true }).map(String).sort(), "nothing came to its disk").toEqual(["shop", join("shop", "left.txt")]);
      expect(existsSync(join(laptop.spacePath, "shop", "left.txt")), "and nothing went up").toBe(false);
      await waitsForYes(b, B, "dev@server-2.invalid");
    });

    await step("the yes", "whole-folder.md §1: `lunafold add --whole-folder`, as setup calls it", async () => {
      expect(await lunafold("add", "--whole-folder", b.deviceId)).toEqual({ code: 0, said: "{}\n" });
      await has("the first project", rootOf(b.runner), "shop/one.txt", "one\n");
      await has("and one where nothing ever ran", rootOf(b.runner), "blog/post.txt", "a post\n");
      await has("what lay there is on the computer", laptop.spacePath, "shop/left.txt", "a command of before left this\n");
      expect((await lunafold("machines")).said).not.toContain("waits for your yes");
    });
  }, 6 * LONG_MS);

  it("one that had everything before there was a yes keeps it and waits, and an edit there goes up after the yes", async () => {
    const { s, laptop } = t.parts();
    c = await s.addServer(C);
    await has("it has the folder", rootOf(c.runner), "blog/post.txt", "a post\n");
    await c.stop();
    write(rootOf(c.runner), "blog/post.txt", "edited on the server\n");
    write(rootOf(c.runner), "blog/new.txt", "new on the server\n");
    // An admin's code gives the same server a new key and no yes, which is how one from before the yes stands at the hub.
    const { code } = (await s.phone.bearer<{ code: string }>(s.boot.admin.token, "POST", "/v1/enrollment-codes", { kind: "machine", name: C, deviceId: c.deviceId })).body;
    const { token } = (await requestJson<{ token: string }>(`${s.router.url}/v1/enroll`, { body: { code, appVersion: "0.0.0", os: "linux", arch: "arm64" } })).body;
    writeFileSync(join(c.runner.data, "state", "device-token"), `${token}\n`, { mode: 0o600 });
    write(laptop.spacePath, "blog/more.txt", "more\n");
    await c.start();
    await waitFor("it is connected", async (seen) => {
      const d = ((await s.phone.devices()) as { deviceId: string; presence?: string }[]).find((x) => x.deviceId === c.deviceId);
      seen.value = d?.presence;
      return d?.presence === "online" ? true : undefined;
    }, { timeoutMs: LONG_MS });
    await othersGoOn("shop/three.txt");
    expect([text(rootOf(c.runner), "blog/more.txt"), text(rootOf(c.runner), "shop/three.txt")], "nothing new comes").toEqual([null, null]);
    expect([text(rootOf(c.runner), "blog/post.txt"), text(rootOf(c.runner), "shop/one.txt")], "what it has stays").toEqual(["edited on the server\n", "one\n"]);
    expect([text(laptop.spacePath, "blog/post.txt"), text(laptop.spacePath, "blog/new.txt")], "nothing goes up").toEqual(["a post\n", null]);
    await waitsForYes(c, C, "dev@server-3.invalid");

    expect((await lunafold("add", "--whole-folder", c.deviceId)).code).toBe(0);
    await has("the edit is on the computer", laptop.spacePath, "blog/post.txt", "edited on the server\n");
    await has("and the new file", laptop.spacePath, "blog/new.txt", "new on the server\n");
    await has("the server has what it missed", rootOf(c.runner), "blog/more.txt", "more\n");
  }, 6 * LONG_MS);

  it("one that is removed while it is off comes back with its old key: no file, no command, no value, and its values are emptied", async () => {
    const { s, laptop, phone } = t.parts();
    const run = promisify(execFile);
    const values = async (...args: string[]) => {
      const server = { [SERVER_BIN_ENV]: gate.binaries!.lunafold, [SERVER_DATA_ENV]: b.runner.data };
      await run(gate.binaries!.lunafold, ["values", ...args], { cwd: join(laptop.spacePath, "shop"), env: { ...laptop.env(), ...server }, timeout: 60_000 });
    };
    write(laptop.spacePath, "shop/.env", `API_KEY=${SECRET}-1\n`);
    await values("trust", "--ssh", "owner@box");
    await values("send");
    expect(text(rootOf(b.runner), "shop/.env"), "the yes to the folder is none to a value").toBeNull();
    await phone.allowValues({ spaceId: s.space.spaceId, root: "shop" }, b.deviceId);
    await waitFor("the value on the server", (seen) => {
      seen.value = text(rootOf(b.runner), "shop/.env") === null ? "no file" : "a file";
      return text(rootOf(b.runner), "shop/.env")?.includes(`${SECRET}-1`) ? true : undefined;
    }, { timeoutMs: LONG_MS });

    await b.kill();
    await phone.removeDevice(b.deviceId);
    write(laptop.spacePath, "shop/.env", `API_KEY=${SECRET}-2\n`);
    await values("send");
    write(laptop.spacePath, "shop/one.txt", "changed after the removal\n");
    await b.start();
    await b.says("refused", LONG_MS);
    await othersGoOn("shop/after.txt");
    const run2 = await lunafold("run", B, "--", "sh", "-c", "echo ran > ran.txt");
    expect(run2.code).not.toBe(0);
    await waitFor("its values are emptied", (seen) => {
      seen.value = text(rootOf(b.runner), "shop/.env")?.replaceAll(SECRET, "<value>");
      return text(rootOf(b.runner), "shop/.env")?.includes(SECRET) ? undefined : true;
    }, { timeoutMs: LONG_MS });
    expect([text(rootOf(b.runner), "shop/after.txt"), text(rootOf(b.runner), "shop/ran.txt")], "no file and no command").toEqual([null, null]);
    expect(text(rootOf(b.runner), "shop/one.txt"), "a file that it had stays as it was: nobody can promise more").toBe("one\n");
  }, 6 * LONG_MS);
});
