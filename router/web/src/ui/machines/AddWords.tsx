import { D, type ServerAdd } from "../../contract.ts";
import { stepUpFresh } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { letIn, takeAway, turnAway } from "../../state/adds.ts";
import type { Machine } from "../../state/machines.ts";
import { CommandLine } from "../more/CopyLine.tsx";
import { answerLook } from "../shared/Ask.tsx";
import { AnswerButton } from "../shared/Answers.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { addCommand } from "./connects.ts";
import { cn } from "@/lib/utils";

// A new server that needs the owner (contracts/auth.md §3.1): the question with its word, and an add that stopped. Home
// and the sheet "Connect a machine" show the same words and the same answers.

/** What a server that asks has to show: the owner compares it with the last line of its console, letter by letter. */
export function AddTitle({ add }: { add: ServerAdd }) {
  if (add.state !== "asks")
    return (
      <>
        Adding <RemoteText text={add.name} /> stopped.
      </>
    );
  return (
    <>
      Does your server&apos;s console end with the word{" "}
      <span data-slot="add-word" className="mt-2 block font-mono text-[44px] leading-[1.15] font-semibold tracking-[0.12em]">
        <RemoteText text={add.word} />
        <span className="font-sans type-big tracking-normal text-muted-foreground">?</span>
      </span>
    </>
  );
}

export function AddMore({ add, machines, className }: { add: ServerAdd; machines: readonly Machine[]; className?: string }) {
  if (add.state === "asks")
    return (
      <div className={cn("type-quiet text-muted-foreground [overflow-wrap:anywhere]", className)}>
        <p>
          The server calls itself <RemoteText text={add.name} />.
        </p>
        <p>No word there? Tap No.{stepUpFresh(D.stepUpMaxAgeMs) ? null : ` Yes asks for ${unlockName()}.`}</p>
      </div>
    );
  if (add.via === "line") return <p className={cn("type-quiet", className)}>Try again with a new line.</p>;
  const by = machines.find((m) => m.id === add.by)?.name;
  return (
    <div className={cn("flex flex-col gap-3", className)}>
      <p className="type-quiet [overflow-wrap:anywhere]">Try again: run this once more. It goes on where it stopped.</p>
      <CommandLine
        label="Try again: command"
        where={
          by ? (
            <>
              On <RemoteText text={by} />
            </>
          ) : (
            "On one of your computers"
          )
        }
        text={addCommand(add.address)}
      />
    </div>
  );
}

/** The answers to it. `gone` hears whether the hub took a No, or let the card of a stopped add go. */
export function AddAnswers({ add, gone }: { add: ServerAdd; gone: (done: Promise<boolean>) => unknown }) {
  if (add.state !== "asks") return <AnswerButton onClick={() => gone(takeAway(add))}>Close</AnswerButton>;
  const look = answerLook("main");
  return (
    <>
      {/* The words over the answers name the unlock: the button needs no key of its own. */}
      <UnlockButton {...look} className={cn(look.className, "[&>svg]:hidden")} reason="Let a new server in" run={() => letIn(add)}>
        Yes
      </UnlockButton>
      <AnswerButton onClick={() => gone(turnAway(add))}>No</AnswerButton>
    </>
  );
}
