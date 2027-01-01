// The scripts for real machines that need no hub, each as a person runs it: the phone, the real agent's conversation file,
// what is judged of a training, and what may stand in a file that is shown to others.
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { createHash } from "node:crypto";
import { appendFileSync, copyFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { E2E_ROOT } from "../../src/paths.ts";
import { withoutSecrets } from "../lib/common.ts";
import { timeRead } from "../hour.ts";
import { checkTraining } from "../training.ts";
import { compare } from "../transcript.ts";
import { Script } from "./script.ts";

let home: string;
let folder: string;
const result = (): string => readFileSync(join(home, "state", "results", readdirSync(join(home, "state", "results"))[0]!), "utf8");
const dir = (): string => join(folder, "lunafold-training-test");
const env = (): Record<string, string> => ({ HOME: home, LUNAFOLD_E2E_STATE_DIR: join(home, "state") });

beforeEach(() => {
  home = mkdtempSync(join(tmpdir(), "lunafold-real-"));
  folder = join(home, "linked");
  mkdirSync(folder);
  mkdirSync(join(home, ".lunafold"));
  writeFileSync(join(home, ".lunafold", "config.json"), JSON.stringify({ routerUrl: "https://hub.someone.workers.dev", spaces: [{ path: folder, name: "linked" }] }));
});
afterEach(() => rmSync(home, { recursive: true, force: true }));

describe("without --yes", () => {
  it.each([["hub.ts", "--account", "x"], ["sleep.ts", "--server", "gpu-box"], ["training.ts"], ["hour.ts", "--server", "gpu-box"], ["phone.ts"]])("%s says what it would do, and does nothing", async (name, ...args) => {
    const script = new Script(name, args, { ...env(), LUNAFOLD_SESSIONS: "on" });
    expect(await script.end()).toBe(0);
    expect(script.out).toContain("Nothing was done. To start, add --yes.");
    expect(script.out).not.toMatch(/HOLDS|BROKEN|STOPPED/);
    // The runs in the linked folder say which one it is, so that nobody starts them in the folder they work in.
    if (name !== "hub.ts") expect(script.out).toContain(`Your linked folder: ${folder}\nIts hub: https://hub.someone.workers.dev\n`);
    expect(readdirSync(folder)).toEqual([]);
    expect(existsSync(join(home, "state"))).toBe(false);
  });
});

// As people get Lunafold: what these two are about is a session that Lunafold runs itself.
it.each([["phone.ts"], ["sleep.ts", "--night"]])("%s ends at once where Lunafold runs no sessions itself", async (name, ...args) => {
  const script = new Script(name, [...args, "--yes"], env());
  expect(await script.end()).toBe(2);
  expect(script.out).toContain("needs a session that Lunafold runs itself, and this Lunafold runs none");
  expect(readdirSync(folder)).toEqual([]);
});

describe("the phone", () => {
  // The agent's part: a yes on the phone runs the command.
  const yes = (word: string): void => void execFileSync("sh", [join(folder, "lunafold-phone-test", "answer.sh"), word]);
  const start = (): Script => new Script("phone.ts", ["--yes", "--no-night", "--quiet", "1"], { ...env(), LUNAFOLD_SESSIONS: "on" });

  it("holds when each answer counted once, and removes its folder", async () => {
    const script = start();
    await script.says("answer.sh walk");
    yes("walk");
    await script.says("answer.sh flight");
    yes("flight");
    await script.says("Type yes to go on");
    script.answer("yes");
    expect(await script.end()).toBe(0);
    expect(script.out.trimEnd().endsWith("HOLDS")).toBe(true);
    expect(existsSync(join(folder, "lunafold-phone-test"))).toBe(false);
    expect(result()).toContain("| walk | once |");
  });

  it("is broken when one answer counted twice", async () => {
    const script = start();
    await script.says("answer.sh walk");
    yes("walk");
    yes("walk");
    await script.says("answer.sh flight");
    yes("flight");
    await script.says("Type yes to go on");
    script.answer("no");
    expect(await script.end()).toBe(1);
    expect(script.out).toContain('BROKEN: the answer "walk" counted 2 times');
    expect(existsSync(join(folder, "lunafold-phone-test"))).toBe(true);
    expect(result()).not.toContain("someone.workers.dev");
  });

  it("is broken when an answer also counted on a second machine", async () => {
    const script = start();
    await script.says("answer.sh walk");
    yes("walk");
    await script.says("answer.sh flight");
    // The second machine had the first answer already. What it adds comes home as a conflict copy.
    const own = join(folder, "lunafold-phone-test", "answers.txt");
    const copy = own.replace(".txt", " (conflict from Server 2026-12-25 100000).txt");
    copyFileSync(own, copy);
    appendFileSync(copy, "flight 2026-12-25T10:00:00Z 7\n");
    yes("flight");
    await script.says("Type yes to go on");
    script.answer("no");
    expect(await script.end()).toBe(1);
    expect(script.out).toContain('BROKEN: the answer "flight" counted 2 times\n');
    expect(result()).toContain("| walk | once |");
  });
});

describe("a real agent's conversation file", () => {
  const first = '{"type":"user","message":"a secret plan"}\n{"type":"assistant"}\n';
  let file: string;
  let agent: ChildProcess | null = null;
  beforeEach(() => writeFileSync((file = join(home, "conversation.jsonl")), first));
  afterEach(() => agent?.kill("SIGKILL"));

  it("sees that a file only grew, and shows the kinds of lines and none of the words", async () => {
    const script = new Script("transcript.ts", [file, "--yes", "--quiet", "1"], env());
    await script.says("press Enter");
    appendFileSync(file, '{"type":"system","subtype":"init","text":"another secret"}\n');
    script.answer("");
    expect(await script.end()).toBe(0);
    expect(script.out).toContain("Added: system/init once");
    expect(`${script.out}${result()}`).not.toContain("secret");
  });

  it("sees that an old line was changed", async () => {
    const script = new Script("transcript.ts", [file, "--yes", "--quiet", "1"], env());
    await script.says("press Enter");
    writeFileSync(file, first.replace("assistant", "summary"));
    script.answer("");
    expect(await script.end()).toBe(1);
    expect(script.out).toContain("BROKEN: the agent changed line 2 of 2, which stood there before");
  });

  // An agent that writes one more line when it is asked to end, and needs `ms` for it.
  const agentThatNeeds = async (ms: number): Promise<number> => {
    const code = `process.on("SIGTERM", () => setTimeout(() => { require("fs").appendFileSync(${JSON.stringify(file)}, '{"type":"user"}\\n'); process.exit(); }, ${ms})); setInterval(() => {}, 1000); console.log("ready");`;
    agent = spawn(process.execPath, ["-e", code], { stdio: ["ignore", "pipe", "ignore"] });
    await new Promise((resolve) => agent!.stdout?.once("data", resolve));
    return agent.pid!;
  };

  it("says how long an agent needs to end, and what it writes then", async () => {
    const script = new Script("transcript.ts", [file, "--stop", String(await agentThatNeeds(300)), "--yes", "--quiet", "1"], env());
    expect(await script.end()).toBe(0);
    // It says which process that is: its start and its name.
    expect(script.out).toMatch(/It asks the process \d+ to end, as Lunafold does before a move: .* 20\d\d +\S/);
    expect(script.out).toMatch(/The agent ended after 0\.\d s/);
    expect(script.out).toContain("Added: user once");
  });

  it("is broken when the agent needs longer than Lunafold waits", async () => {
    const script = new Script("transcript.ts", [file, "--stop", String(await agentThatNeeds(5_500)), "--yes", "--quiet", "1"], env());
    expect(await script.end()).toBe(1);
    expect(script.out).toMatch(/BROKEN: the agent needed 5\.\d s to end, and Lunafold waits 5\.0 s/);
  });

  it("compares two copies line by line", () => {
    expect(compare("a\n", "a\nb\n")).toEqual({ kept: true, added: ["half a line"], changedAt: null });
    expect(compare("a\nb\n", "a\n")).toMatchObject({ kept: false, changedAt: 2 });
  });
});

describe("a training", () => {
  const log = (lines: string[], name = "log.txt"): void => {
    mkdirSync(dir(), { recursive: true });
    writeFileSync(join(dir(), name), `${lines.join("\n")}\n`);
  };
  const steps = (n: number, id = 7, from = 1_000): string[] => Array.from({ length: n }, (_, i) => `${from + i * 3} ${i + 1} ${id}`);

  it("holds for what the pretended training really writes, once", () => {
    mkdirSync(dir());
    copyFileSync(join(E2E_ROOT, "real", "training.sh"), join(dir(), "training.sh"));
    const train = (): void => void execFileSync("sh", [join(dir(), "training.sh"), "11"], { env: { PATH: process.env.PATH ?? "", LUNAFOLD_TRAINING_EVERY: "0" } });
    train();
    expect(checkTraining(dir(), 11).broken).toEqual([]);
    expect(checkTraining(dir(), 11).lines[1]).toBe("- 1 files of 8 MB came home whole");
    // One byte is enough.
    const file = join(dir(), "checkpoint-1.bin");
    const bytes = readFileSync(file);
    bytes[5]! ^= 1;
    writeFileSync(file, bytes);
    expect(checkTraining(dir(), 11).broken).toEqual(["1 of 1 files are missing or damaged: checkpoint-1.bin"]);
    // A second start hides nothing of the first.
    train();
    expect(checkTraining(dir(), 11).broken[0]).toBe("the training was started 2 times");
  });

  it("is broken when it was also started on a second machine", () => {
    log([...steps(20), "1061 end 7"]);
    log(steps(5, 8, 1_010), "log (conflict from Server 2026-12-25 100000).txt");
    expect(checkTraining(dir(), 1).broken).toEqual(["the training was started 2 times"]);
  });

  it.each([
    ["it stood still", [...steps(10), "1060 11 7", ...steps(10, 7, 1_063).map((l, i) => l.replace(/ \d+ /, ` ${i + 12} `)), "1100 end 7"], /stood still for 33 s/],
    ["it was started twice", [...steps(10), ...steps(20, 8, 1_031), "1095 end 8"], /was started 2 times/],
    ["it stopped before its end", steps(12), /stopped after 12 of 20 steps/],
    ["a step is missing", [...steps(20).toSpliced(4, 1), "1061 end 7"], /steps are missing/],
  ])("is broken when %s", (_, lines, why) => {
    log(lines);
    expect(checkTraining(dir(), 1).broken.join("; ")).toMatch(why);
  });
});

it.each([["hour.ts"], ["sleep.ts"]])("%s needs a server with a name", async (name) => {
  const script = new Script(name, ["--yes"], env());
  expect(await script.end()).toBe(2);
  expect(script.out).toContain("STOPPED: name your server with --server");
  expect(readdirSync(folder)).toEqual([]);
});

describe("the hour with a running command", () => {
  it("goes on with the lid once lunafold jobs says it, while lunafold run still waits for the files", async () => {
    const id = "job_01mb9bpxfexwf8x1d3xe668sqb";
    const bin = join(home, ".lunafold", "bin");
    mkdirSync(bin);
    writeFileSync(join(bin, "lunafold"), `#!/bin/sh
case "$1" in
  machines) echo '{"machines":[{"name":"gpu-box","kind":"machine","state":"online","thisComputer":false}]}' ;;
  run)
    echo "gpu-box has your command (${id}). It goes on when you leave here. It is getting ready: waiting for your files. Keep this computer on until lunafold jobs says that you can close it."
    exec sleep 300 ;;
  jobs)
    echo "sh training.sh on gpu-box (${id}): getting ready."
    if [ -e "$HOME/asked" ]; then echo "You can close this computer."; else echo "Keep this computer on: sh training.sh on gpu-box still needs it."; fi
    touch "$HOME/asked" ;;
esac
`, { mode: 0o755 });
    const script = new Script("hour.ts", ["--server", "gpu-box", "--yes"], env());
    await script.says("Ready? Type yes");
    script.answer("yes");
    await script.says("Close the lid now. Open it again");
    expect(script.out).toMatch(/This looks with "lunafold jobs" until it says that you can close this computer, for up to 10 min\.\n  lunafold jobs: You can close this computer\.\n  Close the lid now/);
    // Who ends the script hears what goes on without it.
    script.process.kill("SIGTERM");
    await script.end();
    expect(script.out).toContain(`To end it: lunafold jobs stop ${id}.`);
  }, 120_000);

  it("finds the last step in what another computer read, also as PowerShell writes it", () => {
    const text = "sh training.sh 60 on gpu-box (job_1): runs since 10:00.\r\nIts output:\r\n1767100000 1 42\r\n1767100003 2 42\r\n";
    expect(timeRead(Buffer.from(text))).toBe(1_767_100_003);
    expect(timeRead(Buffer.from(`\ufeff${text}`, "utf16le"))).toBe(1_767_100_003);
    expect(timeRead(Buffer.from("no command is called that"))).toBe(0);
  });

  // e2e/windows/training.test.ts does the same with training.ps1 on Windows.
  it("notes what the command read", () => {
    mkdirSync(dir());
    copyFileSync(join(E2E_ROOT, "real", "training.sh"), join(dir(), "training.sh"));
    writeFileSync(join(dir(), "input.bin"), "new");
    const out = execFileSync("sh", [join(dir(), "training.sh"), "1", "0"], { env: { PATH: process.env.PATH ?? "" }, encoding: "utf8" });
    expect(readFileSync(join(dir(), "read.txt"), "utf8")).toBe(`${createHash("sha256").update("new").digest("hex")}\n`);
    expect(out).toBe(readFileSync(join(dir(), "log.txt"), "utf8"));
  });
});

it("takes keys, ids and addresses out of a result", () => {
  const text = [
    "the laptop lfd_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG and lfp-abcdefghijklmnopqrstuvwx",
    "account 0123456789abcdef0123456789abcdef of someone@example.com",
    "https://lunafold-abc.someone.workers.dev/v1 and lunafold-abc.someone.workers.dev",
    "the folder /Users/someone/dev, 4,200 rows and 100,000 requests",
  ].join("\n");
  expect(withoutSecrets(text, ["/Users/someone/dev"])).toBe(
    ["the laptop (left out) and (left out)", "account (left out) of (left out)", "(left out) and (left out)", "the folder (left out), 4,200 rows and 100,000 requests"].join("\n"),
  );
});
