// A trace: who has which text of notes.md while the hub lies to the second computer, and after that.
import { execFileSync } from "node:child_process";
import { appendFileSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe } from "vitest";
import { lookNow } from "../src/big-files.ts";
import { waitFor, sleep } from "../src/wait.ts";
import { attack } from "./red.ts";
import { gate, has, hostileWorld, put, SYNC_MS } from "./world.ts";

describe.skipIf(gate.binaries === null)("a trace", () => {
  const world = hostileWorld({ server: true });
  const PROJECT = "lab";
  const t0 = Date.now();
  const say = (m: string): void => appendFileSync("/tmp/zz.txt", `${((Date.now() - t0) / 1000).toFixed(1)} ${m}\n`);

  beforeAll(() => {
    const { one } = world();
    put(one, `${PROJECT}/.gitignore`, "out/\n");
    const git = (...args: string[]) =>
      execFileSync("git", args, { cwd: join(one.spacePath, PROJECT), env: { PATH: process.env.PATH ?? "", HOME: one.home, GIT_CONFIG_NOSYSTEM: "1" } });
    git("init", "-q", "-b", "main");
    git("add", ".");
    git("-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid", "commit", "-q", "-m", "one");
  });

  for (const wait of [0, 3000]) {
    attack(`an ordinary file is called a result, and the hub is honest ${wait} ms later`, async () => {
      const { hub, one, two, twoId, ns } = world();
      const name = `notes${wait}`;
      const path = `${PROJECT}/${name}.md`;
      let was = "";
      const look = (when: string): void => {
        const now = [one, two].map((l) => `${l.o.deviceName}: ` + readdirSync(join(l.spacePath, PROJECT)).filter((f) => f.startsWith(name)).map((f) => `${f}=${JSON.stringify(readFileSync(join(l.spacePath, PROJECT, f), "utf8"))}`).join(" ")).join("  ||  ");
        if (now !== was) say(`${when} ${now}`);
        was = now;
      };
      put(one, path, "the notes\n");
      await has(two, path, "the notes\n");
      look("first");
      const lie = hub.entry(twoId, ns, path, (e) => {
        say(`the lie: version ${e.version}, signed by ${e.signed?.by} at ${e.signed?.stamp} before ${e.signed?.before}`);
        e.result = true;
      });
      put(one, path, "the notes, with a day of work\n");
      await waitFor("the lie is told", () => (lie.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });
      for (const end = Date.now() + wait; Date.now() < end; await sleep(50)) look("the lie lasts");
      hub.honest();
      say("honest");
      await lookNow(two);
      say("looked");
      for (const end = Date.now() + 15000; Date.now() < end; await sleep(100)) look("after");
      say(`status of two: ${(await two.cli("status")).stdout}`);
      say(`history: ${await one.cliOk("history", join(one.spacePath, path), "--json")}`);
    });
  }
});
