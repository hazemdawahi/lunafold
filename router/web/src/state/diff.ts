// A change to a file as rows: what went, what came, and a few lines around them. The agent sends the part of the file it
// replaced, so a row has a number only where that is known: in a new file, or when the agent says where the part begins.

export interface DiffRow {
  kind: "same" | "added" | "removed" | "gap";
  /** Its line in the file: the old one for a line that went, else the new one. */
  line: number | null;
  /** Which line of the text it is, from 0: of the old text for one that went, else of the new one. */
  at: number;
  text: string;
  /** The words of a removed line that its new line no longer has. */
  marks?: Array<[from: number, to: number]>;
  /** For a gap: how many equal lines are left out. */
  hidden?: number;
}

export interface Diff {
  rows: DiffRow[];
  added: number;
  removed: number;
}

/** Equal lines shown before and after a change. */
const AROUND = 3;
/** Above this many pairs of lines the middle is shown as one block that went and one that came. */
const MAX_PAIRS = 400_000;

const linesOf = (text: string): string[] => {
  const lines = text.split("\n");
  if (lines.length > 1 && lines[lines.length - 1] === "") lines.pop();
  return lines;
};

/** The longest common subsequence of two lists, as pairs of places; null when that would take too long. */
function common(a: readonly string[], b: readonly string[]): Array<[number, number]> | null {
  const [n, m] = [a.length, b.length];
  if (n * m > MAX_PAIRS) return null;
  const width = m + 1;
  const len = new Uint32Array((n + 1) * width);
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) len[i * width + j] = a[i] === b[j] ? len[(i + 1) * width + j + 1]! + 1 : Math.max(len[(i + 1) * width + j]!, len[i * width + j + 1]!);
  }
  const pairs: Array<[number, number]> = [];
  for (let i = 0, j = 0; i < n && j < m; ) {
    if (a[i] === b[j]) pairs.push([i++, j++]);
    else if (len[(i + 1) * width + j]! >= len[i * width + j + 1]!) i++;
    else j++;
  }
  return pairs;
}

const WORDS = /[\p{L}\p{N}_$]+|\s+|[^\p{L}\p{N}_$\s]/gu;

/** The words of `was` that `now` has not; empty when most of the line is another. */
export function wordsGone(was: string, now: string): Array<[number, number]> {
  const [a, b] = [was.match(WORDS) ?? [], now.match(WORDS) ?? []];
  const pairs = common(a, b);
  if (!pairs) return [];
  const stays = new Set(pairs.map(([i]) => i));
  const marks: Array<[number, number]> = [];
  let at = 0;
  let gone = 0;
  let solid = 0;
  a.forEach((word, i) => {
    const to = at + word.length;
    const ink = word.trim() ? word.length : 0;
    solid += ink;
    if (!stays.has(i)) {
      gone += ink;
      const last = marks[marks.length - 1];
      if (last && last[1] === at) last[1] = to;
      else marks.push([at, to]);
    }
    at = to;
  });
  return gone > 0 && gone <= solid * 0.7 ? marks : [];
}

export function diffOf(oldText: string | null, newText: string, line: number | null = null): Diff {
  const was = oldText === null || oldText === "" ? [] : linesOf(oldText);
  const now = newText === "" ? [] : linesOf(newText);
  const first = oldText === null ? 1 : line;
  const numbered = (i: number) => (first === null ? null : first + i);
  let head = 0;
  while (head < was.length && head < now.length && was[head] === now[head]) head++;
  let tail = 0;
  while (tail < was.length - head && tail < now.length - head && was[was.length - 1 - tail] === now[now.length - 1 - tail]) tail++;
  const pairs = common(was.slice(head, was.length - tail), now.slice(head, now.length - tail)) ?? [];
  const same = [
    ...Array.from({ length: head }, (_, i): [number, number] => [i, i]),
    ...pairs.map(([i, j]): [number, number] => [i + head, j + head]),
    ...Array.from({ length: tail }, (_, i): [number, number] => [was.length - tail + i, now.length - tail + i]),
  ];

  const all: DiffRow[] = [];
  let [i, j] = [0, 0];
  let [added, removed] = [0, 0];
  for (const [si, sj] of [...same, [was.length, now.length] as [number, number]]) {
    const gone = was.slice(i, si);
    const come = now.slice(j, sj);
    gone.forEach((text, k) => {
      // Lines that went are set against the lines that came in their place, one by one.
      const marks = k < come.length ? wordsGone(text, come[k]!) : [];
      all.push({ kind: "removed", line: numbered(i + k), at: i + k, text, ...(marks.length > 0 ? { marks } : {}) });
    });
    come.forEach((text, k) => all.push({ kind: "added", line: numbered(j + k), at: j + k, text }));
    removed += gone.length;
    added += come.length;
    if (si < was.length) all.push({ kind: "same", line: numbered(sj), at: sj, text: now[sj]! });
    [i, j] = [si + 1, sj + 1];
  }

  const near = new Uint8Array(all.length);
  all.forEach((row, at) => {
    if (row.kind !== "same") near.fill(1, Math.max(0, at - AROUND), at + AROUND + 1);
  });
  const rows: DiffRow[] = [];
  for (let at = 0; at < all.length; at++) {
    if (near[at]) {
      rows.push(all[at]!);
      continue;
    }
    let to = at;
    while (to < all.length && !near[to]) to++;
    // One equal line left out would take the place of itself.
    if (to - at === 1) rows.push(all[at]!);
    else rows.push({ kind: "gap", line: null, at: all[at]!.at, text: "", hidden: to - at });
    at = to - 1;
  }
  return { rows, added, removed };
}
