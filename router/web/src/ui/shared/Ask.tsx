import type { ComponentProps } from "react";
import { buttonClass, type ButtonLook } from "../kit.tsx";
import { cn } from "@/lib/utils";

// What asks the owner looks the same wherever it stands: on Home, on the page of all that needs him, in a session. Who
// asks and where in a quiet line, what in big words, then the answers as pills. The one that lets something happen is
// violet; answers that are equal look equal.
//
//   <section className={cn(ASK, "rounded-[26px] p-5")}>
//     <AskWords quiet="Claude asks in demo" title="Should the button be blue or orange?" />
//     <Answers>
//       <AnswerButton onClick={…}>Blue</AnswerButton>
//       <UnlockButton {...answerLook("main")} reason="…" run={…}>Allow</UnlockButton>
//     </Answers>
//   </section>

/** The ground of it. What stands on it takes its colours from here: the box of a command, a quiet pill, a second line. */
export const ASK = cn(
  "bg-(--ask) text-foreground [--accent:var(--ask-line)] [--border:transparent] [--brand-text:var(--foreground)] [--card:var(--ask)] [--input:var(--ask-line)] [--muted:var(--ask-deep)]",
  "[--muted-foreground:color-mix(in_srgb,var(--foreground)_80%,transparent)] [--destructive:#951b31] dark:[--destructive:#ffabb8]",
);

/** "main" lets it happen, "danger" cannot be taken back, "soft" is every other answer. */
export type AnswerLook = "main" | "soft" | "danger";

/** The look of an answer, for a button of the kit, for UnlockButton, or with buttonClass() for a link. A long one takes a second line. */
export function answerLook(look: AnswerLook = "soft"): ButtonLook {
  return { variant: look === "main" ? "default" : look === "danger" ? "danger" : "secondary", className: "max-w-full text-balance whitespace-normal" };
}

/** An answer that needs another screen: a link in the look of the others. */
export function AnswerLink({ look, className, ...props }: ComponentProps<"a"> & { look?: AnswerLook }) {
  return <a className={cn(buttonClass(answerLook(look)), className)} {...props} />;
}
