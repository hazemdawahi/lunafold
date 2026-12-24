import { stripVTControlCharacters } from "node:util";
import { beforeEach, describe, expect, it } from "vitest";
import { ApiError, report, SetupError } from "../../src/errors.ts";
import { consoleOutput } from "../../src/io/output.ts";
import type { Output } from "../../src/io/types.ts";
import { fitCode } from "../../src/lib/qr.ts";
import { cleaned, lastUsefulLine, lay, lookOf, widthOf } from "../../src/ui/look.ts";
import { moons } from "../../src/ui/moon.ts";
import { terminalEnv } from "../terminal/env.ts";
import { terminalStream } from "../terminal/screen.ts";

beforeEach(() => terminalEnv());

const LINK = "https://lunafold-k3x9a2.sam.workers.dev/setup#code=abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLM";
const COMMAND = "npx lunafold init --own-host sam@build-box.example";

/** Every kind of line that stands still. */
function aRun(out: Output): void {
  out.title("1.2.3");
  out.success("The folder travels from now on, with all of the projects that are in it.");
  out.step("Your hub", { n: 1, of: 2 });
  out.info(`It runs in your own account. Open ${LINK} in any browser to see it.`);
  out.warn("Storage is off, so nothing travels yet.\nThe form for it takes a minute, and your card may be asked for.");
  out.step("Your server", { n: 2, of: 2 });
  out.fail({
    what: "The server did not answer, so nothing was put on it.",
    why: "there is no way to it from this network, and it was tried three times.",
    fix: `start it, then run \`${COMMAND}\` once more.`,
  });
  out.step("A part without a place");
  out.finish(false, "the server is left.");
  out.info("It goes on from here whenever you run the same command on this computer again.");
}

function onTerminal(run: (out: Output) => void, columns = 80) {
  const { stream, screen } = terminalStream(columns, 40);
  run(consoleOutput(stream, stream, { fitCode }));
  return screen;
}

function throughPipe(run: (out: Output) => void, verbose = false): string {
  let text = "";
  const pipe = { write: (s: string) => ((text += s), true), on: () => pipe } as unknown as NodeJS.WriteStream;
  run(consoleOutput(pipe, pipe, { fitCode, verbose }));
  return text;
}

const reported = (e: unknown, verbose?: boolean): string[] => {
  const said: string[] = [];
  report(e, (s) => void said.push(s), verbose);
  return said;
};

describe("the lines of a run", () => {
  it("have their marks, moons and margins, and break at 64 characters", () => {
    expect(onTerminal(aRun).all()).toEqual([
      "",
      "  ☾ Lunafold 1.2.3",
      "",
      "  ✓ The folder travels from now on, with all of the projects that",
      "    are in it.",
      "",
      "  ◔ 1 of 2  Your hub",
      "    It runs in your own account. Open",
      `    ${LINK.slice(0, 76)}`,
      LINK.slice(76),
      "    in any browser to see it.",
      "  ! Storage is off, so nothing travels yet.",
      "    The form for it takes a minute, and your card may be asked",
      "    for.",
      "",
      "  ◑ 2 of 2  Your server",
      "  × The server did not answer, so nothing was put on it.",
      "    Why: there is no way to it from this network, and it was tried",
      "    three times.",
      "    Fix: start it, then run",
      `    ${COMMAND} once more.`,
      "",
      "  A part without a place",
      "",
      "  ○ ◔ ◑ ◕  Almost full: the server is left.",
      "  It goes on from here whenever you run the same command on this",
      "  computer again.",
      "",
    ]);
  });

  it.each([40, 50, 80, 200])("fit a window of %i columns, and no link, command or word is broken", (columns) => {
    const lines = stripVTControlCharacters(onTerminal(aRun, columns).written).split("\r\n");
    const most = 2 + Math.min(columns - 4, 64);
    expect(lines.filter((line) => widthOf(line) > most && line.trim() !== LINK && !line.trim().startsWith(COMMAND))).toEqual([]);
    const words = (text: string) => text.replaceAll("`", "").split(/\s+/);
    expect(words(lines.join(" "))).toEqual(words(throughPipe(aRun)));
  });

  it("are not wrapped in a pipe, and keep the backticks of a command there", () => {
    const lines = throughPipe(aRun).split("\n");
    expect(lines).toContain(`    It runs in your own account. Open ${LINK} in any browser to see it.`);
    expect(lines).toContain(`    Fix: start it, then run \`${COMMAND}\` once more.`);
  });

  it("go to stderr when they need a look, all others to stdout", () => {
    const text = { stdout: "", stderr: "" };
    const pipe = (name: keyof typeof text) => ({ write: (s: string) => ((text[name] += s), true), on: () => undefined }) as unknown as NodeJS.WriteStream;
    const out = consoleOutput(pipe("stdout"), pipe("stderr"));
    out.warn("Storage is off.");
    out.fail({ what: "It stopped." });
    out.success("Done.");
    out.wait("Waiting").warn("It is slow.");
    expect(text).toEqual({ stdout: "  ✓ Done.\n    Waiting\n", stderr: "  ! Storage is off.\n  × It stopped.\n  ! It is slow.\n" });
  });

  it("have words for their marks where the locale has no UTF-8", () => {
    terminalEnv({ LC_ALL: "C" });
    const screen = onTerminal((out) => {
      aRun(out);
      out.wait("Waiting").done("Done.");
      out.code(LINK, "Waiting for your phone");
    });
    expect(screen.written).not.toMatch(/[^\u0000-\u007f]/);
    expect(screen.all()).toEqual(
      expect.arrayContaining([
        "  Lunafold 1.2.3",
        "  ok The folder travels from now on, with all of the projects that",
        "     are in it.",
        "  [1/2] Your hub",
        "  ! Storage is off, so nothing travels yet.",
        "  x The server did not answer, so nothing was put on it.",
        "  Almost full: the server is left.",
        "  ok Done.",
      ]),
    );
  });

  it.each([
    ["in a pipe", undefined],
    ["with NO_COLOR", { NO_COLOR: "1" }],
    ["with TERM=dumb", { TERM: "dumb" }],
  ])("carry no escape code %s", (_, env) => {
    const all = (out: Output) => {
      aRun(out);
      const wait = out.wait("Waiting for the server");
      wait.say("Waiting for the server. Is it on?");
      wait.warn("It is off.");
      const code = out.code(LINK, "Waiting for your phone");
      code.renew(`${LINK}2`);
      code.done("Your phone is connected.");
      out.program("wrangler", "\u001b[32mUploaded\u001b[0m");
    };
    terminalEnv(env);
    const text = env === undefined ? throughPipe(all, true) : onTerminal(all).written;
    expect(text).toContain("Your phone is connected.");
    expect(text).not.toContain("\u001b");
  });

  it("say the same without their colors, which follow the background that a terminal names", () => {
    const { written } = onTerminal((out) => out.success("Done."));
    terminalEnv({ COLORFGBG: "0;15" });
    const light = onTerminal((out) => out.success("Done.")).written;
    terminalEnv({ COLORFGBG: "15;0" });
    const dark = onTerminal((out) => out.success("Done.")).written;
    expect(new Set([written, light, dark]).size).toBe(3);
    for (const text of [written, light, dark]) expect(stripVTControlCharacters(text)).toBe("  ✓ Done.\r\n");
  });

  it.each([
    [1, true, "○ ◔ ●"],
    [2, true, "○ ◔ ◑ ●"],
    [2, false, "○ ◔ ◑ ◕"],
    [3, true, "○ ◔ ◑ ◕ ●"],
    [5, true, "○ ◔ ◔ ◑ ◑ ◕ ●"],
  ])("end with the moon of a run of %i steps (full: %s)", (steps, full, row) => {
    expect(moons(steps, full)).toBe(row);
    const lines = onTerminal((out) => {
      for (let n = 1; n <= steps; n++) out.step("A part", { n, of: steps });
      out.finish(full, "the end.");
    }).all();
    expect(lines).toContain(`  ${row}  ${full ? "Full moon" : "Almost full"}: the end.`);
  });
});

describe("a text", () => {
  const { stream } = terminalStream(40, 24);
  const at40 = (text: string) => lay(lookOf(stream), text).map(stripVTControlCharacters);

  it("is not broken at a no-break space, nor where its caller laid it out", () => {
    expect(at40("Another folder than this one? Press\u00a0f\u00a0now")).toEqual(["    Another folder than this one?", "    Press f now"]);
    const command = "  curl -fsSL https://sam.workers.dev/install.sh | sh -s -- --pair ABCD";
    expect(at40(`On the server:\n${command}`)).toEqual(["    On the server:", `    ${command}`]);
  });

  it("counts the columns that its characters take", () => {
    expect(widthOf("日本語")).toBe(6);
    expect(widthOf("e\u0301\u200b")).toBe(1);
    expect(widthOf("🚀")).toBe(2);
    expect(at40("ありがとうございます ありがとうございます")).toEqual(["    ありがとうございます", "    ありがとうございます"]);
  });

  it("from outside cannot move the cursor, change the title or turn the direction of writing", () => {
    const name = "\u001b]0;gone\u0007my\u001b[2J\u001b[1;1H-\u202efolder\u0008\r\u0000\u009b31m\u0085!\u2028";
    for (const say of [
      (out: Output) => out.info(name),
      (out: Output) => out.warn(name),
      (out: Output) => out.success(name),
      (out: Output) => out.fail({ what: name, why: name, fix: name }),
      (out: Output) => out.step(name, { n: 1, of: 2 }),
      (out: Output) => out.title(name),
      (out: Output) => out.finish(true, name),
      (out: Output) => out.block(name),
      (out: Output) => out.wait(name),
      (out: Output) => out.code(name, name),
    ]) {
      const text = throughPipe(say);
      expect(text).toContain("my-folder!");
      expect(text).not.toMatch(/(?!\n)[\p{Cc}\u2028\u202e]|gone|31m/u);
    }
  });
});

describe("what another program printed", () => {
  it("is shown only with --verbose, cleaned, and marked with the program's name", () => {
    const text = "\u001b[32mUploaded\u001b[0m lunafold\r\n\r\nSigned in as sam@example.com\n";
    expect(throughPipe((out) => out.program("wrangler", text))).toBe("");
    expect(throughPipe((out) => out.program("wrangler", text), true)).toBe("    wrangler: Uploaded lunafold\n    wrangler: Signed in as (hidden)\n");
  });

  it.each([
    ["https://dash.example.com/oauth2/auth?client_id=1&state=abc", "https://dash.example.com/oauth2/auth"],
    ["<https://hub.sam.workers.dev/setup#code=lfs_1>", "<https://hub.sam.workers.dev/setup>"],
    ["https://sam:password@example.com/x", "https://sam:(hidden)/x"],
    ["You are sam.smith+dev@example.co.uk.", "You are (hidden)."],
    ["Authorization: Bearer v1.0-abcdef0123456789abcdef-01", "Authorization: Bearer v1.(hidden)"],
    ["token: lfs_Xw3kPq9Zr2Lm8Tn5Vb7Yc1Hd4", "token: (hidden)"],
    ["key 0123456789abcdef0123456789abcdef", "key (hidden)"],
  ])("loses what may be secret: %s", (text, shownText) => {
    expect(cleaned(text)).toBe(shownText);
  });

  it.each([
    "npm error code EACCES in /usr/local/lib/node_modules/npm@11.6.2",
    "root@203.0.113.7: Permission denied (publickey).",
    "/Users/sam/Library/Application Support/com.example.product/settings.json",
    "a-worker-with-a-long-name-of-small-letters is there",
  ])("keeps the rest: %s", (text) => {
    expect(cleaned(text)).toBe(text);
  });

  it.each([
    [
      "npm",
      "npm error code EACCES\nnpm error Error: EACCES: permission denied, mkdir '/opt/x'\nnpm error A complete log of this run can be found in: /Users/sam/.npm/_logs/1.log\n",
      "EACCES: permission denied, mkdir '/opt/x'",
    ],
    [
      "wrangler",
      '\u001b[31m✘ \u001b[41;31m[\u001b[41;97mERROR\u001b[41;31m]\u001b[0m A request to the Cloudflare API failed.\n\n  Unknown account [code: 7003]\n\n  If you think this is a bug, please open an issue at: https://github.com/x/y\n\n🪵  Logs were written to "/Users/sam/w.log"\n',
      "Unknown account [code: 7003]",
    ],
    ["ssh", "Warning: added.\r\nssh: connect to host build-box port 22: Connection refused\r\n", "ssh: connect to host build-box port 22: Connection refused"],
    ["curl", "curl: (6) Could not resolve host: github.com\n", "curl: (6) Could not resolve host: github.com"],
    ["git", "fatal: unable to access 'https://github.com/x/': timed out\n", "unable to access 'https://github.com/x/': timed out"],
    ["node", "Error: listen EADDRINUSE: 127.0.0.1:8976\n    at Server.listen (node:net:1940:16)\n\nNode.js v22.22.1\n", "listen EADDRINUSE: 127.0.0.1:8976"],
    ["nobody", "\n ---- \n", null],
  ])("gives the last line that says something: %s", (_, output, line) => {
    expect(lastUsefulLine(output)).toBe(line);
  });
});

describe("report", () => {
  it("says what happened, why only when that adds something, and one thing to do, in one piece", () => {
    expect(reported(new SetupError("x", "The folder is not there."))).toEqual(["  × The folder is not there.\n"]);
    const full = new SetupError("x", "The folder is not there.", "make it: `mkdir ~/dev`\nThen run setup again.", { why: "it was moved." });
    expect(reported(full)).toEqual(["  × The folder is not there.\n    Why: it was moved.\n    Fix: make it: `mkdir ~/dev`\n    Then run setup again.\n"]);
    expect(full.cause).toBeUndefined();
  });

  it("names the service that did not help and what it said, not the call, and tells that a run goes on from there", () => {
    const again = "run the same command again. It goes on from here.";
    const call = "Router GET /v1/status: the hub is busy";
    const busy = `  × Your hub answered with 503.\n    Why: the hub is busy\n    Fix: ${again}\n`;
    expect(reported(new ApiError("router", 503, null, call, true))).toEqual([busy]);
    expect(reported(new ApiError("router", 503, null, call, true), true)).toEqual([`${busy}    ${call}\n`]);
    const [silent = ""] = reported(new ApiError("cloudflare", 0, null, "GET https://api.cloudflare.com/client/v4/ips: fetch failed", true));
    expect(silent).toBe(`  × Cloudflare did not answer.\n    Fix: look at your network, then ${again}\n`);
    const [bare = ""] = reported(new ApiError("download", 502, null, "GET https://github.com/x: HTTP 502", true));
    expect(bare).toBe(`  × github.com answered with 502.\n    Fix: ${again}\n`);
    const [full = ""] = reported(Object.assign(new Error("ENOSPC: no space left on device, write"), { code: "ENOSPC" }));
    expect(full).toBe(`  × This computer's disk is full.\n    Fix: make some room, then ${again}\n`);
  });

  it("owns up to an error of its own; where it came from stands there with --verbose", () => {
    const e = new TypeError("x is not a function in https://hub.example/#code=1");
    const [text = ""] = reported(e);
    expect(text).toMatch(/^ {2}× Something in setup went wrong that should not have\.\n {4}Why: x is not a function in https:\/\/hub\.example\/\n {4}Fix: /);
    expect(text).not.toContain("look.test.ts");
    expect(reported(e, true)[0]).toMatch(/^ {8}at .*look\.test\.ts/m);
    expect(reported("a text")[0]).toContain("    Why: a text\n");
  });
});
