import { PassThrough } from "node:stream";
import { afterEach, beforeEach, describe, expect, it, type MockInstance, vi } from "vitest";
import { consoleOutput } from "../../src/io/output.ts";
import { standStill } from "../../src/io/over.ts";
import { ttyPrompter } from "../../src/io/prompt.ts";
import type { Key } from "../../src/io/types.ts";
import { terminalKeys } from "../../src/ui/keys.ts";
import { terminalEnv } from "../terminal/env.ts";
import { terminalStream } from "../terminal/screen.ts";

let kill: MockInstance<typeof process.kill>;
beforeEach(() => {
  terminalEnv();
  // The clock stands still, but what the keys and the streams do at once still happens.
  vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
  kill = vi.spyOn(process, "kill").mockReturnValue(true);
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const moment = async () => {
  for (let i = 0; i < 4; i++) await new Promise((r) => setImmediate(r));
};

function aTerminal() {
  const { screen, stream } = terminalStream();
  const input = Object.assign(new PassThrough(), { isTTY: true, raw: false });
  const terminal = {
    input: Object.assign(input, { setRawMode: (on: boolean) => ((input.raw = on), input) }) as unknown as NodeJS.ReadStream,
    output: stream,
  };
  const keys = terminalKeys(terminal);
  const told: Key[] = [];
  return {
    screen,
    input,
    keys,
    told,
    hear: (key: Key) => void told.push(key),
    out: consoleOutput(stream, stream),
    prompt: ttyPrompter({ ...terminal, keys }),
    /** In its normal state the terminal itself shows what is typed. */
    async type(...chunks: string[]) {
      for (const chunk of chunks) {
        if (!input.raw) screen.feed(chunk);
        input.write(chunk);
        await moment();
      }
    },
  };
}

const CTRL_C = "\u0003";
const CTRL_Z = "\u001a";

describe("keys while something runs", () => {
  it.each<[string, string[], Key[]]>([
    ["f", ["f"], ["f"]],
    ["a capital F", ["F"], ["f"]],
    ["k", ["k", "K"], ["k", "k"]],
    ["a pasted word with a k", ["make\r", "kf"], []],
    ["Enter", ["\r"], ["enter"]],
    ["one key after the other", ["f", "\r", "f"], ["f", "enter", "f"]],
    ["a key that is held down", ["ffff"], ["f"]],
    ["other keys", ["x", " ", "1", "\u007f", "\t", "\u0004", "é"], []],
    ["a pasted text with an f and a line end", ["~/dev/f\r", "f\r", "\r\nf"], []],
    ["a pasted f in brackets", ["\u001b[200~f\u001b[201~"], []],
    ["an arrow key", ["\u001b[A"], []],
    ["an arrow key cut in two", ["\u001b[", "A", "\u001b", "[B"], []],
    ["the End key, whose last letter is an F, cut in two", ["\u001bO", "F", "\u001b[", "F", "\u001b[1;5", "F"], []],
    ["f right after a cut arrow key", ["\u001b[", "A", "f"], ["f"]],
  ])("%s", async (_, chunks, heard) => {
    const { keys, told, hear, type } = aTerminal();
    keys.listen(hear);
    await moment();
    await type(...chunks);
    expect(told).toEqual(heard);
  });

  it("f after Escape is a key again", async () => {
    const { keys, told, hear, type } = aTerminal();
    keys.listen(hear);
    await moment();
    await type("\u001b");
    vi.advanceTimersByTime(600);
    await type("f");
    expect(told).toEqual(["f"]);
  });

  it("count from the moment somebody listens until he is gone", async () => {
    const { input, keys, told, hear, type } = aTerminal();
    await type("\r");
    const stop = keys.listen(hear);
    await moment();
    expect(input.raw).toBe(true);
    expect(told).toEqual([]);
    await type("\r");
    stop();
    expect(input.raw).toBe(false);
    await type("f");
    expect(told).toEqual(["enter"]);
  });

  it("reach the newest listener alone", async () => {
    const { keys, type } = aTerminal();
    const heard: string[] = [];
    const first = keys.listen((key) => void heard.push(`first ${key}`));
    const second = keys.listen((key) => void heard.push(`second ${key}`));
    await moment();
    await type("f");
    second();
    await type("f");
    first();
    expect(heard).toEqual(["second f", "first f"]);
  });

  it("go on to the one before when the newest has no use for them", async () => {
    const { keys, type } = aTerminal();
    const heard: string[] = [];
    keys.listen((key) => (key === "f" ? void heard.push("folder") : false));
    keys.listen((key) => (key === "enter" ? void heard.push("phone") : false));
    await moment();
    await type("f", "\r", "f");
    expect(heard).toEqual(["folder", "phone", "folder"]);
  });

  it("typed during a wait are not left over for the next question", async () => {
    const { input, out, prompt, screen, type } = aTerminal();
    const wait = out.wait("Waiting for the server");
    await moment();
    expect(input.raw).toBe(true);
    await type("a text\r", "\r");
    wait.done("It answered.");
    expect(input.raw).toBe(false);
    const answer = prompt.text("Folder");
    await type("~/dev\n");
    expect(await answer).toBe("~/dev");
    expect(screen.all()).toEqual(["  ✓ It answered.", "    Folder: ~/dev", ""]);
  });

  it("nobody hears any without a terminal, and the input is left alone", async () => {
    const { stream } = terminalStream();
    const input = new PassThrough();
    const keys = terminalKeys({ input: input as unknown as NodeJS.ReadStream, output: stream });
    const told: Key[] = [];
    keys.listen((key) => void told.push(key));
    consoleOutput(stream, stream).wait("Waiting").done("Done.");
    input.end("f\r");
    await moment();
    keys.close();
    expect(told).toEqual([]);
    expect(input.read()?.toString()).toBe("f\r");
  });
});

describe("the terminal in other hands", () => {
  it.each([
    ["ends", () => Promise.resolve("ended")],
    ["fails", () => Promise.reject(new Error("failed"))],
  ])("a program gets it in its normal state, and the listener has it back when that %s", async (how, end) => {
    const { input, keys, out, screen, told, hear, type } = aTerminal();
    keys.listen(hear);
    const wait = out.wait("Waiting for the server");
    await moment();
    const work = keys.lend(async () => {
      expect(input.raw).toBe(false);
      expect(input.listenerCount("data")).toBe(0);
      expect(screen.cursor).toBe(true);
      expect(screen.all()).toEqual([""]);
      return end();
    });
    await expect(work.catch((e: Error) => e.message)).resolves.toBe(how === "ends" ? "ended" : "failed");
    expect(input.raw).toBe(true);
    expect(screen.all()).toHaveLength(1);
    await moment();
    await type("f");
    expect(told).toEqual(["f"]);
    wait.clear();
  });

  it("a program that takes long can have it while the wait goes on: no key of it is taken", async () => {
    const { input, keys, out, screen, told, hear } = aTerminal();
    keys.listen(hear);
    const wait = out.wait("Installing");
    await moment();
    await keys.lend(async () => {
      expect([input.raw, input.listenerCount("data")]).toEqual([false, 0]);
      vi.advanceTimersByTime(3_100);
      expect(screen.all()).toEqual([expect.stringMatching(/Installing \(3 s\)$/)]);
    }, true);
    expect(input.raw).toBe(true);
    expect(told).toEqual([]);
    wait.clear();
  });

  it.each([{}, { NO_COLOR: "1" }])("a line that ends a run in the middle of a question begins under it (%j)", async (env) => {
    terminalEnv(env);
    const { keys, out, prompt, screen, type } = aTerminal();
    void prompt.confirm("Go on?", true).catch(() => undefined);
    await type("ye");
    keys.close();
    out.info("Setup ended the sign-in.");
    expect(screen.all()).toEqual(["    Go on? (Y/n): ye", "    Setup ended the sign-in.", ""]);
  });

  it("a question in the middle of a wait stands alone, and the wait goes on under its answer", async () => {
    const { out, prompt, screen, type } = aTerminal();
    const wait = out.wait("Waiting for the server");
    const answer = prompt.confirm("Go on?", true);
    await type("what\n", "no\n");
    expect(await answer).toBe(false);
    const asked = ["    Go on? (Y/n): what", "  × please answer y or n", "    Go on? (Y/n): no"];
    expect(screen.all()).toEqual([...asked, "  ⠋ Waiting for the server"]);
    wait.done("It answered.");
    expect(screen.all()).toEqual([...asked, "  ✓ It answered.", ""]);
  });

  it("a line that comes during a question waits for the answer, and lands in none", async () => {
    const { out, prompt, screen, type } = aTerminal();
    const wait = out.wait("Waiting for your phone");
    const answer = prompt.text("Folder");
    await type("~/ot");
    out.success("Storage is on.");
    out.info("That code ran out.");
    expect(screen.all()).toEqual(["    Folder: ~/ot"]);
    await type("her\n");
    expect(await answer).toBe("~/other");
    expect(screen.all()).toEqual(["    Folder: ~/other", "  ✓ Storage is on.", "    That code ran out.", "  ⠋ Waiting for your phone"]);
    wait.clear();
  });

  it("Ctrl-Z stops the whole job with the terminal in its normal state, and fg brings everything back", async () => {
    const { input, keys, out, screen, told, hear, type } = aTerminal();
    keys.listen(hear);
    const wait = out.wait("Waiting for the server");
    await moment();
    kill.mockImplementationOnce(() => {
      expect(input.raw).toBe(false);
      expect(screen.cursor).toBe(true);
      expect(screen.all()).toEqual([""]);
      return true;
    });
    await type(CTRL_Z);
    expect(kill.mock.calls).toEqual([[0, "SIGTSTP"]]);
    vi.advanceTimersByTime(100);
    // The window may have been pulled in between.
    expect(kill).toHaveBeenLastCalledWith(process.pid, "SIGWINCH");
    expect(input.raw).toBe(true);
    expect(screen.all()[0]).toMatch(/Waiting for the server$/);
    await moment();
    await type("f");
    expect(told).toEqual(["f"]);
    wait.clear();
  });
});

describe("the end", () => {
  it("Ctrl-C is told and becomes a signal, with the terminal in its normal state", async () => {
    const { input, keys, out, screen, told, hear, type } = aTerminal();
    keys.listen(hear);
    out.success("The hub is there.");
    out.wait("Waiting for the server");
    await moment();
    // Also in the middle of a paste: nobody types it by mistake.
    await type(`abc${CTRL_C}def`);
    expect(told).toEqual(["interrupt"]);
    expect(kill.mock.calls).toEqual([[process.pid, "SIGINT"]]);
    expect(input.raw).toBe(false);
    expect(screen.cursor).toBe(true);
    expect(screen.all()).toEqual(["  ✓ The hub is there.", ""]);
    // The run goes on: that Ctrl-C was for a program that had just ended.
    vi.advanceTimersByTime(100);
    expect(input.raw).toBe(true);
    expect(screen.all()[1]).toMatch(/Waiting for the server$/);
    await moment();
    await type("f");
    expect(told).toEqual(["interrupt", "f"]);
  });

  it.each([
    ["ends", (input: PassThrough) => void input.end()],
    ["is closed", (input: PassThrough) => void input.emit("error", new Error("read EIO"))],
  ])("an input that %s is an end, for whoever listens later too, and never an Enter", async (_, finish) => {
    const { input, keys, told, hear } = aTerminal();
    keys.listen(hear);
    await moment();
    finish(input);
    await moment();
    expect(told).toEqual(["end"]);
    expect(input.raw).toBe(false);
    keys.listen(hear);
    await moment();
    expect(told).toEqual(["end", "end"]);
  });

  it("close works twice, nobody hears a key after it, and what is said then still shows", async () => {
    const { input, keys, out, screen, told, hear } = aTerminal();
    keys.listen(hear);
    const wait = out.wait("Waiting for the server");
    await moment();
    keys.close();
    keys.close();
    expect(input.raw).toBe(false);
    expect(screen.cursor).toBe(true);
    keys.listen(hear);
    wait.say("Waiting still");
    out.info("The end.");
    vi.advanceTimersByTime(1_000);
    input.write("f");
    await moment();
    expect(input.raw).toBe(false);
    expect(told).toEqual([]);
    expect(screen.all()).toEqual(["    The end.", ""]);
  });

  it("close turns the echo on again in the middle of a hidden question", async () => {
    const { input, keys, prompt, type } = aTerminal();
    void prompt.secret("Key");
    await type("abc");
    expect(input.raw).toBe(true);
    keys.close();
    expect(input.raw).toBe(false);
  });

  // The last one: a run that is over stays over.
  it("Ctrl-C that ends the run gives the terminal back for good", async () => {
    const { input, out, screen, type } = aTerminal();
    out.wait("Waiting for the server");
    await moment();
    kill.mockImplementationOnce(() => {
      standStill();
      return true;
    });
    await type(CTRL_C);
    vi.advanceTimersByTime(1_000);
    expect(kill).toHaveBeenCalledTimes(1);
    expect(input.raw).toBe(false);
    expect(screen.cursor).toBe(true);
    expect(screen.all()).toEqual([""]);
  });
});
