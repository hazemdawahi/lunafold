// Looks for values where none may stand (values.md §1, §6.7): in every file below a folder, in each form that bytes keep.
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

/** A text as bytes can hold it: as it is, or in base64, where it reads in three ways, by the bytes in front of it. */
export function forms(text: string): string[] {
  const in64 = (before: number) => Buffer.from("\0".repeat(before) + text).toString("base64").slice([0, 2, 3][before], Math.floor(((before + text.length) * 4) / 3));
  return [text, in64(0), in64(1), in64(2)];
}

/** Looks at files that a program changes meanwhile: when one goes between two steps, as a temp file does, it looks again. */
export function steady<T>(look: () => T): T {
  for (;;) {
    try {
      return look();
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
    }
  }
}

/** The files below `dir` that hold one of the texts. */
export function holding(dir: string, texts: string[]): string[] {
  const looked = texts.flatMap(forms);
  if (!existsSync(dir)) throw new Error(`there is no ${dir} to look into`);
  return steady(() =>
    readdirSync(dir, { recursive: true, withFileTypes: true })
      .filter((e) => e.isFile())
      .map((e) => join(e.parentPath, e.name))
      .filter((p) => {
        const b = readFileSync(p);
        return looked.some((t) => b.includes(t));
      }),
  );
}
