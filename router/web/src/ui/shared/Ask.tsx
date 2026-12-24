import type { ComponentProps, ReactNode } from "react";
import { ActionButton, buttonClass, type ButtonLook } from "../kit.tsx";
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
  "[--muted-foreground:color-mix(in_srgb,var(--foreground)_80%,transparent)] [--destructive:#a32138] dark:[--destructive:#ff9fae]",
);

/** Who asks, in two lines at most, and under it what. The title takes the focus when the card before it has gone with it. */
export function AskWords({ quiet, title, id, className, children }: { quiet?: ReactNode; title: ReactNode; id?: string; className?: string; /** The box of a command, a second line. */ children?: ReactNode }) {
  return (
    <div data-slot="ask-words" className={cn("min-w-0", className)}>
      {/* It is cut after two lines, with room around it for the ring of the link in it. */}
      {quiet ? <p className="-m-[3px] line-clamp-2 p-[3px] type-quiet text-muted-foreground [overflow-wrap:anywhere]">{quiet}</p> : null}
      <h3 id={id} tabIndex={-1} className="mt-[3px] type-big font-semibold tracking-[-0.008em] text-balance outline-none [overflow-wrap:anywhere]">
        {title}
      </h3>
      {children}
    </div>
  );
}

/** The answers in one row: two share the width of a phone, three are as wide as their words, and a long one has a row of its own. */
export function Answers({ className, ...props }: ComponentProps<"div">) {
  return (
    <div
      data-slot="answers"
      className={cn(
        // A button that stays while others come beside it has its new width at once.
        "flex max-w-full flex-wrap gap-2.5 *:min-w-fit *:[transition-property:scale,background-color,box-shadow,opacity] *:flex-[1_1_40%] has-[>:nth-child(3)]:*:flex-auto has-[>:nth-child(3)]:*:px-3",
        "@2xl/page:gap-2 @2xl/page:*:flex-none @2xl/page:*:min-w-[92px] @2xl/page:has-[>:nth-child(3)]:*:flex-none @2xl/page:has-[>:nth-child(3)]:*:px-4",
        className,
      )}
      {...props}
    />
  );
}

/** "main" lets it happen, "danger" cannot be taken back, "soft" is every other answer. */
export type AnswerLook = "main" | "soft" | "danger";

/** The look of an answer, for a button of the kit, for UnlockButton, or with buttonClass() for a link. A long one takes a second line. */
export function answerLook(look: AnswerLook = "soft"): ButtonLook {
  return { variant: look === "main" ? "default" : look === "danger" ? "danger" : "secondary", className: "max-w-full text-balance whitespace-normal" };
}

/** One answer: a button that runs it once at a time and says why when it fails (kit.tsx ActionButton). */
export function AnswerButton({ look, ...props }: Omit<ComponentProps<typeof ActionButton>, keyof ButtonLook> & { look?: AnswerLook }) {
  return <ActionButton {...answerLook(look)} {...props} />;
}

/** An answer that needs another screen: a link in the look of the others. */
export function AnswerLink({ look, className, ...props }: ComponentProps<"a"> & { look?: AnswerLook }) {
  return <a className={cn(buttonClass(answerLook(look)), className)} {...props} />;
}

/** The choices of a question where each says what it means: under each other on a phone, beside each other where there is room, four two by two. */
export function AnswerChoices({ className, ...props }: ComponentProps<"div">) {
  return <div data-slot="answers" className={cn("grid gap-2.5 @2xl/page:grid-cols-[repeat(auto-fit,minmax(12.5rem,1fr))] @2xl/page:has-[>:nth-child(4)]:grid-cols-2", className)} {...props} />;
}

/** One such choice: its name, and under it what it means. All of it is the button. */
export function AnswerChoice({ label, note, onClick }: { label: ReactNode; note?: ReactNode; onClick: ComponentProps<typeof ActionButton>["onClick"] }) {
  return (
    <ActionButton
      onClick={onClick}
      className="flex min-h-12 min-w-0 flex-col items-start gap-0.5 rounded-2xl bg-secondary px-4 py-3 text-left text-secondary-foreground outline-none press hover:bg-[color-mix(in_oklab,var(--foreground)_9%,var(--secondary))] focus-visible:ring-[3px] focus-visible:ring-ring/60"
    >
      <span className="type-row font-semibold [overflow-wrap:anywhere]">{label}</span>
      {note ? <span className="type-quiet text-muted-foreground [overflow-wrap:anywhere]">{note}</span> : null}
    </ActionButton>
  );
}
