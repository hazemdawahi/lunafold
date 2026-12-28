// What typed letters find in a name. In a file of its own: the page without sessions of our own finds only projects.

/**
 * How well a row fits what was typed: every word of it is in the row's name or its project's, best at the start of the
 * name, then of a word. 0 hides the row. A row's `value` is its id, a space and its name: the id is no name.
 */
export function fits(value: string, typed: string, keywords: readonly string[] = []): number {
  const name = value.slice(value.indexOf(" ") + 1).toLowerCase();
  const around = keywords.join(" ").toLowerCase();
  let worst = 1;
  for (const word of typed.toLowerCase().split(/\s+/).filter(Boolean)) {
    const at = name.indexOf(word);
    const score = at === 0 ? 1 : at > 0 ? (/[\s/._-]/.test(name[at - 1]!) ? 0.8 : 0.5) : around.includes(word) ? 0.2 : 0;
    if (score === 0) return 0;
    worst = Math.min(worst, score);
  }
  return worst;
}
