import { EventEmitter } from "node:events";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { consoleOutput } from "../../src/io/output.ts";
import { PAGE_CLOSED } from "../../src/steps/common.ts";
import { bottomOf } from "../../src/ui/wait.ts";
import { terminalEnv } from "../terminal/env.ts";
import { terminalStream } from "../terminal/screen.ts";

beforeEach(() => {
  terminalEnv();
  vi.useFakeTimers();
});
afterEach(() => vi.useRealTimers());

function aTerminal(columns = 80, rows = 24) {
  const t = terminalStream(columns, rows);
  // As the keys do.
  bottomOf(t.stream).watch(() => undefined);
  return { ...t, out: consoleOutput(t.stream, t.stream), last: () => t.screen.window().at(-1) };
}
/** The line without the sign that turns. */
const words = (line: string | undefined) => line?.replace(/^ {2}[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏] /, "");
/** So many seconds, and the moment until the line is drawn again. */
const pass = (seconds: number) => void vi.advanceTimersByTime(seconds * 1_000 + 80);

describe("a wait on a terminal", () => {
  it("is one line that moves, and tells the seconds from the third on", () => {
    const { out, screen, last } = aTerminal();
    out.info("Before.");
    out.wait("Waiting for the server. Is it on?");
    const start = last();
    vi.advanceTimersByTime(80);
    expect(last()).not.toBe(start);
    for (const [seconds, line] of [
      [2.8, "Waiting for the server. Is it on?"],
      [0.1, "Waiting for the server (3 s). Is it on?"],
      [5, "Waiting for the server (8 s). Is it on?"],
      [57, "Waiting for the server (1 min 5 s). Is it on?"],
    ] as const) {
      pass(seconds);
      expect(words(last())).toBe(line);
      expect(screen.all()).toHaveLength(2);
    }
    expect(screen.cursor).toBe(false);
  });

  it("keeps the offer of a key where the window has no room for all of it, whatever time has passed", () => {
    const offer = "Waiting for you in the browser. Use\u00a0your\u00a0phone?\u00a0Press\u00a0Enter";
    for (const [columns, first, later] of [
      [80, "Waiting for you in the browser. Use your phone? Press Enter", "Waiting for you in the browser (1 min 5 s). Use your phone? Press Enter"],
      [50, "Use your phone? Press Enter", "Use your phone? Press Enter (1 min 5 s)"],
    ] as const) {
      const { out, last } = aTerminal(columns);
      out.wait(offer);
      expect(words(last())).toBe(first);
      pass(65);
      expect(words(last())).toBe(later);
    }
  });

  it.each(["Waiting for Allow in your browser", "Waiting for R2 to be on", "Waiting for you to confirm"])("says at 50 columns too how a closed page comes back: %s", (first) => {
    const { out, last } = aTerminal(50);
    out.wait(`${first}. ${PAGE_CLOSED}`);
    expect(words(last())).toBe("Page closed? Press Enter");
  });

  it.each([
    ["done", "  ✓ It answered."],
    ["warn", "  ! It is slow."],
    ["fail", "  × It is off."],
    ["clear", undefined],
  ] as const)("ends with a result in its place, and only once: %s", (how, line) => {
    const { out, screen } = aTerminal();
    const wait = out.wait("Waiting for the server");
    pass(4);
    if (how === "done") wait.done("It answered.");
    else if (how === "warn") wait.warn("It is slow.");
    else if (how === "fail") wait.fail({ what: "It is off." });
    else wait.clear();
    wait.done("Again.");
    wait.say("Again");
    expect(screen.all()).toEqual(line === undefined ? [""] : [line, ""]);
    expect(screen.cursor).toBe(true);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("takes other words, and other lines stand over it", () => {
    const { out, screen } = aTerminal();
    const wait = out.wait("Waiting for the server");
    out.success("The folder is there.");
    out.warn("It is large.");
    wait.say("Waiting for its answer");
    pass(3);
    expect(screen.all().map(words)).toEqual(["  ✓ The folder is there.", "  ! It is large.", "Waiting for its answer (3 s)"]);
  });

  it("shows the newest of two, and then the other one again with its own seconds", () => {
    const { out, screen, last } = aTerminal();
    const first = out.wait("The first");
    pass(4);
    const second = out.wait("The second");
    expect(words(last())).toBe("The second");
    second.done("The second is done.");
    expect(screen.all().map(words)).toEqual(["  ✓ The second is done.", "The first (4 s)"]);
    first.done("The first is done.");
    expect(screen.all()).toEqual(["  ✓ The second is done.", "  ✓ The first is done.", ""]);
  });

  it("without words hides the others, with the cursor for the person, until it ends", () => {
    const { out, screen, last } = aTerminal();
    out.wait("Getting your hub ready");
    pass(4);
    out.fail({ what: "Cloudflare did not allow access.", fix: "press Enter to try again." });
    const still = out.wait("");
    pass(4);
    expect(screen.all()).toEqual(["  × Cloudflare did not allow access.", "    Fix: press Enter to try again.", ""]);
    expect(screen.cursor).toBe(true);
    still.clear();
    expect(words(last())).toBe("Getting your hub ready (8 s)");
    expect(screen.cursor).toBe(false);
  });

  it.each([
    [50, "Getting Cloudflare's sign-in ready (17 MB)", "Getting Cloudflare's sign-in ready (3 s)"],
    [80, "Getting Cloudflare's sign-in ready (17 MB)", "Getting Cloudflare's sign-in ready (17 MB) (3 s)"],
  ])("a size at its end goes as a whole when the seconds need its place, in %i columns", (columns, first, then) => {
    const { out, last } = aTerminal(columns);
    out.wait("Getting Cloudflare's sign-in ready (17 MB)");
    pass(1);
    expect(words(last())).toBe(first);
    pass(2);
    expect(words(last())).toBe(then);
  });

  it("a size before a full stop goes as a whole too: the sentence after it is the first to go", () => {
    const { out, last } = aTerminal(50);
    out.wait("Getting Cloudflare's sign-in ready (17 MB). registry.npmjs.org does not answer yet");
    expect(words(last())).toBe("Getting Cloudflare's sign-in ready (17 MB).");
    pass(12);
    expect(words(last())).toBe("Getting Cloudflare's sign-in ready (12 s).");
  });

  it("stays one row in a small window: its last sentences go, then the end of its words, never its seconds", () => {
    const { out, last } = aTerminal(40);
    const wait = out.wait("Waiting for the server. Is it on? Look at its lights.");
    expect(words(last())).toBe("Waiting for the server. Is it on?");
    pass(3);
    expect(words(last())).toBe("Waiting for the server (3 s).");
    wait.say("Waiting for a server with quite a long name");
    expect(words(last())).toBe("Waiting for a server with qui (3 s)");
  });

  it.each([
    ["breaks", false],
    ["cuts", true],
  ])("leaves nothing behind, and takes no other line away, in a window that is pulled and %s its line", (_, cuts) => {
    const { out, screen, resize } = aTerminal(80);
    screen.cuts = cuts;
    out.info("Before.");
    const wait = out.wait("Waiting for a server that has quite a long name");
    pass(3);
    // Many sizes, one after the other, and a line in the middle of them.
    for (const columns of [70, 60, 50]) resize(columns, 24);
    out.success("Another part is done.");
    resize(40, 24);
    vi.advanceTimersByTime(200);
    expect(screen.all().map(words)).toEqual(["    Before.", "  ✓ Another part is done.", "Waiting for a server that has (3 s)"]);
    resize(80, 24);
    vi.advanceTimersByTime(200);
    wait.done("It answered.");
    expect(screen.all()).toEqual(["    Before.", "  ✓ Another part is done.", "  ✓ It answered.", ""]);
  });

  // Ctrl-Z would leave the shell without it: only the keys can give it back then, and in `lunafold < file` nobody hears any.
  it("keeps the cursor where no keys are heard", () => {
    const { screen, stream } = terminalStream();
    consoleOutput(stream, stream).wait("Waiting for the server");
    expect([screen.all().map(words), screen.cursor]).toEqual([["Waiting for the server"], true]);
  });

  it("stands back while another program's question has no end, and a line that comes meanwhile begins under it", () => {
    const { out, screen } = aTerminal();
    const wait = out.wait("Installing");
    out.raw("Password");
    out.raw(": \u001b[1m\u0007");
    pass(5);
    expect([screen.all(), screen.cursor]).toEqual([["Password:"], true]);
    out.info("Another part is done.");
    expect(screen.all().map(words)).toEqual(["Password:", "    Another part is done.", "Installing (5 s)"]);
    out.raw("Password: ");
    out.raw("\r\nThank you.\n");
    expect(screen.all().map(words).slice(2)).toEqual(["Password:", "Thank you.", "Installing (5 s)"]);
    expect(screen.cursor).toBe(false);
    wait.clear();
  });

  it.each([{}, { NO_COLOR: "1" }])("while a program has the terminal no line comes between: they stand under it when it ends, or at the end of the run (%j)", (env) => {
    terminalEnv(env);
    for (const close of [false, true]) {
      const { out, screen, stream } = aTerminal();
      const bottom = bottomOf(stream);
      const [first, second] = [bottom.leave(true), bottom.leave(true)];
      out.info("One.");
      second();
      out.warn("Two.");
      expect(screen.written).not.toMatch(/One|Two/);
      if (close) bottom.close();
      else first();
      expect(screen.all().filter(Boolean)).toEqual(["    One.", "  ! Two."]);
      out.info("Three.");
      expect(screen.all().filter(Boolean).at(-1)).toBe("    Three.");
    }
  });

  // `ssh -t` turns that off for as long as it has the terminal.
  it("no line needs a terminal that goes back to the left at a line end by itself", () => {
    for (const env of [{}, { NO_COLOR: "1" }]) {
      terminalEnv(env);
      const { out, screen } = aTerminal();
      out.title("1.2.3");
      out.step("A part", { n: 1, of: 2 });
      out.info("One.\nTwo.");
      out.block("three\nfour");
      out.raw("five\nsix");
      out.wait("Waiting").fail({ what: "It is off.", why: "nobody knows.", fix: "turn it on." });
      expect(screen.written).not.toMatch(/(?<!\r)\n/);
    }
  });

  it("survives a terminal that was closed", () => {
    const { out, stream } = aTerminal();
    out.wait("Waiting");
    expect(() => stream.emit("error", new Error("EIO"))).not.toThrow();
  });
});

describe("a wait where nothing can move", () => {
  function pipe() {
    let text = "";
    const stream = Object.assign(new EventEmitter(), { write: (s: string) => ((text += s), true) });
    return { out: consoleOutput(stream as unknown as NodeJS.WriteStream, stream as unknown as NodeJS.WriteStream), text: () => text };
  }

  it("prints its words once, other words once more, and its result", () => {
    const { out, text } = pipe();
    const wait = out.wait("Waiting for the server");
    pass(60);
    wait.say("Waiting for the server");
    wait.say("Waiting for its answer");
    out.wait("").clear();
    out.info("Meanwhile.");
    wait.done("It answered.");
    expect(text()).toBe("    Waiting for the server\n    Waiting for its answer\n    Meanwhile.\n  ✓ It answered.\n");
    expect(vi.getTimerCount()).toBe(0);
  });

  it("a line and a wait begin under a question of another program", () => {
    const { out, text } = pipe();
    out.raw("Password: ");
    out.info("One.");
    out.raw("Password: ");
    out.wait("Waiting");
    expect(text()).toBe("Password: \n    One.\nPassword: \n    Waiting\n");
  });

  it("does the same on a terminal with NO_COLOR, also when its window is pulled", () => {
    terminalEnv({ NO_COLOR: "1" });
    const { out, screen, resize } = aTerminal();
    const wait = out.wait("Waiting for a server that has quite a long name");
    pass(60);
    resize(40, 24);
    vi.advanceTimersByTime(200);
    wait.done("It answered.");
    expect(screen.written).toBe("    Waiting for a server that has quite a long name\r\n  ✓ It answered.\r\n");
  });
});
