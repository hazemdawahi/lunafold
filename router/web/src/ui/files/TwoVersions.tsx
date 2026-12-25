import type { ReactNode } from "react";
import type { Entry } from "../../contract.ts";
import { inSentence } from "../../files/fileWords.ts";
import { isEditable } from "../../files/fileTypes.ts";
import { baseName } from "../../files/paths.ts";
import { keepThis, useOther } from "../../files/twoVersions.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useFocusKept } from "../focus.ts";
import { useSettled } from "../hooks.ts";
import { PLAIN_BUTTON } from "../projects/look.ts";
import { ASK } from "../shared/Ask.tsx";
import { AnswerButton, Answers, AskWords } from "../shared/Answers.tsx";
import { Whose, writer, writtenAt } from "../shared/Whose.tsx";
import "../../look.css";
import { cn } from "@/lib/utils";

/** What stands under the question: the file as it is, a copy (by its path), or what differs between the two. */
export type Seen = "file" | "both" | { copy: string };

/** The copy that is asked about now: the one that shows, else the first. */
export const copyOf = (copies: readonly Entry[], seen: Seen): Entry | null => copies.find((c) => typeof seen === "object" && c.path === seen.copy) ?? copies[0] ?? null;

/**
 * What else can stand under the question: the other version, or what differs between the two. Each says where it leads,
 * and not where one is: that is in the words above.
 */
function Look({ entry, copy, seen, onSee }: { entry: Entry; copy: Entry; seen: Seen; onSee: (seen: Seen) => void }) {
  // The one that is pressed gives its place to another.
  const kept = useFocusKept<HTMLDivElement>((part) => part.querySelector("button"));
  const to = (what: Seen, words: ReactNode) => (
    <button type="button" onClick={() => onSee(what)} className={cn(PLAIN_BUTTON, "max-w-full text-left underline decoration-current/40 underline-offset-4 [overflow-wrap:anywhere] after:inset-x-0")}>
      {words}
    </button>
  );
  const at = (e: Entry, other: Entry) => (
    <>
      Look at <Whose of={e} other={other} />
    </>
  );
  return (
    <div ref={kept} className="mt-1.5 -ml-3 flex flex-wrap gap-x-1 gap-y-2">
      {seen === "file" ? null : to("file", at(entry, copy))}
      {typeof seen === "object" ? null : to({ copy: copy.path }, at(copy, entry))}
      {seen !== "both" && isEditable(entry) && isEditable(copy) ? to("both", "Compare the two") : null}
    </div>
  );
}

/**
 * Two machines changed the file at once: the panel that asks the owner which one stays (files-api.md §8.7), over the
 * file itself. It is the same question as the card on Home, and here he can look at both and at what differs. Each is
 * called by the machine it is from. Either answer is done at once and can be undone from the toast. `copies` are the
 * versions kept beside the file; with more than one they are asked about one after the other. The file itself may be gone
 * (`entry` null): then its one version can take its name again.
 */
export function TwoVersions({
  ns,
  entry,
  copies,
  seen,
  now,
  onSee,
  onSettled,
}: {
  ns: string;
  entry: Entry | null;
  copies: readonly Entry[];
  seen: Seen;
  now: number;
  onSee: (seen: Seen) => void;
  onSettled: () => void;
}) {
  const copy = copyOf(copies, seen);
  // The question about the next version stands at the same place: it takes no tap that was meant for the one before.
  const settled = useSettled(copy?.path);
  const kept = useFocusKept<HTMLElement>((part) => part.querySelector("h3"));
  if (!copy) return null;
  const name = baseName(copy.conflictOf?.path ?? copy.path);
  const settle = (how: typeof keepThis) => async () => {
    await how(ns, copy);
    onSettled();
  };
  const from = (e: Entry) => (
    <>
      <RemoteText text={writer(e)} />, {inSentence(writtenAt(e), now)}
    </>
  );
  // What shows, and the other one.
  const [here, there] = entry && typeof seen === "object" ? [copy, entry] : [entry, copy];
  return (
    <section ref={kept} data-slot="two-versions" aria-label="Two versions of this file" className={cn(ASK, "flex flex-col gap-4 rounded-(--radius-panel) p-5 @2xl/page:pl-7")}>
      <AskWords
        title={
          entry ? (
            copies.length > 1 ? (
              `${copies.length + 1} versions of this file were written at once`
            ) : (
              "Two machines changed this file at once"
            )
          ) : (
            <>
              <RemoteText text={name} /> is gone, and this version of it is left
            </>
          )
        }
      >
        <p role="status" className="mt-1.5 type-quiet text-pretty text-muted-foreground [overflow-wrap:anywhere]">
          {!here ? (
            <>It is from {from(copy)}.</>
          ) : seen === "both" ? (
            <>
              You see what differs between the one from {from(here)}, and the one from {from(there)}.
            </>
          ) : (
            <>
              You see the one from {from(here)}. The one from {from(there)}, is kept too.
            </>
          )}
        </p>
        {entry ? <Look entry={entry} copy={copy} seen={seen} onSee={onSee} /> : null}
      </AskWords>
      <Answers key={copy.path} className={cn(!settled && "pointer-events-none")}>
        {entry ? (
          <>
            <AnswerButton onClick={settle(keepThis)}>
              <span>
                Keep <Whose of={entry} other={copy} />
              </span>
            </AnswerButton>
            <AnswerButton onClick={settle(useOther)}>
              <span>
                Keep <Whose of={copy} other={entry} />
              </span>
            </AnswerButton>
          </>
        ) : (
          <AnswerButton onClick={settle(useOther)}>
            <span>
              Make it <RemoteText text={name} /> again
            </span>
          </AnswerButton>
        )}
      </Answers>
    </section>
  );
}
