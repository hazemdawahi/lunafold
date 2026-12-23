import { EventEmitter } from "node:events";
import { encode, renderUnicodeCompact } from "uqr";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { consoleOutput } from "../../src/io/output.ts";
import { fitCode } from "../../src/lib/qr.ts";
import { terminalEnv } from "../terminal/env.ts";
import { terminalStream } from "../terminal/screen.ts";

const ends: (() => void)[] = [];
beforeEach(() => {
  terminalEnv();
  vi.useFakeTimers();
});
afterEach(() => {
  for (const end of ends.splice(0)) end();
  vi.useRealTimers();
});

/** 98 characters, as the link that a phone gets. */
const LINK = "https://lunafold-k3x9a2.sam-smith.workers.dev/setup#code=lfs_0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZa";
const OVER = { scan: "Scan this with your phone.", open: "Open this link on your phone:" };
const drawnBy = (link: string, ecc: "M" | "L") => renderUnicodeCompact(link, { ecc, border: 2 }).split("\n");
const BLOCKS = /^ {2}([█▀▄ ]{20,})$/;

const WAITING = "Waiting for your phone";

/** What stands in the window: the rows of the code without their margin, the lines over it, and the last line. */
function read(window: string[]) {
  const isCode = (row: string) => /^ {2}[█▀▄][█▀▄ ]{20,}$/.test(row);
  return {
    code: window.filter(isCode).map((row) => row.slice(2)),
    over: window.filter((row) => !isCode(row)).slice(0, -1),
    last: window.at(-1)?.replace(/^ {2}[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏] /, ""),
  };
}

function aTerminal(columns: number, rows: number) {
  const t = terminalStream(columns, rows);
  const out = consoleOutput(t.stream, t.stream, { fitCode });
  return {
    ...t,
    out,
    show(link = LINK) {
      const code = out.code(link, WAITING, OVER);
      ends.push(code.clear);
      return code;
    },
    read: () => read(t.screen.window()),
    /** A person pulls the window to another size, and lets go. */
    pull(newColumns: number, newRows: number) {
      t.resize(newColumns, newRows);
      vi.advanceTimersByTime(150);
    },
  };
}

describe("a code to scan", () => {
  it.each([
    [80, 40, "M"],
    [80, 30, "M"],
    [80, 24, "M"],
    [80, 23, "L"],
    [80, 22, "L"],
    [80, 21, null],
    [80, 12, null],
    [50, 24, "M"],
    [50, 22, "L"],
    [46, 30, "L"],
    [43, 22, "L"],
    [42, 30, null],
    [40, 40, null],
  ] as const)("in a window of %i x %i: level %s, whole, with the waiting line under it", (columns, rows, ecc) => {
    const { out, show, read, screen } = aTerminal(columns, rows);
    for (let i = 0; i < 50; i++) out.info("A line from before.");
    show();
    expect(read().last).toBe(WAITING);
    expect(read().code).toEqual(ecc === null ? [] : drawnBy(LINK, ecc));
    // A link that is a code is not shown as text: a person would copy it into the browser of this computer.
    expect(screen.written.includes(LINK)).toBe(ecc === null);
    expect(screen.written.includes(OVER.open)).toBe(ecc === null);
    expect(screen.written.includes(OVER.scan)).toBe(ecc !== null);
    expect(screen.written.includes("Make this window larger (43 x 22)")).toBe(ecc === null);
  });

  it.each([30, 50, 70, 90, 98, 106, 120, 150].flatMap((length) => (["M", "L"] as const).map((ecc) => [length, ecc] as const)))(
    "of a link with %i characters at level %s is what the library draws",
    (length, ecc) => {
      const link = LINK.padEnd(length, "x").slice(0, length);
      const rows = drawnBy(link, ecc);
      const { show, read } = aTerminal((rows[0] ?? "").length + 2, rows.length + 1);
      show(link);
      expect(read()).toEqual({ code: rows, over: [], last: WAITING });
    },
  );

  it("is black on white whatever the colors of the terminal are", () => {
    const { show, screen } = aTerminal(80, 24);
    show();
    const rows = screen.written.split("\r\n").filter((row) => /[█▀]/.test(row));
    expect(rows).toEqual(drawnBy(LINK, "M").map((row) => `  \u001b[38;5;231;48;5;16m${row}\u001b[0m`));
  });

  it("comes when the window grows, and is drawn again when it changes", () => {
    const { out, show, read, pull, screen } = aTerminal(80, 18);
    out.success("The hub is there.");
    show();
    expect(read()).toMatchObject({ code: [], last: WAITING });
    pull(80, 30);
    expect(read()).toEqual({ code: drawnBy(LINK, "M"), over: ["  ✓ The hub is there.", `    ${OVER.scan}`], last: WAITING });
    pull(80, 23);
    expect(read()).toMatchObject({ code: drawnBy(LINK, "L"), last: WAITING });
    pull(80, 12);
    expect(read()).toMatchObject({ code: [], last: WAITING });
    pull(200, 50);
    expect(read()).toEqual({ code: drawnBy(LINK, "M"), over: ["  ✓ The hub is there.", `    ${OVER.scan}`], last: WAITING });
    expect(screen.all()).toHaveLength(26);
  });

  it.each([20, 10])("takes no line away that came after a part of it had left a window of %i rows", (rows) => {
    const { out, show, read, pull, screen } = aTerminal(80, 30);
    show();
    pull(80, rows);
    out.success("The hub is there.");
    pull(80, 40);
    expect(read().code).toEqual(expect.arrayContaining(drawnBy(LINK, "M")));
    expect(screen.all()).toContain("  ✓ The hub is there.");
  });

  it("stays the last on the screen, takes another link, and leaves one line when it ends", () => {
    const { out, show, read, screen } = aTerminal(80, 30);
    const code = show();
    out.info("Someone else used the code.");
    code.renew(`${LINK}b`);
    code.say("Waiting for your phone. No phone? Press Enter");
    expect(read()).toEqual({
      code: drawnBy(`${LINK}b`, "M"),
      over: ["    Someone else used the code.", `    ${OVER.scan}`],
      last: "Waiting for your phone. No phone? Press Enter",
    });
    code.done("Your phone is connected.");
    expect(screen.all()).toEqual(["    Someone else used the code.", "  ✓ Your phone is connected.", ""]);
  });
});

describe("where colors or drawings are not possible", () => {
  /** The dark parts of a code, from its half blocks: the ink of the terminal draws the white ones, or the black ones. */
  const dark = (rows: string[], ink: "white" | "black", size: number) =>
    rows
      .flatMap((row) => ["█▀", "█▄"].map((half) => [...row.padEnd(size)].map((block) => half.includes(block) === (ink === "black"))))
      .slice(0, size);

  it.each([
    ["dark", "15;0", "white"],
    ["light", "0;15", "black"],
  ] as const)("NO_COLOR on a %s background keeps the dark parts dark", (_, ground, ink) => {
    terminalEnv({ NO_COLOR: "1", COLORFGBG: ground });
    const { show, screen } = aTerminal(80, 25);
    show();
    const { data, size } = encode(LINK, { ecc: "M", border: 2 });
    const rows = screen.written.split("\r\n").slice(1, 24).map((row) => row.slice(2));
    expect(dark(rows, ink, size)).toEqual(data);
  });

  it("NO_COLOR prints the code again when the window grows, and nothing when it stays the same", () => {
    terminalEnv({ NO_COLOR: "1" });
    const { show, screen, pull } = aTerminal(80, 18);
    show();
    const before = screen.written;
    expect(before).toContain(LINK);
    pull(80, 19);
    pull(80, 25);
    pull(80, 30);
    expect(screen.written.slice(before.length)).toBe([`    ${OVER.scan}`, ...drawnBy(LINK, "M").map((row) => `  ${row}`), `    ${WAITING}`, ""].join("\r\n"));
  });

  // The words under it take more than one row there, and the cursor stands under them.
  it.each([
    [80, 24, WAITING, "L"],
    [80, 23, WAITING, "L"],
    [80, 22, WAITING, null],
    [46, 24, "Waiting for your phone. No phone? Press Enter", "L"],
    [46, 23, "Waiting for your phone. No phone? Press Enter", null],
  ] as const)("NO_COLOR in a window of %i x %i, with `%s` under it: the whole code (%s) or the link", (columns, rows, waiting, ecc) => {
    terminalEnv({ NO_COLOR: "1" });
    const { out, screen } = aTerminal(columns, rows);
    out.code(LINK, waiting, OVER);
    expect(read(screen.window()).code).toEqual(ecc === null ? [] : drawnBy(LINK, ecc));
    expect(screen.written.includes(LINK)).toBe(ecc === null);
    if (ecc === null) expect(screen.written.replace(/\s+/g, " ")).toContain(`Make this window larger (43 x ${rows + 1}) and a code to scan appears.`);
  });

  it.each([
    ["TERM=dumb", { TERM: "dumb" }],
    ["a locale without UTF-8", { LC_ALL: "C" }],
  ])("%s gets the link, and no word about a larger window", (_, env) => {
    terminalEnv(env);
    const { show, screen } = aTerminal(80, 40);
    show();
    expect(screen.written).toContain(LINK);
    expect(screen.written).not.toMatch(/[█▀▄]|larger/);
  });

  it("a pipe gets the link once", () => {
    let text = "";
    const pipe = Object.assign(new EventEmitter(), { write: (s: string) => ((text += s), true) }) as unknown as NodeJS.WriteStream;
    consoleOutput(pipe, pipe, { fitCode }).code(LINK, WAITING, OVER).done("Your phone is connected.");
    expect(text).toBe(`    ${OVER.open}\n    ${LINK}\n    ${WAITING}\n  ✓ Your phone is connected.\n`);
  });
});
