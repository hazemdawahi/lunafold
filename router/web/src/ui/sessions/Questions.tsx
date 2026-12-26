import { useId, useState, type ReactNode } from "react";
import { ArrowUp } from "lucide-react";
import type { ElicitationAnswer } from "../../contract.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { answeredOne, questionAnswer, type AskedChoice, type AskedQuestion, type Picked } from "../../state/questions.ts";
import { ActionButton, Input, Tick } from "../kit.tsx";
import { AnswerChoice, AnswerChoices } from "../shared/AnswerChoices.tsx";
import { AnswerButton, AnswerName, Answers } from "../shared/Answers.tsx";
import { PlainText, useDisplay } from "./content.tsx";
import { MessageWithUrls } from "./Urls.tsx";
import { cn } from "@/lib/utils";

// The answers to Claude's own questions (state/questions.ts), inside the panel that asks (ElicitationCard.tsx). One
// question with one answer is one tap on the choice. Several, or one that takes more than one choice, are chosen first
// and sent together. Each can be answered in one's own words, and nothing has to be: Claude goes on by itself then.

/** A field on the panel: its ground is a little deeper, as the box of a command is. */
export const ON_ASK = "border-transparent bg-(--ask-deep) shadow-none dark:bg-(--ask-deep)";

const Said = ({ text }: { text: string | null }): ReactNode => (text === null ? null : <RemoteText text={text} />);

/** A choice that is picked before it is sent, with what goes with it once it is. */
function Choice({ c, name, several, on, onPick }: { c: AskedChoice; name: string; several: boolean; on: boolean; onPick: () => void }) {
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <label data-slot="choice" className={cn("flex min-h-12 min-w-0 cursor-pointer items-start gap-3 rounded-2xl bg-secondary px-4 py-3 text-secondary-foreground press has-[:focus-visible]:ring-[3px] has-[:focus-visible]:ring-ring/60", on && "shadow-[inset_0_0_0_1.5px_var(--primary)]")}>
        <Tick type={several ? "checkbox" : "radio"} name={name} checked={on} onChange={onPick} />
        <span className="min-w-0 [overflow-wrap:anywhere]">
          <span className="block type-row font-semibold">
            <Said text={c.label} />
          </span>
          {c.note ? (
            <span className="block type-quiet text-muted-foreground">
              <Said text={c.note} />
            </span>
          ) : null}
        </span>
      </label>
      {on && c.preview ? <PlainText text={c.preview} /> : null}
    </div>
  );
}

/**
 * A question whose answer is chosen first: its word, the question, its choices, and the field for one's own words. One
 * that comes alone is the title of the panel: its word is for a screen reader then.
 */
function Question({ q, picked, onPicked }: { q: AskedQuestion; picked: Picked; onPicked: (p: Picked) => void }) {
  const show = useDisplay();
  const id = useId();
  const pick = (value: string) => {
    const { choices } = picked;
    onPicked({ ...picked, choices: q.several ? (choices.includes(value) ? choices.filter((c) => c !== value) : [...choices, value]) : [value] });
  };
  return (
    <fieldset data-slot="asked-question" className="m-0 min-w-0 border-0 p-0">
      {q.text || q.header ? (
        <legend className={q.text ? "mb-2 p-0" : "sr-only"}>
          {q.header && q.text ? (
            <span className="block type-label text-muted-foreground">
              <Said text={q.header} />
            </span>
          ) : null}
          <span data-slot="question-text" className="block type-title">
            <MessageWithUrls text={show(q.text ?? q.header ?? "")} />
          </span>
        </legend>
      ) : null}
      <div className="flex flex-col gap-2">
        {q.choices.map((c) => (
          <Choice key={c.value} c={c} name={id} several={q.several} on={picked.choices.includes(c.value)} onPick={() => pick(c.value)} />
        ))}
        <Input className={cn(ON_ASK, "min-h-12 px-4 type-row md:min-h-11")} aria-label="Your own words" placeholder={q.several ? "Add something of your own" : "Or in your own words"} autoComplete="off" value={picked.words} onChange={(e) => onPicked({ ...picked, words: e.currentTarget.value })} />
      </div>
    </fieldset>
  );
}

const NONE: Picked = { choices: [], words: "" };

/** `late` is the answer that is on its way for long: what was tapped says so, and nothing else takes a tap. */
export function Questions({ questions, agent, late, onAnswer }: { questions: readonly AskedQuestion[]; agent: string; late: ElicitationAnswer | null; onAnswer: (a: ElicitationAnswer) => Promise<unknown> }) {
  const [picked, setPicked] = useState<Record<string, Picked | undefined>>({});
  const [first] = questions;
  const now = picked[first!.field] ?? NONE;
  const send = () => onAnswer(questionAnswer(questions, picked));
  const skip = () => onAnswer({ action: "decline" });
  const chosen = late?.action === "accept" ? late.content[first!.field] : undefined;
  const skipped = late !== null && late.action !== "accept";
  // One tap, where the tap says it all: a choice with a drawing is looked at first.
  if (questions.length === 1 && !first!.several && first!.choices.every((c) => c.preview === null)) {
    return (
      <>
        <AnswerChoices>
          {first!.choices.map((c) => (
            <AnswerChoice key={c.value} label={<AnswerName name={c.label} sending={late !== null && c.value === chosen} />} note={<Said text={c.note} />} busy={late !== null && c.value === chosen} disabled={late !== null && c.value !== chosen} onClick={() => onAnswer(questionAnswer(questions, { [first!.field]: { choices: [c.value], words: "" } }))} />
          ))}
        </AnswerChoices>
        <form className="relative" onSubmit={(e) => e.preventDefault()}>
          <Input className={cn(ON_ASK, "min-h-12 pr-14 pl-4 type-row")} aria-label="Your own words" placeholder="Or in your own words" autoComplete="off" readOnly={late !== null} value={now.words} onChange={(e) => setPicked({ [first!.field]: { choices: [], words: e.currentTarget.value } })} />
          {answeredOne(now) ? (
            <ActionButton type="submit" label="Send your words" className="absolute top-1 right-1 grid size-10 place-items-center rounded-full bg-primary text-primary-foreground appear press outline-none hover:bg-(--primary-hover) focus-visible:ring-[3px] focus-visible:ring-ring/60" onClick={send}>
              <ArrowUp aria-hidden="true" className="size-5" strokeWidth={2.2} />
            </ActionButton>
          ) : null}
        </form>
        {late && (skipped || !first!.choices.some((c) => c.value === chosen)) ? (
          <p className="type-label text-muted-foreground">{skipped ? "Skip it, sending" : "Your words, sending"}</p>
        ) : (
          <p className="type-label text-muted-foreground">
            <ActionButton className="relative rounded-sm font-semibold text-foreground underline decoration-current/40 underline-offset-[3px] outline-none after:absolute after:-inset-x-2 after:-inset-y-3.5 hover:decoration-current focus-visible:ring-[3px] focus-visible:ring-ring/60" onClick={skip}>
              Skip it
            </ActionButton>
            , and {agent} decides by itself.
          </p>
        )}
      </>
    );
  }
  return (
    <>
      {questions.map((q) => (
        <Question key={q.field} q={q} picked={picked[q.field] ?? NONE} onPicked={(p) => setPicked((s) => ({ ...s, [q.field]: p }))} />
      ))}
      <Answers>
        {skipped ? null : (
          <AnswerButton look="main" busy={late !== null} disabled={!late && !questions.some((q) => answeredOne(picked[q.field]))} onClick={send}>
            {late ? "Answer, sending" : questions.length === 1 ? "Answer" : "Send the answers"}
          </AnswerButton>
        )}
        {late && !skipped ? null : (
          <AnswerButton busy={skipped} onClick={skip}>
            {skipped ? "Skip, sending" : "Skip"}
          </AnswerButton>
        )}
      </Answers>
      <p className="type-label text-muted-foreground">
        What you leave out, {agent} decides by itself.
      </p>
    </>
  );
}
