// The moon of a run: it grows with every step, and only the last line can make it full.
const PHASES = ["○", "◔", "◑", "◕", "●"] as const;

/** The phase of step `n` of `of`: the first one shows some light, the last one is not full yet. */
export const phase = (n: number, of: number): string => PHASES[of <= 3 ? n : Math.max(1, Math.round((3 * n) / of))] ?? PHASES[3];

/** The row of the last line: the new moon, the phase of every step, and the full moon, or the one before it. */
export const moons = (steps: number, full: boolean): string =>
  [PHASES[0], ...Array.from({ length: steps }, (_, i) => phase(i + 1, steps)), PHASES[full ? 4 : 3]].join(" ");
