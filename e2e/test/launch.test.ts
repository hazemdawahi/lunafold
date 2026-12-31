// Lunafold as people get it (contracts/launch.md), with the real hub, a real computer and a real server, and nothing woken:
// the owner, the page, the computer and the server knock at each door of what sleeps and get its refusal, while files and a
// job go on beside it. Each door by itself, with what an earlier version left behind it, is in router/test/asleep.test.ts.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import type { JobsResponse } from "../../contracts/ts/src/index.ts";
import { SLEEPING_CAPABILITIES } from "../../contracts/ts/src/launch.ts";
import { runOnce } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

/** The hub's own lists. Imported by name, so that the types of the Worker stay out of these. */
const { ASLEEP, PAGE_WRITES } = (await import(new URL("../../router/src/control/launch.ts", import.meta.url).href)) as { ASLEEP: Record<string, string[]>; PAGE_WRITES: string[] };

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 90_000;
const FOLDER = "shop";

if (gate.binaries === null) it.skip(`Lunafold as people get it waits for: ${gate.missing.join("; ")}`, () => {});

interface Refusal {
  error?: { code: string; message: string; details?: { reason?: string; feature?: string } };
}
/** Any status is an answer here: what the test wants to know is which. */
const ANY = Array.from({ length: 500 }, (_, i) => 100 + i);
const pathOf = (pattern: string, ns: string): string => pattern.replace("{ns}", ns).replace(/\{sha256\}/g, "a".repeat(64)).replace(/\{\w+\}/g, "x");

describe.skipIf(gate.binaries === null)("Lunafold as people get it", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", ownServer: { provider: "aws" } }));

  it("says of nothing that it is awake, and neither do its machines", async () => {
    const { phone } = stack();
    const status = await phone.status();
    expect([status.awake, status.agentSessions]).toEqual([undefined, undefined]);
    const known = await waitFor("both machines have said what they can", async (seen) => {
      const all = (await phone.devices()) as unknown as { name: string; presence: string; capabilities?: string[] }[];
      seen.value = all;
      return all.length >= 2 && all.every((d) => d.presence === "online" && (d.capabilities?.length ?? 0) > 0) ? all : undefined;
    }, { timeoutMs: SYNC_MS });
    for (const d of known) expect(d.capabilities!.filter((c) => c in SLEEPING_CAPABILITIES), d.name).toEqual([]);
  });

  it("files go between the computer and the server, and a job runs there", async () => {
    const { laptop, runner, space, phone } = stack();
    // Its own report says what system it has, and before that nothing starts there (jobs.md §15.8).
    const server = ((await phone.devices()) as unknown as { deviceId: string; name: string }[]).find((d) => d.name === MACHINE_NAME)!.deviceId;
    await waitFor("the server's first report", async () => ((await phone.bearer<JobsResponse>(laptop!.deviceToken(), "GET", "/v1/jobs")).body.reports?.some((r) => r.by === server) ? true : undefined), { timeoutMs: SYNC_MS });
    const [here, there] = [join(laptop!.spacePath, FOLDER), join(runner!.spaceRoot(space.davName), FOLDER)];
    mkdirSync(here);
    writeFileSync(join(here, "one.txt"), "from the computer\n");
    execFileSync("git", ["init", "-q", "--template=", here]);
    const job = await runOnce(laptop!.o.binaries.lunafold, ["run", MACHINE_NAME, "--without-env", "--", "sh", "-c", "cat one.txt > two.txt"], laptop!.env(), "", here);
    expect(job.code, job.stdout + job.stderr).toBe(0);
    const has = (at: string) =>
      waitFor(`${at} is there`, (seen) => {
        seen.value = existsSync(at) ? readFileSync(at, "utf8") : null;
        return seen.value === "from the computer\n" ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    await has(join(there, "one.txt"));
    await has(join(here, "two.txt"));
  }, 5 * 60_000);

  it("the hub refuses every route of what sleeps, whoever asks, and a page that changes a file", async () => {
    const { phone, boot, runner, router, space } = stack();
    await phone.stepUp();
    const before = [...(await phone.tree(space.spaceId)).values()];
    const by = { owner: boot.admin.token, computer: boot.laptop.token, server: readFileSync(join(runner!.stateDir, "device-token"), "utf8").trim() }; // the one that it has now (auth.md §11)
    const wrong: unknown[] = [];
    let knocks = 0;
    for (const [feature, routes] of Object.entries(ASLEEP)) {
      for (const route of routes) {
        const [method, pattern] = route.split(" ") as [string, string];
        const [path, body] = [pathOf(pattern, space.spaceId), method === "GET" || method === "DELETE" ? undefined : {}];
        const answers = [await phone.web<Refusal>(method, path, body, ANY)];
        for (const token of Object.values(by)) answers.push(await phone.bearer<Refusal>(token, method, path, body, ANY));
        const said = answers.map(({ status, body: b }) => [status, b.error?.details?.feature ?? b.error?.details?.reason ?? b.error?.code]);
        knocks += said.length;
        // Whoever may never use it hears that first; everybody else hears that it is not in this version.
        const refused = said.filter(([status, why]) => (status === 501 && why === feature) || (status === 403 && why === "sessions_off"));
        if (refused.length === 0 || said.some(([status]) => status !== 501 && status !== 403)) wrong.push([route, said]);
      }
    }
    for (const route of PAGE_WRITES) {
      const [method, pattern] = route.split(" ") as [string, string];
      const { status, body } = await phone.web<Refusal>(method, pathOf(pattern, space.spaceId), {}, ANY);
      knocks += 1;
      if (status !== 501 || body.error?.details?.feature !== "page_files") wrong.push([route, status, body]);
    }
    expect(wrong).toEqual([]);
    expect(knocks).toBeGreaterThan(100);
    expect([...(await phone.tree(space.spaceId)).values()], "no knock changed a file").toEqual(before);
    for (const method of ["OPTIONS", "PROPFIND", "PUT"]) {
      const res = await fetch(`${router.url}/dav/${space.davName}/x.txt`, { method, ...(method === "PUT" && { body: "x" }) });
      expect([method, res.status, res.headers.get("www-authenticate")]).toEqual([method, 501, null]);
    }
  }, 5 * 60_000);
});
