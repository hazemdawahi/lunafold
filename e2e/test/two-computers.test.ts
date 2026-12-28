// Claude's setup with two computers (state.md §13.7, D-390 to D-393, D-870, D-874 to D-876), through the real router, two
// daemons and the runner. Two laptops with different setups end with the same one: each has what only the other had, and
// of a text the lines of both. Both are quiet after that; an edit is one commit and reaches the other; a wiped Claude
// folder deletes nothing; a skill deleted on one laptop goes from the other, which keeps a copy; and the server has what
// the hub holds, or nothing of it while Lunafold runs no sessions of its own.
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import type { Entry } from "../src/phone.ts";
import { sessionsOn } from "../src/position.ts";
import { step } from "../src/scenario.ts";
import { serverHolds } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
/** Three config passes of a daemon (one every fileSyncDebounceMs, 2 s). */
const QUIET_MS = 6_000;

if (gate.binaries === null) {
  it.skip(`two computers wait for: ${gate.missing.join("; ")}`, () => {});
}

function write(claudeDir: string, files: Record<string, string>): void {
  for (const [path, text] of Object.entries(files)) {
    mkdirSync(dirname(join(claudeDir, path)), { recursive: true });
    writeFileSync(join(claudeDir, path), text);
  }
}

describe.skipIf(gate.binaries === null)("Claude's setup with two computers", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("stops after one round, loses nothing and reaches the server", async () => {
    const s = stack();
    const { laptop, runner, phone, boot } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    /** The setup the hub holds: path below config/ → the name of the device that wrote it, and the head. */
    const hub = async (): Promise<{ head: number; writers: Record<string, string> }> => {
      const page = (await phone.bearer<{ asOfSeq: number; entries: Entry[] }>(laptop.deviceToken(), "GET", "/v1/ns/agt_claude/index?limit=1000&prefix=config")).body;
      const files = page.entries.filter((e) => e.kind === "file" && !/\/(redactions|skipped|manifest)\.json$/.test(e.path));
      return { head: page.asOfSeq, writers: Object.fromEntries(files.map((e) => [e.path.slice("config/".length), String(e.deviceName)])) };
    };
    const holds = (what: string, want: Record<string, string>) =>
      waitFor(what, async (seen) => {
        const { writers } = await hub();
        seen.value = writers;
        return JSON.stringify(Object.entries(writers).sort()) === JSON.stringify(Object.entries(want).sort()) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    const quiet = async () => {
      await sleep(QUIET_MS / 2); // the round that is still under way
      const { head } = await hub();
      await sleep(QUIET_MS);
      expect((await hub()).head, "commits while nobody changes anything").toBe(head);
      return head;
    };
    const [one, two] = [boot.laptop.device.name, "e2e-laptop-2"];
    /** Those files are on that computer's disk, with that text; null is none. */
    const has = (c: { claudeConfigDir: string }, want: Record<string, string | null>) =>
      waitFor(`${c.claudeConfigDir} has the setup`, (seen) => {
        const got = Object.fromEntries(Object.keys(want).map((p) => [p, existsSync(join(c.claudeConfigDir, p)) ? readFileSync(join(c.claudeConfigDir, p), "utf8") : null]));
        seen.value = got;
        return JSON.stringify(got) === JSON.stringify(want) ? true : undefined;
      }, { timeoutMs: SYNC_MS });

    await step("the first laptop's setup is at the hub", "config upload (config_upload.go)", async () => {
      write(laptop.claudeConfigDir, { "CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n", "skills/both/SKILL.md": "# both\n" });
      await holds("its three files", { "CLAUDE.md": one, "skills/pdf/SKILL.md": one, "skills/both/SKILL.md": one });
    });

    const added = await phone.bearer<{ device: typeof boot.laptop.device; token: string }>(boot.admin.token, "POST", "/v1/devices", { kind: "laptop", name: two });
    const second = new Laptop({ ...laptop.o, dir: join(s.runDir, "l2"), logFile: join(s.logsDir, "daemon2.log"), boot: { ...boot, laptop: added.body }, deviceName: two });
    try {
      const union = { "CLAUDE.md": two, "skills/pdf/SKILL.md": one, "skills/both/SKILL.md": one, "skills/web/SKILL.md": two };
      const merged = { "CLAUDE.md": "be brief\nbe kind\n", "skills/pdf/SKILL.md": "# pdf\n", "skills/both/SKILL.md": "# both\n", "skills/web/SKILL.md": "# web\n" };
      await step("a second laptop with another setup: both have the setup of both, and are quiet", "D-871, D-874", async () => {
        write(second.claudeConfigDir, { "CLAUDE.md": "be brief\nbe kind\n", "skills/both/SKILL.md": "# both\n", "skills/web/SKILL.md": "# web\n" });
        second.writeConfig();
        await second.storeToken(added.body.token);
        await second.start();
        await holds("the union", union);
        await has(second, merged);
        await has(laptop, merged);
        await quiet();
      });

      await step("an edit of a file of both is one commit", "D-390", async () => {
        const { head } = await hub();
        write(second.claudeConfigDir, { "skills/both/SKILL.md": "# both, better\n" });
        union["skills/both/SKILL.md"] = two;
        await holds("the second laptop's version", union);
        expect(await quiet()).toBe(head + 1);
        await has(laptop, { "skills/both/SKILL.md": "# both, better\n" });
      });

      await step("a skill that one laptop deletes is deleted on both, and the other keeps a copy", "D-392, D-876", async () => {
        rmSync(join(laptop.claudeConfigDir, "skills", "pdf"), { recursive: true });
        await holds("the rest", { "CLAUDE.md": two, "skills/both/SKILL.md": two, "skills/web/SKILL.md": two });
        await has(second, { "skills/pdf/SKILL.md": null, "skills/web/SKILL.md": "# web\n" });
        const kept = readdirSync(join(second.home, ".lunafold", "kept"), { recursive: true }).map(String);
        expect(kept.filter((p) => p.endsWith("skills/pdf/SKILL.md")), kept.join(", ")).toHaveLength(1);
        await quiet();
      });

      const rest = { "CLAUDE.md": "be brief\nbe kind\n", "skills/both/SKILL.md": "# both, better\n", "skills/web/SKILL.md": "# web\n" };
      await step("a wiped Claude folder that Claude fills again deletes nothing, and gets the setup back", "D-392, D-874", async () => {
        rmSync(second.claudeConfigDir, { recursive: true, force: true });
        await sleep(QUIET_MS / 2);
        write(second.claudeConfigDir, { "settings.json": '{"model":"opus"}\n' });
        const all = { "CLAUDE.md": two, "skills/both/SKILL.md": two, "skills/web/SKILL.md": two, "settings.json": two };
        await holds("the setup and the new file", all);
        await has(second, rest);
        await quiet();
        await holds("the same", all);
        await has(laptop, rest);
        expect((JSON.parse(readFileSync(join(laptop.claudeConfigDir, "settings.json"), "utf8")) as { model?: string }).model, "the setting of the other one").toBe("opus");
      });

      if (sessionsOn)
        await step("the server has what the hub holds", "config materialization (config_apply.go)", async () => {
          await phone.web("POST", "/v1/machine/start", {});
          await has(runner, { ...rest, "skills/pdf/SKILL.md": null });
        });
      else
        await step("the server has the files, and nothing of Claude's setup", "D-1091, machine.md §1.10", async () => {
          write(join(laptop.spacePath, "notes"), { "after.txt": "after the setup\n" });
          await serverHolds(s, "notes/after.txt");
          await has(runner, Object.fromEntries([...Object.keys(rest), "skills/pdf/SKILL.md", "settings.json"].map((path) => [path, null])));
        });
    } finally {
      await second.stop();
    }
  });
});
