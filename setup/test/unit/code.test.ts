import { EventEmitter } from "node:events";
import { encode, renderUnicodeCompact } from "uqr";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { consoleOutput } from "../../src/io/output.ts";
import { fitCode } from "../../src/lib/qr.ts";
import { scan } from "../helpers/scan.ts";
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
  // The words over it stay in the window too, on a smaller code before none. Where not even that has room they are left out:
  // the line under the code says what is waited for.
  it.each([
    [80, 40, "M", true],
    [80, 25, "M", true],
    [80, 24, "L", true],
    [80, 23, "L", true],
    [80, 22, "L", false],
    [80, 21, null, false],
    [80, 12, null, false],
    [50, 25, "M", true],
    [50, 22, "L", false],
    [46, 30, "L", true],
    [43, 23, "L", true],
    [43, 22, "L", false],
    [42, 30, null, false],
    [40, 40, null, false],
  ] as const)("in a window of %i x %i: level %s, whole, with the waiting line under it; its words over it: %s", (columns, rows, ecc, said) => {
    const { out, show, read, screen } = aTerminal(columns, rows);
    for (let i = 0; i < 50; i++) out.info("A line from before.");
    show();
    expect(read().last).toBe(WAITING);
    expect(read().code).toEqual(ecc === null ? [] : drawnBy(LINK, ecc));
    expect(read().over.includes(`    ${OVER.scan}`)).toBe(said);
    // A link that is a code is not shown as text: a person would copy it into the browser of this computer.
    expect(screen.written.includes(LINK)).toBe(ecc === null);
    expect(screen.written.includes(OVER.open)).toBe(ecc === null);
    expect(screen.written.includes(OVER.scan)).toBe(said);
    expect(screen.written.includes("Make this window larger (43 x 22)")).toBe(ecc === null);
  });

  it.each([30, 50, 70, 90, 98, 106, 120, 150].flatMap((length) => (["M", "L"] as const).map((ecc) => [length, ecc] as const)))(
    "of a link with %i characters at level %s is what the library draws",
    (length, ecc) => {
      const link = LINK.padEnd(length, "x").slice(0, length);
      const rows = drawnBy(link, ecc);
      const { show, read } = aTerminal((rows[0] ?? "").length + 2, rows.length + 2);
      show(link);
      expect(read()).toEqual({ code: rows, over: [`    ${OVER.scan}`], last: WAITING });
    },
  );

  // The words of a code that is a link for this computer too: the link stands under them.
  it.each([
    [80, 40, "M", true, true],
    [80, 26, "L", true, true],
    [80, 25, "L", false, true],
    [80, 24, "L", false, true],
    [80, 23, "L", false, false],
    [50, 25, "L", false, true],
    [50, 24, "M", false, false],
  ] as const)("with its link under the words, in a window of %i x %i: level %s, the words: %s, the link: %s", (columns, rows, ecc, words, link) => {
    const { out, read, screen } = aTerminal(columns, rows);
    const scan = "Scan this with your phone, or open the link on any device. Then confirm with your fingerprint, face or screen lock.";
    ends.push(out.code(LINK, WAITING, { ...OVER, scan: `${scan}\n${LINK}` }).clear);
    // The code is whole: a line that takes two rows was counted as two.
    expect(read()).toMatchObject({ code: drawnBy(LINK, ecc), last: WAITING });
    expect([screen.written.includes("Scan this with your phone"), screen.written.includes(LINK)]).toEqual([words, link]);
  });

  // The dashboard's: its link stands above as lines that stay, since at 24 rows the code of a long one takes all but one.
  it.each([
    [80, 24, "L"],
    [50, 24, "L"],
    [80, 12, null],
    [50, 12, null],
  ] as const)("under its own link, in a window of %i x %i: level %s, and the link is not shown twice", (columns, rows, ecc) => {
    const link = "https://lunafold-k3x9a2.lunafold-7q2m.workers.dev/setup#code=lfs_q3Zk9TnW8yLhR2vXbM5sJdPfG7aEuC4oKiQ1wNxYz6B";
    const { out, read, screen } = aTerminal(columns, rows);
    out.info(`Open this link on any device.\n${link}`);
    ends.push(out.code(link, WAITING, { scan: "Or scan this with your phone:" }).clear);
    expect(read()).toMatchObject({ code: ecc === null ? [] : drawnBy(link, ecc), last: WAITING });
    expect(screen.window().length).toBeLessThanOrEqual(rows);
    expect(screen.all().join("").split(link)).toHaveLength(2);
    expect(screen.written.includes("Make this window larger (47 x 24)")).toBe(ecc === null);
  });

  it("is black on white whatever the colors of the terminal are", () => {
    const { show, screen } = aTerminal(80, 25);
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

  it("gives its place to the link when no browser took that one", () => {
    const { show, read, screen } = aTerminal(80, 30);
    const code = show();
    code.bare();
    // Setup breaks no link: a terminal that wraps it still opens it as one.
    expect(read()).toEqual({ code: [], over: [`    ${OVER.open}`, `    ${LINK.slice(0, 76)}`, LINK.slice(76)], last: WAITING });
    code.renew(`${LINK}b`);
    expect(screen.window().join("")).toContain(`${LINK}b`);
    code.done("Your phone is connected.");
    expect(screen.all()).toEqual(["  ✓ Your phone is connected.", ""]);
  });
});

it("a phone reads each code back, also the smaller one that a low window gets", () => {
  const sizes = new Set<number>();
  for (let name = 1; name <= 40; name++) {
    const link = LINK.replace("sam-smith", "a".repeat(name));
    for (let rows = 20; rows <= 30; rows++) {
      const { lines } = fitCode(link, { columns: 80, rows });
      if (lines === null) continue;
      expect(scan(lines), `${name} letters, ${rows} rows`).toBe(link);
      sizes.add(lines.length);
    }
  }
  expect([...sizes].sort()).toEqual([21, 23, 25, 27]);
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
    const { show, screen } = aTerminal(80, 26);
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
    pull(80, 26);
    pull(80, 30);
    expect(screen.written.slice(before.length)).toBe([`    ${OVER.scan}`, ...drawnBy(LINK, "M").map((row) => `  ${row}`), `    ${WAITING}`, ""].join("\r\n"));
  });

  // The words under it take more than one row there, and the cursor stands under them.
  it.each([
    [80, 26, WAITING, "M", true],
    [80, 24, WAITING, "L", true],
    [80, 23, WAITING, "L", false],
    [80, 22, WAITING, null, false],
    [46, 25, "Waiting for your phone. No phone? Press Enter", "L", true],
    [46, 24, "Waiting for your phone. No phone? Press Enter", "L", false],
    [46, 23, "Waiting for your phone. No phone? Press Enter", null, false],
  ] as const)("NO_COLOR in a window of %i x %i, with `%s` under it: the whole code (%s) or the link, and its words: %s", (columns, rows, waiting, ecc, said) => {
    terminalEnv({ NO_COLOR: "1" });
    const { out, screen } = aTerminal(columns, rows);
    out.code(LINK, waiting, OVER);
    expect(read(screen.window()).code).toEqual(ecc === null ? [] : drawnBy(LINK, ecc));
    expect(screen.window().includes(`    ${OVER.scan}`)).toBe(said);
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
