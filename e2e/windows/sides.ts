// The computers and the server of launch.test.ts and stories.test.ts as folders: what a person does in each, and whether all have
// the same.
import { spawn } from "node:child_process";
import { openSync, closeSync } from "node:fs";
import { join } from "node:path";
import { chunksOfBytes, contentIdOfChunks, historyOf } from "../chaos/lib/files-world.ts";
import type { Laptop } from "../src/instances.ts";
import { WINDOWS } from "../src/paths.ts";
import type { Stack } from "../src/stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { act, tree, type Act, type Done } from "./hand.ts";
import type { LinuxServer } from "./linux-server.ts";

export interface Side {
  name: string;
  act(acts: Act[]): Promise<Done[]>;
  /** Every file below `path` with its text, without git's own and without what git leaves out here. */
  tree(path?: string): Promise<Record<string, string>>;
  /** Its disk takes no such name. */
  refuses(path: string): boolean;
}

/** Git's own files differ from one computer to the next (its index), and git judges them itself in these tests. */
const LEAVE = [".git", "__pycache__", ".DS_Store"];

/** state.md §8.1: `windows_char`, `windows_reserved` and `windows_trailing`. */
const REFUSED = /[<>:"|?*]|[. ]$|^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)/i;
export const refusedByWindows = (path: string): boolean => path.split("/").some((name) => REFUSED.test(name));

export function computer(l: Laptop, name: string): Side {
  return {
    name,
    act: async (acts) => act(l.spacePath, `${l.spacePath}.away`, acts),
    tree: async (path) => tree(l.spacePath, path, LEAVE),
    refuses: (path) => WINDOWS && refusedByWindows(path),
  };
}

export function server(l: LinuxServer): Side {
  return { name: l.name, act: (acts) => l.act(acts), tree: (path) => l.tree(path, LEAVE), refuses: () => false };
}

/**
 * The files by the names that the hub has for them (NFC): a disk keeps an accent as it was typed there (state.md §5.2). Two on one
 * disk that differ in that alone stay two.
 */
function spelled(files: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [p, text] of Object.entries(files)) out[p.normalize("NFC") in out ? p : p.normalize("NFC")] = text;
  return out;
}

/** The same files on every side below `path`, two looks one after the other, and `ok` of them. A name that a side refuses is not there. */
export async function same(sides: Side[], path: string, timeoutMs: number, ok: (files: Record<string, string>) => boolean = () => true): Promise<Record<string, string>> {
  let before = "";
  return waitFor(`the same files below ${path === "" ? "the folder" : path} on ${sides.map((s) => s.name).join(", ")}`, async (seen) => {
    const all = (await Promise.all(sides.map((s) => s.tree(path)))).map(spelled);
    const most = Object.assign({}, ...all) as Record<string, string>;
    const wrong = sides.flatMap((s, i) => Object.keys(most).flatMap((p) => {
      const has = all[i]![p];
      if (s.refuses(p)) return has === undefined ? [] : [`${s.name} has ${p}`];
      return has === most[p] ? [] : [`${s.name}: ${p} is ${has === undefined ? "missing" : JSON.stringify(has.slice(0, 60))}, not ${JSON.stringify(most[p]!.slice(0, 60))}`];
    }));
    seen.value = wrong.length > 0 ? wrong.slice(0, 12) : `the same ${Object.keys(most).length} files, and still not what is waited for: ${Object.keys(most).slice(0, 20).join(", ")}`;
    const now = JSON.stringify(Object.entries(most).sort());
    const still = wrong.length === 0 && now === before;
    before = now;
    return still && ok(most) ? most : undefined;
  }, { timeoutMs, intervalMs: 1_500 });
}

/** Whether the hub has this text as the newest or an older version of the file. */
export async function kept(s: Stack, path: string, text: string): Promise<boolean> {
  const id = contentIdOfChunks(chunksOfBytes(Buffer.from(text)));
  return (await historyOf({ phone: s.phone, ns: s.spaceNs }, path)).some((v) => v.entry?.contentId === id);
}

/**
 * A program on the PC has the file open and shares it with nobody, as some editors, Office and databases do. Gives back what closes
 * it. Only Windows has such a lock: elsewhere the file is just open.
 */
export async function holds(root: string, path: string): Promise<() => Promise<void>> {
  const file = join(root, ...path.split("/"));
  if (!WINDOWS) {
    const fd = openSync(file, "r+");
    return async () => closeSync(fd);
  }
  // The sync or a scanner can have it for a moment: a person opens it again. A file that is gone is an error at once.
  const script = "$f = $null; for ($i = 0; -not $f; $i++) { try { $f = [IO.File]::Open($env:HELD, 'Open', 'ReadWrite', 'None') } catch { if ($i -eq 50 -or -not (Test-Path -LiteralPath $env:HELD)) { throw }; Start-Sleep -Milliseconds 100 } }; " +
    "[Console]::Out.WriteLine('held'); [void][Console]::In.ReadLine(); $f.Close()";
  const child = spawn("powershell.exe", ["-NoProfile", "-NonInteractive", "-Command", script], { env: { ...process.env, HELD: file }, stdio: ["pipe", "pipe", "pipe"], windowsHide: true });
  let said = "";
  for (const out of [child.stdout, child.stderr]) out.on("data", (d: Buffer) => (said += d.toString("utf8")));
  const end = new Promise<void>((resolve) => child.on("close", () => resolve()).on("error", (err) => { said += String(err); resolve(); }));
  await waitFor(`a program holds ${path}`, (seen) => {
    seen.value = said;
    if (child.exitCode !== null) throw new Error(`the program that holds ${path} ended: ${said}`);
    return said.includes("held") ? true : undefined;
  }, { timeoutMs: 60_000, intervalMs: 50 });
  return async () => {
    child.stdin.end("\n");
    await end;
    await sleep(50);
  };
}
