import type { ComputerWait, ValuesComputer } from "../../../../../contracts/ts/src/values.ts";

// What a computer's page says of the values on it (contracts/values.md §10.6): projects, never a file or a name of a value.

/** `3 wait`, `1 waits`. */
const wait = (n: number, more: string) => `${n.toLocaleString()} ${n === 1 ? "waits" : "wait"} ${more}`;
const projects = (n: number) => `${n.toLocaleString()} ${n === 1 ? "project" : "projects"}`;

export const hereWords = ({ here, projects: all }: ValuesComputer): string => `${here.toLocaleString()} of ${projects(all)} ${all === 1 ? "has its" : "have their"} values`;
export const elsewhereWords = (n: number): string => `${projects(n)} ${n === 1 ? "has" : "have"} values on your other computers.`;
export const openWords = (n: number, unlock: string): string => `${n.toLocaleString()} can come with ${unlock}`;

/** The name of a computer, null for one that the page does not know; the hub may name one that was removed. */
export type NameOf = (deviceId: string) => string | null;
const nameIn = (w: ComputerWait, nameOf: NameOf): string | null => nameOf(w.by) ?? w.name ?? null;

/** The projects that another computer, or the owner's key, can still bring: no yes brings what `later` and `left` name. */
export const toCome = (c: ValuesComputer): number =>
  Math.max(c.openable ?? 0, c.waits.reduce((n, w) => n + (w.why === "coming" || w.why === "off" || w.why === "old" ? w.projects : 0), 0));

/** What is there and what waits, a line for each reason. */
export function countLines(c: ValuesComputer, nameOf: NameOf): string[] {
  const coming = c.waits.reduce((n, w) => n + (w.why === "coming" ? w.projects : 0), 0);
  const first = coming > 0 ? `${hereWords(c)}. ${coming.toLocaleString()} ${coming === 1 ? "is" : "are"} on the way.` : hereWords(c);
  return [
    first,
    ...c.waits.flatMap((w) => {
      const name = nameIn(w, nameOf);
      const n = w.projects.toLocaleString();
      if (w.why === "off") return [wait(w.projects, `for ${name ?? "the computer that has them"} to be on`)];
      if (w.why === "old") return [wait(w.projects, `for ${name ?? "the computer that has them"} to update`)];
      if (w.why === "later") return [`${n} ${w.projects === 1 ? "has a newer value" : "have newer values"} on ${name ?? "another computer"}`];
      if (w.why === "left") return [`${n} ${w.projects === 1 ? "has a file that stays" : "have files that stay"} on ${name ?? "another computer"}`];
      return w.why === "gone" ? [`Only ${name ?? "a computer that is gone"} had the values of ${projects(w.projects)}.`] : [];
    }),
  ];
}

/** After a passkey that did not open the owner's key here: what brings the values all the same. */
export function cannotOpenWords(c: ValuesComputer, nameOf: NameOf): string {
  const from = c.waits.find((w) => w.why === "off" || w.why === "coming");
  return `This passkey can't open them here.${from ? ` They come when ${nameIn(from, nameOf) ?? "the computer that has them"} is on.` : ""}`;
}

/** A name that a shell reads as one plain word is a name to type. Of any other the id says which computer it is. */
export const allowCommand = (name: string, deviceId: string): string => `lunafold values allow ${/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name) ? name : deviceId}`;
export const BRING_COMMAND = "lunafold values bring";
export const APART_WORDS = {
  managed: "Managed by a company, so values stay away. To bring them, run there:",
  shared: "Another person has admin rights here, so values stay away. To bring them, run there:",
} as const;
