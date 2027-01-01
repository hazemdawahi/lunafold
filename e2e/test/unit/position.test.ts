// The position of a run (src/position.ts): its lists name files that are there, and GitHub runs every case in each of its
// positions, as people get it on each push and with sessions of our own each night. The rows of the workflows are read as
// text, and make says what a row of the night runs. So the whole way is held, from the row to vitest: a run in the wrong
// position finds files too, and is green.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it, vi } from "vitest";
import { E2E_ROOT, REPO_ROOT } from "../../src/paths.ts";
import { SLEEPING } from "../../../contracts/ts/src/launch.ts";
import { ASLEEP_ONLY, BIG_ONLY, BIG_TOO, BOTH, files, ON_ONLY, runsHere, testFiles, WAKES, wakes, wrongPosition, type Position } from "../../src/position.ts";

/** One run of vitest. */
interface Run {
  /** The row that starts it. */
  name: string;
  at: Position;
  /** The separate way for very large files is awake. */
  big: boolean;
  mac: boolean;
  /** The folders of its vitest config. */
  folders: string[];
  /** What stands behind `vitest run`. */
  args: string[];
}

/** The words of a command line: a quoted text belongs to its word, without the quotes. */
const words = (line: string): string[] => (line.match(/(?:[^\s'"]|'[^']*'|"[^"]*")+/g) ?? []).map((w) => w.replace(/'([^']*)'|"([^"]*)"/g, "$1$2"));

/** The commands that a target of the Makefile would run: with -n make prints them and starts none. */
const make = (...args: string[]): string => execFileSync("make", ["-n", ...args], { cwd: REPO_ROOT, encoding: "utf8", env: { PATH: process.env.PATH } });

const FOLDERS: Record<string, string[]> = { test: ["test"], "run test:chaos": ["chaos", "stress"], "run test:lanes": ["lanes"], "run test:hostile": ["hostile"] };

/** The runs of vitest in a text of commands, such as `cd e2e && LUNAFOLD_E2E_SESSIONS=on npm run test:chaos -- chaos/git.test.ts`. */
const runs = (name: string, commands: string, os = ""): Run[] =>
  [...commands.matchAll(/(?:LUNAFOLD_E2E_BIG_FILES=(\S*) )?(?:LUNAFOLD_E2E_SESSIONS=(\S*) )?npm (test|run test:chaos|run test:lanes|run test:hostile)\b(?: -- ([^&\n]*))?/g)].map((m) => ({
    name, big: m[1] === "on", at: m[2] === "on" || m[2] === "awake" ? m[2] : "off", mac: os.startsWith("macos"), folders: FOLDERS[m[3]!]!, args: words(m[4] ?? ""),
  }));

const workflow = (name: string): string => readFileSync(join(REPO_ROOT, ".github", "workflows", name), "utf8");

/** Its lines without the comments, and a folded text (`>-`) in the line that begins it. */
function lines(name: string): string[] {
  const all: string[] = [];
  let folded = Infinity;
  for (const line of workflow(name).split("\n").filter((l) => !/^\s*(#|$)/.test(l))) {
    const depth = line.search(/\S/);
    if (depth > folded) all[all.length - 1] += ` ${line.trim()}`;
    else {
      folded = line.endsWith(" >-") ? depth : Infinity;
      all.push(line.replace(/ >-$/, ""));
    }
  }
  return all;
}

/** The rows of its matrices, each with its job: `- part: …` or `- lane: …` with the fields below it, or all of them in braces. */
function matrix(name: string): { job: string; fields: Record<string, string> }[] {
  const rows: { job: string; fields: Record<string, string> }[] = [];
  const pairs = (texts: string[]): Record<string, string> => Object.fromEntries(texts.map((t) => [t.slice(0, t.indexOf(":")), t.slice(t.indexOf(":") + 2)]));
  let job = "";
  let row: Record<string, string> | null = null;
  for (const line of lines(name)) {
    job = /^ {2}([\w-]+):$/.exec(line)?.[1] ?? job;
    const first = /^ {10}- (?:\{ (.*) \}|((?:part|lane): .*))$/.exec(line);
    const next = /^ {12}(\w+: .*)$/.exec(line);
    if (first !== null) rows.push({ job, fields: (row = pairs(first[1]?.split(", ") ?? [first[2]!])) });
    else if (row !== null && next !== null) Object.assign(row, pairs([next[1]!]));
    else row = null;
  }
  return rows;
}

/** What `$REST` stands for in the rows that share what no other row names. */
const rest = lines("ci.yml").map((l) => /^ {6}REST: (.*)$/.exec(l)?.[1]).find((l) => l !== undefined) ?? "";
const push = matrix("ci.yml").flatMap(({ job, fields: { part, tests = "" } }) => {
  const script = { e2e: "test", chaos: "run test:chaos" }[job];
  return script === undefined ? [] : runs(`ci.yml ${job} (${part})`, `npm ${script} -- ${tests.replace("$REST", rest)}`);
});
const night = matrix("nightly.yml").flatMap(({ fields: { lane, os, run = "" } }) => (run.startsWith("make ") ? runs(`nightly.yml ${lane}`, make(...words(run).slice(1)), os) : []));
/** The same on clean machines, beside the two: what it names has to be there. */
const proof = runs("proof.yml", lines("proof.yml").join("\n"));

const after = (args: string[], option: string): string[] => args.flatMap((a, i) => (a === option ? [args[i + 1] ?? ""] : []));
const pattern = (run: Run): string | undefined => after(run.args, "-t")[0];
const starts = (run: Run, file: string): boolean => {
  const names = run.args.filter((a, i) => !a.startsWith("-") && !["--exclude", "-t"].includes(run.args[i - 1] ?? ""));
  return run.folders.includes(file.split("/")[0]!) && runsHere(file, run.at, run.big) && !after(run.args, "--exclude").includes(file) && (names.length === 0 || names.includes(file));
};

/** A case of a table has something of its row in its name, such as `place $place: …`: each number of a row can stand there. */
const ofRows = (name: string): string[] => (/\$(\w+|\{[^}]*\})/.test(name) ? Array.from({ length: 30 }, (_, i) => name.replace(/\$(\w+|\{[^}]*\})/g, String(i + 1))) : [name]);

/** The names of a file's cases as vitest looks for a pattern in them, the ones of what stands around them first: as far as they are plain text. */
function cases(file: string): string[] {
  const names: string[] = [];
  let around: { depth: number; name: string }[] = [];
  for (const [, space, kind, , name] of readFileSync(join(E2E_ROOT, file), "utf8").matchAll(/^( *)(it|describe)(?:\.\w+(?:\([^)]*\))?)*\(\s*(["'`])(.+?)\3,/gm)) {
    const depth = space!.length;
    around = around.filter((a) => a.depth < depth);
    if (kind === "it") names.push(...ofRows([...around.map((a) => a.name), name].join(" > ")));
    else around.push({ depth, name: name! });
  }
  return names;
}

/** What none of these runs starts in a position: a file, or some of its cases. */
const missing = (from: Run[], of: string[], at: Position, big = false): string[] =>
  of.filter((file) => runsHere(file, at, big)).flatMap((file) => {
    const found = from.filter((r) => r.at === at && r.big === big && starts(r, file));
    const where = `${file}, ${at}${big ? ", with the way for very large files" : ""}`;
    if (found.length === 0) return [where];
    return cases(file).filter((name) => !found.some((r) => new RegExp(pattern(r) ?? "").test(name))).map((name) => `${where}: ${name}`);
  });

const [test, chaos, lanes, hostile] = [testFiles("test"), testFiles("chaos", "stress"), testFiles("lanes"), testFiles("hostile")];
const all = [...test, ...chaos, ...lanes, ...hostile];

describe("the position of a run", () => {
  it("the lists name files that are there, each of them once", () => {
    for (const named of [[...ON_ONLY, ...BOTH], [...BIG_ONLY, ...BIG_TOO]]) {
    expect(named.filter((f) => !all.includes(f))).toEqual([]);
    expect(named.filter((f, i) => named.indexOf(f) !== i)).toEqual([]);
    }
    const asleep = [...ON_ONLY, ...ASLEEP_ONLY, ...Object.keys(WAKES)];
    expect(asleep.filter((f) => ![...all, ...testFiles("windows")].includes(f))).toEqual([]);
    expect(asleep.filter((f, i) => asleep.indexOf(f) !== i)).toEqual([]);
  });

  it("a file wakes what its line names in a run as people get it, one without a line nothing, and all of it at night", () => {
    const at = (file: string, position: Position) => wakes(join(E2E_ROOT, ...file.split("/")), position);
    expect([at("chaos/links.test.ts", "off"), at("test/older-version.test.ts", "off"), at("test/new.test.ts", "off")]).toEqual(["file_apps", "", ""]);
    expect([at("test/ports.test.ts", "awake"), at("test/push.test.ts", "on")]).toEqual(["all", "all"]);
    expect(Object.entries(WAKES).filter(([, names]) => names.length === 0 || names.some((n) => n === "sessions" || !SLEEPING.includes(n)))).toEqual([]);
    expect(process.env.LUNAFOLD_E2E_AWAKE, "this file has no line").toBe(wakes(import.meta.filename));
  });

  it("a file that no list names runs as people get it, and only so", () => {
    expect([runsHere("test/new.test.ts", "off", false), runsHere("test/new.test.ts", "on", false), runsHere("test/new.test.ts", "awake", false), runsHere("test/new.test.ts", "off", true)]).toEqual([true, false, false, false]);
  });

  it("a named file of the other position is refused with the line to type", () => {
    const off = (...args: string[]) => wrongPosition(all, ["run", ...args], false, false);
    expect(off("test/big-files-stop.test.ts")).toBe("test/big-files-stop.test.ts is about the separate way for very large files. Type: LUNAFOLD_E2E_BIG_FILES=on npm test -- test/big-files-stop.test.ts");
    expect(wrongPosition(all, ["run", "test/values.test.ts"], false, true)).toBe("test/values.test.ts runs without the separate way for very large files, as people get it. Type: npm test -- test/values.test.ts");
    expect(off("test/tui-return.test.ts")).toBe("test/tui-return.test.ts is about Lunafold's own sessions. Type: LUNAFOLD_E2E_SESSIONS=on npm test -- test/tui-return.test.ts");
    expect(off("chaos/power.test.ts")).toMatch(/ LUNAFOLD_E2E_SESSIONS=on npm run test:chaos -- chaos\/power\.test\.ts$/);
    expect(off("test/values.test.ts", "tui-return")).toMatch(/^test\/tui-return/);
    expect([off(), off("--exclude", "test/tui-return.test.ts"), off("-t", "storm"), off("test/join.test.ts"), off("test/nowhere.test.ts")]).toEqual([null, null, null, null, null]);
    expect(wrongPosition(all, ["run", "test/values.test.ts"], true, false)).toBe("test/values.test.ts runs without Lunafold's own sessions, as people get it. Type: npm test -- test/values.test.ts");
    expect(wrongPosition(all, ["run"], true, false)).toBeNull();
    expect(off("test/ports.test.ts")).toBe("test/ports.test.ts is about what sleeps in this version. Type: LUNAFOLD_E2E_SESSIONS=awake npm test -- test/ports.test.ts");
    expect(wrongPosition(all, ["run", "test/ports.test.ts"], "awake", false)).toBeNull();
  });

  it("a value that is neither on nor off means off, and the run says so", () => {
    const said = vi.spyOn(console, "warn").mockReturnValue();
    try {
      for (const value of ["on", "awake", "off", "", undefined, "true"]) {
        vi.stubEnv("LUNAFOLD_E2E_SESSIONS", value);
        files("test");
      }
      expect(said.mock.calls).toEqual([[`LUNAFOLD_E2E_SESSIONS=true means off: only "on" turns Lunafold's own sessions on.`]]);
    } finally {
      vi.unstubAllEnvs();
      said.mockRestore();
    }
  });

  it("nothing of a push has sessions of our own, and in the night only the word of its row turns them on", () => {
    expect(workflow("ci.yml")).not.toMatch(/SESSIONS|BIG_FILES/);
    // Make would take it from its environment.
    expect(workflow("nightly.yml")).not.toMatch(/LUNAFOLD_E2E_(SESSIONS|BIG_FILES)/);
    const positions = (...args: string[]) => runs("", make(...args)).map((r) => r.at);
    for (const target of ["chaos", "e2e-part", "hostile"]) {
      expect([positions(target), positions(target, "SESSIONS=on"), positions(target, "SESSIONS=awake")], `make ${target}`).toEqual([["off"], ["on"], ["awake"]]);
    }
    expect(positions("e2e")).toEqual(["off", "awake", "on"]);
    for (const target of ["chaos", "e2e-part"]) expect([make(target), make(target, "BIG_FILES=on")].map((c) => runs("", c).map((r) => r.big)), `make ${target}`).toEqual([[false], [true]]);
  });

  it("GitHub runs every case as people get it on each push, with sessions of our own each night, and the chaos suite on a Mac too", () => {
    const [linux, mac] = [night.filter((r) => !r.mac), night.filter((r) => r.mac)];
    expect(missing(push, [...test, ...chaos], "off"), "on a push").toEqual([]);
    expect(missing(linux, all, "on"), "at night, with sessions of our own").toEqual([]);
    expect(missing(linux, all, "awake"), "at night, what sleeps in this version").toEqual([]);
    // Too slow or too rough for a push.
    expect(missing(linux, [...lanes, ...hostile], "off"), "the lanes of the night").toEqual([]);
    expect([...missing(mac, chaos, "off"), ...missing(mac, chaos, "awake"), ...missing(mac, chaos, "on")], "at night, on a Mac").toEqual([]);
    expect([...missing(linux, all, "off", true), ...missing(linux, all, "on", true)], "at night, with the way for very large files").toEqual([]);
    expect([...missing(mac, chaos, "off", true), ...missing(mac, chaos, "on", true)], "at night, with that way, on a Mac").toEqual([]);
  });

  it("rows that share their files have all shares between them, each of them once", () => {
    const shares = new Map<string, string[]>();
    for (const r of [...push, ...night, ...proof]) {
      for (const [, k, n] of r.args.flatMap((a) => [...a.matchAll(/^--shard=(\d+)\/(\d+)$/g)])) {
        const of = JSON.stringify([r.at, r.big, r.mac, r.folders, r.args.filter((a) => !a.startsWith("--shard=")), n]);
        shares.set(of, [...(shares.get(of) ?? []), k!].sort());
      }
    }
    expect(shares.size, "the rows `rest` of a push").toBeGreaterThan(0);
    for (const [of, have] of shares) expect(have, of).toEqual(Array.from({ length: Number((JSON.parse(of) as unknown[]).at(-1)) }, (_, i) => String(i + 1)));
  });

  it("no row names a file that is not there or that its position leaves out, and each word of a pattern finds a case", () => {
    const wrong = [...push, ...night, ...proof].flatMap((r) => {
      const found = all.filter((f) => starts(r, f));
      const left = after(r.args, "--exclude");
      const p = pattern(r);
      // `(a|b)` and `^(?!.*(a|b))` have two words. A word that finds nothing leaves its case out, or runs it in another row.
      const sought = p === undefined ? [] : [p, ...(/\(([^()?]+)\)/.exec(p)?.[1]?.split("|") ?? [])];
      return [
        ...r.args.filter((a) => a.endsWith(".test.ts") && (!all.includes(a) || !(left.includes(a) || runsHere(a, r.at, r.big)))).map((f) => `${r.name}: ${f}`),
        ...(found.length === 0 ? [`${r.name}: no file`] : []),
        ...sought.filter((s) => !found.some((f) => cases(f).some((name) => new RegExp(s).test(name)))).map((s) => `${r.name}: no case for ${s}`),
      ];
    });
    expect(wrong).toEqual([]);
    expect([push.length > 10, night.length > 10, proof.length > 2]).toEqual([true, true, true]);
  });
});
