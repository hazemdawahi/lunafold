// Chaos: the hub dies in the moment after its answer (contracts/files-api.md §5, §6). What it called saved or stored is there
// when it is back, although no computer is on that could send it once more.
import { createHash, randomBytes } from "node:crypto";
import { beforeAll, describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { killLaptop } from "./lib/power-faults.ts";
import { editorSave } from "./lib/sessions-checks.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const ROUNDS = 4;

if (gate.binaries === null) it.skip(`a hub that dies right after its answer waits for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("the hub dies right after its answer, and no computer is on", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  beforeAll(() => killLaptop(stack().laptop!));

  it("the last file that it saved is there", async () => {
    const { phone, router, space } = stack();
    for (let n = 1; n <= ROUNDS; n++) {
      const [path, text] = [`kept-${n}.md`, `the words of round ${n}\n`];
      const saved = await editorSave(phone, space.spaceId, path, text, { absent: true });
      await router.kill();
      expect(saved.status, JSON.stringify(saved.body)).toBe(200);
      await router.start();
      expect((await phone.download(space.spaceId, path)).toString(), `round ${n}`).toBe(text);
    }
  });

  it("the last bytes that it called stored are there", async () => {
    const { phone, router, laptop } = stack();
    const token = laptop!.deviceToken();
    for (let n = 1; n <= ROUNDS; n++) {
      const bytes = randomBytes(200_000);
      const sha = createHash("sha256").update(bytes).digest("hex");
      const put = await fetch(`${phone.url}/v1/blobs/${sha}`, { method: "PUT", headers: { authorization: `Bearer ${token}`, "content-type": "application/octet-stream" }, body: new Uint8Array(bytes) });
      await router.kill();
      expect(put.status).toBe(201);
      await router.start();
      const { body } = await phone.bearer<{ missing: string[] }>(token, "POST", "/v1/blobs/missing", { sha256s: [sha] });
      expect(body.missing, `round ${n}`).toEqual([]);
    }
  });
});
