import { app } from "./app.ts";

// The page has two sides (contracts/DECISIONS.md D-1060), and a few sentences are not the same on both: the first screen
// has another name, and without sessions of our own no sentence is about one. This is where they ask.

/** Whether the page has sessions of our own, asked when a sentence is made. */
export const withSessions = (): boolean => app.get().ourSessions;

/** Where a question waits for the owner, in a sentence: "It waits for your answer on My workspace." */
export const onFirstScreen = (): string => (withSessions() ? "on Home" : "on My workspace");
