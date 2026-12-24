import { useEffect } from "react";
import { part } from "../shell/part.tsx";

// The questions of Machines and Settings (QuestionDialog.tsx) are a download of their own, as the kit's dialogs are: a
// screen shows without them, and has them before anybody can ask.

const load = () => import("./QuestionDialog.tsx");
export const Question = part(load, (m) => m.Question, () => null);
export const UnlockQuestion = part(load, (m) => m.UnlockQuestion, () => null);

/** For a screen that can ask something. */
export function useQuestions(): void {
  useEffect(() => void Question.preload(), []);
}
