import { Fragment, type ReactNode } from "react";
import { RemoteText } from "../../render/remoteText.tsx";
import { allowValuesCommand, YES_COMMAND } from "../../state/listCommands.ts";
import { CopyButton } from "./CopyButton.tsx";
import { cn } from "@/lib/utils";

const BOX = "min-w-0 rounded-2xl border bg-(--bar) pl-4";
const COPY = "m-1 rounded-[13px] text-brand-text hover:text-brand-text";

/**
 * Something to send elsewhere: an address, a password, a link. The word "Copy" stands in its box, and one tap on the text
 * selects all of it. `label` is its name for a screen reader, `what` for the line that says it was not copied. With `title`
 * a small word stands over it. What somebody may type is there whole, in lines of about the same length. A link with a
 * code in it is only copied: `cut` shows as much of it as one line has room for, and it is copied and selected whole.
 */
export function CopyLine({ label, title, what, text, cut = false, className }: { label: string; title?: string; what: string; text: string; cut?: boolean; className?: string }) {
  return (
    <div data-slot="copy-line" className={cn(BOX, "flex items-center", className)}>
      <div className="min-w-0 flex-1 py-2.5">
        {title ? <div className="type-label text-muted-foreground">{title}</div> : null}
        <div role="group" aria-label={label} data-slot="secret" className={cn("type-code select-all", cut ? "truncate" : "text-balance [overflow-wrap:anywhere]", !title && "py-1")}>
          <RemoteText text={text} />
        </div>
      </div>
      <CopyButton text={text} what={what} variant="ghost" className={cn(COPY, "h-auto self-stretch")} />
    </div>
  );
}

/**
 * A line to type on another machine, read off this screen: `where` says on which one, beside the word "Copy", and the line
 * has the whole width of its box. It breaks between two words, and inside a word only when that word alone is longer than
 * the box: an address is not cut at its hyphen while it has room, so whoever types it reads a new line as a space. To a
 * screen reader and to a selection the text is the same as in one piece. A page can have three of them, so each button
 * says the command that it copies.
 */
export function CommandLine({ label, where, text, className }: { label: string; where: ReactNode; text: string; className?: string }) {
  return (
    <div data-slot="copy-line" className={cn(BOX, "pb-3", className)}>
      <div className="flex items-center justify-between gap-2">
        <span className="mt-1 min-w-0 type-label text-muted-foreground">{where}</span>
        <CopyButton text={text} what={text} variant="ghost" className={cn(COPY, "mb-0 h-11")} />
      </div>
      <div role="group" aria-label={label} data-slot="secret" className="type-code pr-4 [overflow-wrap:anywhere] select-all">
        {text.split(" ").map((word, i) => (
          <Fragment key={i}>
            {i > 0 ? " " : null}
            <span className="inline-block max-w-full align-top">
              <RemoteText text={word} />
            </span>
          </Fragment>
        ))}
      </div>
    </div>
  );
}

// What stands in place of an answer with a list of machines (contracts/auth.md §13): the command that a computer takes. They are here
// and in no file of their own, since each small download more costs a line in the list that every page starts with.

/** A computer that asks to join (contracts/trust.md §15): both computers show a number, and the yes is given there, never here. */
export function JoinAsks({ className }: { className?: string }) {
  return (
    <div className={cn("flex min-w-0 flex-col gap-3", className)}>
      <p className="type-quiet text-pretty">Open Lunafold's icon on one of your computers and say yes there, or type this command.</p>
      <CommandLine label="Say yes: command" where="On one of your computers" text={YES_COMMAND} />
    </div>
  );
}

/** A project's values for a server. */
export function AllowValues({ server, root }: { server: { id: string; name: string }; root: string }) {
  return <CommandLine label="Give the values: command" where="On one of your computers" text={allowValuesCommand(server, root)} />;
}
