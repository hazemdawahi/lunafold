// Reads a code from the rows of a terminal, as a phone's camera does (ISO/IEC 18004: a text in bytes, in the sizes that a
// link of setup needs). It corrects nothing: a code that is not whole gives another text.
import { encode } from "uqr";

/** The data bytes of each block, by version and level. */
const BLOCKS: Record<string, number[]> = {
  "5L": [108],
  "5M": [43, 43],
  "6L": [68, 68],
  "6M": [27, 27, 27, 27],
  "7L": [78, 78],
  "7M": [31, 31, 31, 31],
  "8L": [97, 97],
  "8M": [38, 38, 39, 39],
};
/** Whether the mask of this number turns the module in column x of row y around. */
const MASKS: ((x: number, y: number) => boolean)[] = [
  (x, y) => (x + y) % 2 === 0,
  (_, y) => y % 2 === 0,
  (x) => x % 3 === 0,
  (x, y) => (x + y) % 3 === 0,
  (x, y) => (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0,
  (x, y) => ((x * y) % 2) + ((x * y) % 3) === 0,
  (x, y) => (((x * y) % 2) + ((x * y) % 3)) % 2 === 0,
  (x, y) => (((x + y) % 2) + ((x * y) % 3)) % 2 === 0,
];

/** One row of a code: half blocks that draw its white parts. */
export const isCode = (row: string): boolean => /^ *[█▀▄][█▀▄ ]{20,}$/.test(row);

/** The text of the code that stands in these rows with a white edge of two; null when there is none. */
export function scan(rows: string[]): string | null {
  const drawn = rows.filter(isCode).map((row) => row.trim());
  const size = (drawn[0]?.length ?? 0) - 4;
  const version = (size - 17) / 4;
  const black = (x: number, y: number) => !((y + 2) % 2 === 0 ? "█▀" : "█▄").includes(drawn[(y + 2) >> 1]?.[x + 2] ?? "█");
  const number = (bits: boolean[]) => bits.reduce((n, bit) => n * 2 + Number(bit), 0);
  const format = number([0, 1, 2, 3, 4].map((x) => black(x, 8))) ^ 0b10101;
  const blocks = BLOCKS[`${version}${["M", "L"][format >> 3]}`];
  const masked = MASKS[format & 7];
  if (blocks === undefined || masked === undefined) return null;

  // Up and down in columns of two from the right, around everything that is no data (its type is not 0).
  const { types } = encode("", { minVersion: version, maxVersion: version, border: 0 });
  const bits: boolean[] = [];
  for (let right = size - 1, up = true; right > 0; right -= 2, up = !up) {
    if (right === 6) right = 5;
    for (let n = 0; n < size; n++) {
      const y = up ? size - 1 - n : n;
      for (const x of [right, right - 1]) if (types[y]?.[x] === 0) bits.push(black(x, y) !== masked(x, y));
    }
  }
  // The blocks give a byte each in turn, as long as they have one.
  const data: boolean[][][] = blocks.map(() => []);
  let at = 0;
  for (let n = 0; n < Math.max(...blocks); n++) {
    for (const [b, length] of blocks.entries()) if (n < length) data[b]?.push(bits.slice(at, (at += 8)));
  }
  // Four bits say "bytes", eight say how many.
  const text = data.flat(2);
  if (number(text.slice(0, 4)) !== 4) return null;
  return Buffer.from(Array.from({ length: number(text.slice(4, 12)) }, (_, i) => number(text.slice(12 + 8 * i, 20 + 8 * i)))).toString();
}
