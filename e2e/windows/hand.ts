// What a person does in the folder of one computer, and what lies there afterwards (launch.test.ts, stories.test.ts). The test
// calls it for the computers of this machine. For the Linux server its text goes to a Node.js there (linux-server.ts): so it
// takes nothing but Node.js, and both sides do the same.
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readdirSync, readFileSync, readlinkSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";

/** `put` saves over what is there, `anew` puts it away first and then writes a new file. `to` is only for a move. */
export interface Act {
  do: "put" | "anew" | "delete" | "move";
  path: string;
  text?: string;
  to?: string;
}

/** What one act found: the texts that it took away, by their paths, or why it did nothing. */
export interface Done {
  took: Record<string, string>;
  not?: string;
}

const at = (root: string, path: string): string => (path === "" ? root : join(root, ...path.split("/")));

/** Windows refuses a rename or a delete for a moment while a scanner or the sync itself has the file open. A person tries again. */
function patiently<T>(what: () => T): T {
  for (let i = 0; ; i++) {
    try {
      return what();
    } catch (err) {
      const { code } = err as NodeJS.ErrnoException;
      if (i === 40 || (code !== "EBUSY" && code !== "EPERM" && code !== "EACCES" && code !== "ENOTEMPTY")) throw err;
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 50);
    }
  }
}

/** A text as the answers have it. One that is long, or no text, is its beginning and its sha256: so an answer stays small. */
export function brief(data: string | Buffer): string {
  const bytes = Buffer.from(data as string);
  if (bytes.length <= 2_000) {
    const text = bytes.toString("utf8");
    if (Buffer.from(text).equals(bytes)) return text;
  }
  // Only the beginning as a text: a file of 1 GB is longer than a string can be.
  return `${bytes.length} bytes, ${JSON.stringify(bytes.toString("utf8", 0, 200).slice(0, 40))}, ${createHash("sha256").update(bytes).digest("hex")}`;
}

/** Every file below `root/path` by its path, with its text (`brief`). A link is `-> <target>`. What `leave` names is not looked at. */
export function tree(root: string, path = "", leave: string[] = []): Record<string, string> {
  const out: Record<string, string> = {};
  const walk = (dir: string): void => {
    let list;
    try {
      list = readdirSync(at(root, dir), { withFileTypes: true });
    } catch {
      return; // it went away meanwhile: the next look knows
    }
    for (const e of list) {
      const p = dir === "" ? e.name : `${dir}/${e.name}`;
      if (leave.includes(e.name)) continue;
      if (e.isDirectory()) walk(p);
      else {
        try {
          out[p] = e.isSymbolicLink() ? `-> ${readlinkSync(at(root, p))}` : brief(readFileSync(at(root, p)));
        } catch (err) {
          const { code } = err as NodeJS.ErrnoException;
          if (code !== "ENOENT") out[p] = `not read: ${code}`; // a program has it alone
        }
      }
    }
  };
  walk(path);
  return out;
}

const textAt = (root: string, path: string): Record<string, string> => {
  try {
    return statSync(at(root, path)).isDirectory() ? tree(root, path) : { [path]: brief(readFileSync(at(root, path))) };
  } catch {
    return {};
  }
};

/**
 * Does each act in its turn. One that cannot be done says why. What goes away goes in one step to `bin`, a folder on the same disk
 * that does not sync: so the text that it took is known to the letter, also when another one came a moment before.
 */
export function act(root: string, bin: string, acts: Act[]): Done[] {
  const away = (path: string): Record<string, string> => {
    rmSync(bin, { recursive: true, force: true });
    mkdirSync(bin, { recursive: true });
    patiently(() => renameSync(at(root, path), join(bin, "it")));
    return Object.fromEntries(Object.entries(textAt(bin, "it")).map(([p, text]) => [path + p.slice("it".length), text]));
  };
  return acts.map((a): Done => {
    let took: Record<string, string> = {};
    try {
      const file = at(root, a.path);
      switch (a.do) {
        case "put": {
          mkdirSync(dirname(file), { recursive: true });
          // He saw what is there at the moment he saves: so it is read anew before each try.
          took = patiently(() => {
            const was = textAt(root, a.path);
            writeFileSync(file, a.text!);
            return was;
          });
          break;
        }
        case "anew":
          mkdirSync(dirname(file), { recursive: true });
          if (existsSync(file)) took = away(a.path);
          writeFileSync(file, a.text!, { flag: "wx" }); // a file that came there this very moment stays
          break;
        case "delete":
          took = away(a.path);
          break;
        case "move": {
          const to = at(root, a.to!);
          statSync(file);
          mkdirSync(dirname(to), { recursive: true });
          if (readdirSync(dirname(to)).some((name) => name.toLowerCase() === basename(to).toLowerCase())) return { took, not: "taken" };
          patiently(() => renameSync(file, to));
        }
      }
      return { took };
    } catch (err) {
      return { took, not: String((err as NodeJS.ErrnoException).code ?? err) };
    }
  });
}
