// The words and the answers of what asks the owner. The ground that they stand on is in Ask.tsx, which the first screen
// has too: these come with the first card, sheet or page that asks.

import type { ComponentProps, ReactNode } from "react";
import { RemoteText } from "../../render/remoteText.tsx";
import { sendingWords } from "../../state/onWay.ts";
import { ActionButton, type ButtonLook } from "../kit.tsx";
import { cn } from "@/lib/utils";
import { type AnswerLook, answerLook } from "./Ask.tsx";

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

/** The words on an answer. Remote text; `sending`: it takes long to reach the hub. */
export function AnswerName({ name, sending = false }: { name: string; sending?: boolean }) {
  return <RemoteText text={sending ? sendingWords(name) : name} />;
}

/** One answer: a button that runs it once at a time and says why when it fails (kit.tsx ActionButton). */
export function AnswerButton({ look, ...props }: Omit<ComponentProps<typeof ActionButton>, keyof ButtonLook> & { look?: AnswerLook }) {
  return <ActionButton {...answerLook(look)} {...props} />;
}
