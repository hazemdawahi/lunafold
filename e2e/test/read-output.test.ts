// Whoever follows a command on another machine gets each byte of its output once (contracts/jobs.md §12, §14), with the real
// hub and real daemons. A command prints 3 MB in a minute. An agent on one computer follows it; the hub is killed in the middle
// and comes back, then the agent's program is killed and started again. A second computer that never saw this command reads it
// from byte 0 in a terminal, and follows it to its end. Both have every line once and in order, a secret value is in none of
// them, and the hub sent each of them about as many bytes as the output has. Then the machine is off, and the hub's kept end is
// the end of the same output.
//
// The two computers reach the hub over a line of their own that counts bytes (src/slow-line.ts). It is fast.
import { spawn, execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { Laptop } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { harnessEnv, port } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { SlowLine } from "../src/slow-line.ts";
import { LAPTOP_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
const PROJECT = "counts";
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;

if (gate.binaries === null) it.skip(`following an output waits for: ${gate.missing.join("; ")}`, () => {});

const TICKS = 240;
const EACH = 125;
const LINES = TICKS * EACH;
/** This line is longer than one part of an output. */
const LONG_LINE = LINES / 2;
/** Shorter than `[redacted]`: the text of such a line is longer than its bytes. */
const SECRET = `k7${randomBytes(3).toString("hex")}`;

/** Numbers that look like chance and are the same here and in awk: a hub that packs its answers cannot make them small. */
const noiseOf = (n: number): string =>
  Array.from({ length: 9 }, () => (n = (n * 16_807) % 2_147_483_647).toString(16).padStart(8, "0")).join(" ");
const lineOf = (n: number, value: string): string => {
  const id = String(n).padStart(6, "0");
  if (n === LONG_LINE) return `${id} ${"long ".repeat(2_400)}`;
  return n % 50 === 0 ? `${id} the key is ${value} and more text, so that this line has the length of the others: abcdefghijklmnop` : `${id} über 7 € ${noiseOf(n)}`;
};
const whole = (value: string): string => Array.from({ length: LINES }, (_, i) => lineOf(i + 1, value)).join("\n");
const PRINTED = Buffer.byteLength(whole(SECRET)) + 1;
const SHOWN = whole("[redacted]");

/** Prints the same lines, a part of them four times a second. */
const COUNT = `. ./.env
i=0
while [ $i -lt ${TICKS} ]; do
  awk -v from=$((i * ${EACH} + 1)) -v to=$(((i + 1) * ${EACH})) -v key="$COUNT_API_KEY" 'BEGIN {
    for (n = from; n <= to; n++) {
      if (n == ${LONG_LINE}) { printf "%06d ", n; for (k = 0; k < 2400; k++) printf "long "; printf "\\n" }
      else if (n % 50 == 0) printf "%06d the key is %s and more text, so that this line has the length of the others: abcdefghijklmnop\\n", n, key
      else { printf "%06d über 7 €", n; x = n; for (k = 0; k < 9; k++) { x = (x * 16807) % 2147483647; printf " %08x", x }; printf "\\n" }
    }
  }'
  i=$((i + 1))
  sleep 0.23
done
`;

/** What one reader has of the output, put together as the contract says: by the bytes, never by the length of a text. */
class Reader {
  text = "";
  to = 0;
  size = 0;
  parts = 0;
  /** The bytes of all parts that it got. */
  got = 0;

  constructor(readonly who: string) {}

  get done(): boolean {
    return this.to === PRINTED;
  }

  /** Whether the answer had a part of the output. */
  take(answer: string): boolean {
    const head = /^.*\bBytes (\d+) to (\d+) of (\d+)\. .*$/m.exec(answer);
    if (head === null) {
      expect(/^\d{6} /m.test(answer), `${this.who}: lines without their place:\n${answer.slice(0, 400)}`).toBe(false);
      return false;
    }
    const [from, to, size] = head.slice(1).map(Number) as [number, number, number];
    const about = `${this.who} had ${this.to} bytes and got: ${head[0]}`;
    expect(from, about).toBeLessThanOrEqual(this.to);
    expect(to, about).toBeGreaterThan(this.to);
    expect(size, about).toBeGreaterThanOrEqual(Math.max(to, this.size));
    expect(answer, about).not.toContain(SECRET);
    const body = answer.slice(head.index + head[0].length + 1);
    // A part begins with the line in which it was asked for, which then comes whole, or goes on in it and says so.
    if (from < this.to) this.text = this.text.slice(0, this.text.lastIndexOf("\n") + 1);
    else if (this.text !== "" && !head[0].includes("The first line goes on from the part before.")) this.text += "\n"; // the end of a last line is not shown
    this.text += body;
    [this.to, this.size] = [to, size];
    this.parts++;
    this.got += to - from;
    return true;
  }

  /** Every line once, in order. */
  hasAll(): void {
    const [got, want] = [this.text.split("\n"), SHOWN.split("\n")];
    const wrong = want.findIndex((l, i) => got[i] !== l);
    expect(wrong === -1 ? null : { line: wrong + 1, got: got.slice(Math.max(0, wrong - 1), wrong + 2).map((l) => l.slice(0, 120)) }, `${this.who}: the first line that is not right`).toBeNull();
    expect(got.length, `${this.who}: lines`).toBe(LINES);
  }
}

/** A command that the owner types on that computer, and what it says without the end of its last line. */
function type(l: Laptop, ...args: string[]): Promise<{ code: number | null; text: string }> {
  return new Promise((resolve, reject) => {
    const child = spawn(l.o.binaries.lunafold, args, { cwd: l.spacePath, env: l.env(), stdio: ["ignore", "pipe", "pipe"] });
    const out: Buffer[] = [];
    child.stdout.on("data", (b: Buffer) => out.push(b));
    child.stderr.on("data", (b: Buffer) => out.push(b));
    const late = setTimeout(() => child.kill("SIGKILL"), SYNC_MS);
    child.on("error", reject).on("close", (code) => {
      clearTimeout(late);
      resolve({ code, text: Buffer.concat(out).toString("utf8").replace(/\n$/, "") });
    });
  });
}

describe.skipIf(gate.binaries === null)("the output of a command on another machine", () => {
  const lines: SlowLine[] = [];
  let a: Laptop;
  let b: Laptop;
  // The first computer of the stack runs the command. No server is started.
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopEnv: { SHELL: "/bin/bash" } }));

  beforeAll(async () => {
    const s = stack();
    for (const slot of ["line", "secondLine"] as const) {
      const l = new SlowLine({ port: port(env.portBase, slot), targetPort: env.portBase, bytesPerSecond: 50_000_000 });
      await l.listen();
      lines.push(l);
    }
    a = await s.addLaptop("Follows", { routerUrl: lines[0]!.url });
    b = await s.addLaptop("Comes later", { routerUrl: lines[1]!.url });
  });
  afterAll(async () => {
    for (const l of lines) await l.close();
  });

  it("comes whole and once to each reader, over a hub that dies, a program that dies and on a second computer", async () => {
    const s = stack();
    const target = s.laptop!;
    const targetId = s.boot.laptop.device.deviceId;

    const folder = join(a.spacePath, PROJECT);
    await step("the project and its secret value are on the other computer", "the file sync", async () => {
      mkdirSync(folder, { recursive: true });
      writeFileSync(join(folder, "count.sh"), COUNT);
      writeFileSync(join(folder, ".gitignore"), ".env\n");
      const git = (...args: string[]) => execFileSync("git", ["-c", "user.name=A", "-c", "user.email=a@example.invalid", ...args], { cwd: folder, env: { PATH: process.env.PATH ?? "", HOME: a.home, GIT_CONFIG_NOSYSTEM: "1" } });
      git("init", "-q", "-b", "main");
      git("add", ".");
      git("commit", "-q", "-m", "one");
      await waitFor("the project is there", () => (existsSync(join(target.spacePath, PROJECT, "count.sh")) ? true : undefined), { timeoutMs: SYNC_MS });
      writeFileSync(join(target.spacePath, PROJECT, ".env"), `COUNT_API_KEY=${SECRET}\n`, { mode: 0o600 });
      await waitFor("the other computer takes commands", async (seen) => {
        const d = ((await s.phone.devices()) as { deviceId: string; presence?: string; capabilities?: string[] }[]).find((x) => x.deviceId === targetId);
        seen.value = d;
        return d?.presence === "online" && d.capabilities?.includes("job_start") ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    });

    let agent = await McpClient.start(a, folder);
    const run = await agent.call("run", { machine: LAPTOP_NAME, command: "sh count.sh", folder });
    const job = JOB_ID.exec(run.text)?.[0];
    expect(job, run.text).toBeDefined();

    const readerA = new Reader("the agent");
    const readerB = new Reader("the second computer");
    const sent = lines.map((l) => l.bytes.down);
    let asked = 0;
    /** The agent asks again and again for what is new, until `is`. An answer without a part, such as "no hub", changes nothing. */
    const follow = async (is: () => boolean): Promise<void> => {
      for (const until = Date.now() + 3 * 60_000; !is(); ) {
        expect(Date.now(), `the agent has ${readerA.to} of ${PRINTED} bytes`).toBeLessThan(until);
        const answer = await agent.call("jobs", readerA.to === 0 ? { id: job, from: 0 } : { id: job, wait: true });
        asked++;
        if (!readerA.take(answer.text)) await sleep(200);
      }
    };

    await step("the agent follows it", "app-runtime, router", () => follow(() => readerA.size > PRINTED / 4));
    await step("the hub is killed while the agent asks, and comes back", "app-runtime, router", async () => {
      let then = Infinity; // the parts that the agent had when the hub was back
      const comesBack = async () => {
        await s.router.kill();
        await sleep(3_000);
        await s.router.start();
        then = readerA.parts;
      };
      await Promise.all([follow(() => readerA.parts > then), comesBack()]);
    });
    await step("the agent's program is killed and started again: it asks from the byte that it has", "app-runtime", async () => {
      await follow(() => readerA.size > PRINTED / 2);
      const cut = agent.call("jobs", { id: job, wait: true }).then(() => "answered", () => "cut off");
      await agent.kill();
      await cut; // whatever was on its way then, nobody read it
      agent = await McpClient.start(a, folder);
      const at = readerA.to;
      await waitFor("the output goes on", async (seen) => {
        const answer = await agent.call("jobs", { id: job, from: at });
        seen.value = answer.text.slice(0, 300);
        return readerA.take(answer.text) ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 200 });
    });

    /** In a terminal each part is a command of its own, and nothing remembers how far the last one came but the reader. */
    const readB = async (): Promise<void> => {
      for (const until = Date.now() + 4 * 60_000; !readerB.done; ) {
        expect(Date.now(), `the second computer has ${readerB.to} of ${PRINTED} bytes`).toBeLessThan(until);
        const said = await type(b, "jobs", "read", job!, "--from", String(readerB.to));
        const first = readerB.parts === 0;
        if (!readerB.take(said.text)) await sleep(500);
        else if (first) expect(readerB.size, "the command still runs when the second computer comes").toBeLessThan(PRINTED);
      }
    };
    await step("both follow it to its end", "app-runtime, router", () => Promise.all([follow(() => readerA.done), readB()]));
    {
      const all = (await s.phone.status()) as Record<string, unknown>;
      const size = (v: unknown) => JSON.stringify(v ?? null).length;
      process.stderr.write(`PROBE whole ${size(all)} ${Object.entries(all).map(([k, v]) => `${k}=${size(v)}`).join(" ")}\n`);
      for (const [k, v] of Object.entries(all)) {
        if (!Array.isArray(v)) continue;
        for (const d of v) process.stderr.write(`PROBE ${k} ${size(d)} ${JSON.stringify(d).slice(0, 2600)}\n`);
      }
    }
    readerA.hasAll();
    readerB.hasAll();

    const down = lines.map((l, i) => l.bytes.down - sent[i]!);
    console.info(`${PRINTED} bytes printed; the agent asked ${asked} times and got ${readerA.parts} parts, the terminal ${readerB.parts}; parts of ${readerA.got} and ${readerB.got} bytes; the hub sent ${down.join(" and ")} bytes`);
    for (const [i, r] of [readerA, readerB].entries()) {
      expect(r.got, `${r.who}: the bytes of its parts, for an output of ${PRINTED}`).toBeLessThan(1.05 * PRINTED);
      expect(down[i], `${r.who}: the bytes that the hub sent for an output of ${PRINTED}`).toBeLessThan(1.6 * PRINTED);
    }

    await step("the machine is off: the end that the hub kept is the end of the same output", "router", async () => {
      await agent.close();
      await target.stop();
      const said = await waitFor("the hub gives the end that it kept", async (seen) => {
        const { text } = await type(b, "jobs", "read", job!);
        seen.value = text.slice(0, 300);
        return text.includes("this is the end that the hub kept") ? text : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 500 });
      const old = await type(b, "jobs", "read", job!, "--from", "0");
      for (const [text, least] of [[said, 9_000], [old.text, DEFAULTS.jobEndKeepBytes / 2]] as const) {
        const head = /^.*\bBytes (\d+) to (\d+) of (\d+)\. .*$/m.exec(text)!;
        expect([Number(head[2]), Number(head[3])], head[0]).toEqual([PRINTED, PRINTED]);
        const body = text.slice(head.index + head[0].length + 1);
        expect(body.length, head[0]).toBeGreaterThan(least);
        expect(SHOWN.endsWith(body), `${head[0]}\n${body.slice(0, 200)}`).toBe(true);
      }
      const from = Number(/Bytes 0 to (\d+) are only on /.exec(old.text)?.[1]);
      expect(from, `it says what it does not have: ${old.text.slice(0, 300)}`).toBeGreaterThan(0);
    });
  }, 5 * 60_000);
});
