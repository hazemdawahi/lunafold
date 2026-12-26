import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { MessageCircleQuestion } from "lucide-react";
import type { ElicitationAnswer, ElicitationRequestedData, ElicitationResolvedData } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { agentName } from "../../state/agents.ts";
import { answerHere, answerQuestion, useGiven } from "../../state/answers.ts";
import { questionWords } from "../../state/chatWords.ts";
import { buildContent, initialValues, parseSchema, typedIn, type FieldValue, type FormField, type FormValues, type ParsedForm } from "../../state/elicitation.ts";
import { lateAnswer, useOnWay } from "../../state/onWay.ts";
import { questionsOf, type AskedQuestion } from "../../state/questions.ts";
import { nextAsk, useFocusKept } from "../focus.ts";
import { quickQuestion } from "../home/quick.ts";
import { useSettled } from "../hooks.ts";
import { Checkbox, Field, Input, Notice, Select } from "../kit.tsx";
import { ASK } from "../shared/Ask.tsx";
import { AnswerButton, AnswerName, Answers, AskWords } from "../shared/Answers.tsx";
import { useDisplay } from "./content.tsx";
import { useHere } from "./context.ts";
import { ON_ASK, Questions } from "./Questions.tsx";
import { MessageWithUrls } from "./Urls.tsx";
import { cn } from "@/lib/utils";

export { MessageWithUrls } from "./Urls.tsx";

// Form elicitation (stream.md §10): a question of the agent's with a form made from its schema. It is the permission
// card's sibling in the conversation: the same panel, the same place for its answers. Claude's own questions have their
// choices with what each one means (Questions.tsx), and another question that a few buttons answer whole has them as
// buttons, as on Home. URLs in the message are text with the host highlighted, never links (auth.md §9).

/** What a field is called: the agent's title, and the word "required" where an answer is needed. */
function FieldName({ f }: { f: FormField }) {
  return (
    <span>
      <RemoteText text={f.title} />
      {f.required ? <span className="font-normal text-muted-foreground"> (required)</span> : null}
    </span>
  );
}

/** A problem with a field's value: read out when it appears, and the text that describes the field from then on. */
function Problem({ children }: { children: ReactNode }) {
  return <span role="alert">{children}</span>;
}

/** Several ticked options under one name. The group, not each box, carries the hint or the problem. */
function OptionGroup({ f, list, error, onChange }: { f: FormField; list: string[]; error?: string; onChange(v: FieldValue): void }) {
  const noteId = useId();
  const note = error ? <Problem>{error}</Problem> : f.description ? <RemoteText text={f.description} /> : null;
  return (
    <fieldset data-slot="field" aria-describedby={note ? noteId : undefined} className="min-w-0">
      <legend className="type-quiet font-medium">
        <FieldName f={f} />
      </legend>
      <div className="mt-0.5 flex flex-col">
        {f.options.map((o) => (
          <Checkbox key={o.value} checked={list.includes(o.value)} onChange={(e) => onChange(e.currentTarget.checked ? [...list, o.value] : list.filter((x) => x !== o.value))}>
            <RemoteText text={o.label} />
          </Checkbox>
        ))}
      </div>
      {note ? (
        <p id={noteId} data-slot={error ? "field-error" : "field-hint"} className={cn("mt-1 type-quiet", error ? "text-destructive" : "text-muted-foreground")}>
          {note}
        </p>
      ) : null}
    </fieldset>
  );
}

function FormRow({ f, value, error, onChange }: { f: FormField; value: FieldValue; error?: string; onChange(v: FieldValue): void }) {
  const hint = f.description ? <RemoteText text={f.description} /> : undefined;
  const problem = error ? <Problem>{error}</Problem> : undefined;
  const required = f.required || undefined;
  switch (f.kind) {
    case "boolean":
      return (
        <Checkbox checked={value === true} onChange={(e) => onChange(e.currentTarget.checked)}>
          <RemoteText text={f.title} />
          {f.description ? (
            <span className="block type-quiet text-muted-foreground">
              <RemoteText text={f.description} />
            </span>
          ) : null}
        </Checkbox>
      );
    case "select":
      return (
        <Field label={<FieldName f={f} />} hint={hint} error={problem}>
          <Select className={ON_ASK} value={typeof value === "string" ? value : ""} aria-required={required} onChange={(e) => onChange(e.currentTarget.value)}>
            <option value="">Choose…</option>
            {f.options.map((o) => (
              <option key={o.value} value={o.value}>
                {escapeRemote(o.label)}
              </option>
            ))}
          </Select>
        </Field>
      );
    case "multiselect":
      return <OptionGroup f={f} list={Array.isArray(value) ? value : []} error={error} onChange={onChange} />;
    default: {
      const numeric = f.kind === "integer" || f.kind === "number";
      const type = f.secret ? "password" : numeric ? "text" : f.format === "email" ? "email" : f.format === "date" ? "date" : "text";
      return (
        <Field label={<FieldName f={f} />} hint={hint} error={problem}>
          <Input
            type={type}
            className={ON_ASK}
            inputMode={numeric ? (f.kind === "integer" ? "numeric" : "decimal") : undefined}
            value={typeof value === "string" ? value : ""}
            aria-required={required}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => onChange(e.currentTarget.value)}
          />
        </Field>
      );
    }
  }
}

/** What was answered, by the labels of the form. Nothing of a form that asked for something secret. */
function answered(form: ParsedForm, resolved: ElicitationResolvedData): string[] {
  const content = resolved.response.action === "accept" ? (resolved.response.content ?? {}) : {};
  if (form.asksForSecret) return [];
  return form.fields.flatMap((f) => {
    const v = content[f.name];
    const label = (x: unknown) => f.options.find((o) => o.value === x)?.label ?? String(x);
    if (typeof v === "boolean") return v ? [f.title] : [];
    if (Array.isArray(v)) return v.map(label);
    return typeof v === "string" || typeof v === "number" ? [label(v)] : [];
  });
}

function Values({ list }: { list: readonly string[] }) {
  return list.length === 0 ? null : (
    <>
      {": "}
      <b>
        <RemoteText text={list.join(", ")} />
      </b>
    </>
  );
}

/** Several questions of Claude's, each with its answer. */
function AnsweredEach({ questions, resolved }: { questions: readonly AskedQuestion[]; resolved: ElicitationResolvedData }) {
  const show = useDisplay();
  const content = resolved.response.action === "accept" ? (resolved.response.content ?? {}) : {};
  return questions.map((q) => {
    const picked = [content[q.field]].flat().filter((v): v is string => typeof v === "string");
    const own = content[q.own];
    const list = [...picked.map((v) => q.choices.find((c) => c.value === v)?.label ?? v), ...(typeof own === "string" ? [own] : [])];
    return (
      <p key={q.field}>
        <RemoteText text={show(q.header ?? q.text ?? "")} />
        {list.length > 0 ? <Values list={list} /> : ": no answer"}
      </p>
    );
  });
}

function History({ requested, resolved, sending }: { requested: ElicitationRequestedData; resolved: ElicitationResolvedData; sending: boolean }) {
  const show = useDisplay();
  const { session } = useHere();
  const form = useMemo(() => parseSchema(requested.requestedSchema), [requested.requestedSchema]);
  const questions = useMemo(() => questionsOf(requested), [requested]);
  const { action } = resolved.response;
  const each = questions !== null && questions.length > 1 && action === "accept";
  return (
    <div className="line">
      <MessageCircleQuestion aria-hidden="true" strokeWidth={1.8} />
      <div className="min-w-0">
        <p data-slot="question-text">
          {agentName(session?.agent)} asked{each ? ` ${questions.length} questions` : ": "}
          {each ? null : <MessageWithUrls text={show(requested.message ?? "")} />}
        </p>
        {each ? (
          <AnsweredEach questions={questions} resolved={resolved} />
        ) : (
          <p>
            {questionWords(resolved, questions !== null)}
            <Values list={answered(form, resolved)} />
            {sending ? ", sending" : null}
          </p>
        )}
        {each && sending ? <p>Your answers, sending</p> : null}
      </div>
    </div>
  );
}

/** Who asks and what, on the panel that asks. */
function Panel({ requested, notes = [], children }: { requested: ElicitationRequestedData; notes?: readonly string[]; children: ReactNode }) {
  const { session } = useHere();
  const show = useDisplay();
  const settled = useSettled();
  return (
    <div data-slot="card" data-asks="" className={cn(ASK, "rounded-(--radius-panel) p-5")}>
      <AskWords
        quiet={`${agentName(session?.agent)} asks`}
        title={
          <span data-slot="question-text">
            <MessageWithUrls text={show(requested.message ?? "")} />
          </span>
        }
      >
        {notes.map((text) => (
          <RemoteText key={text} className="mt-1 block type-quiet" text={text} />
        ))}
      </AskWords>
      <div className={cn("mt-4 flex flex-col gap-4", !settled && "pointer-events-none")}>{children}</div>
    </div>
  );
}

function Asked({ requested, questions }: { requested: ElicitationRequestedData; questions: readonly AskedQuestion[] }) {
  const { sessionId, session } = useHere();
  return (
    <Panel requested={requested}>
      <Questions
        questions={questions}
        agent={agentName(session?.agent)}
        late={lateAnswer(useOnWay(requested.requestId))}
        onAnswer={(response) => answerHere(sessionId, { requestId: requested.requestId, response }, (went) => answerQuestion(sessionId, requested.requestId, response, { went, typed: typedIn(parseSchema(requested.requestedSchema), response) }))}
      />
    </Panel>
  );
}

function Form({ requested }: { requested: ElicitationRequestedData }) {
  const { sessionId } = useHere();
  const form = useMemo(() => parseSchema(requested.requestedSchema), [requested.requestedSchema]);
  const quick = useMemo(() => quickQuestion(requested), [requested]);
  const [values, setValues] = useState<FormValues>(() => initialValues(form));
  const [errors, setErrors] = useState<Record<string, string>>({});
  const formEl = useRef<HTMLFormElement>(null);
  const toFirstProblem = useRef(false);

  // After a Submit that found problems the first field with one takes the focus, so the owner is where the fix goes.
  useEffect(() => {
    if (!toFirstProblem.current) return;
    toFirstProblem.current = false;
    formEl.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
  }, [errors]);

  const { requestId } = requested;
  const answer = (response: ElicitationAnswer) =>
    answerHere(sessionId, { requestId, response }, async (went) => {
      try {
        await answerQuestion(sessionId, requestId, response, { went, typed: typedIn(form, response) });
      } catch (e) {
        if (isApiError(e, "invalid_request")) {
          const { field } = e.details as { field?: unknown };
          if (typeof field === "string") setErrors({ [field]: "The agent did not accept this value" });
        }
        throw e;
      }
    });

  const late = lateAnswer(useOnWay(requestId));
  /** Its button stays, and says that it is on its way. */
  const goes = (action: ElicitationAnswer["action"], value?: unknown) => late?.action === action && (late.action !== "accept" || !quick || late.content[quick.field] === value);
  const submit = async () => {
    const built = buildContent(form, values);
    if (built.errors) {
      toFirstProblem.current = true;
      setErrors(built.errors);
      return;
    }
    setErrors({});
    await answer({ action: "accept", content: built.content });
  };

  return (
    <Panel requested={requested} notes={quick?.notes}>
      <form ref={formEl} noValidate className="flex flex-col gap-4" onSubmit={(e) => e.preventDefault()}>
        {form.asksForSecret ? (
          <Notice tone="warn" role="alert">
            This form asks for a password, token or key. The agent will see what you type. Answer only if you expected this.
          </Notice>
        ) : null}
        {!quick && form.fields.length > 0 ? (
          <div data-slot="question-fields" className="flex flex-col gap-3.5 @[40rem]/session:max-w-md">
            {form.fields.map((f) => (
              <FormRow key={f.name} f={f} value={values[f.name] ?? ""} error={errors[f.name]} onChange={(v) => setValues((s) => ({ ...s, [f.name]: v }))} />
            ))}
          </div>
        ) : null}
        {form.unsupported.length ? <p className="type-quiet text-muted-foreground">Some fields cannot be shown here; you can decline.</p> : null}
        <Answers>
          {quick ? (
            quick.choices
              .filter((c) => late === null || goes("accept", c.value))
              .map((c) => (
                <AnswerButton key={String(c.value)} busy={late !== null} onClick={() => answer({ action: "accept", content: { [quick.field]: c.value } })}>
                  <AnswerName name={c.label} sending={late !== null} />
                </AnswerButton>
              ))
          ) : late === null || goes("accept") ? (
            <AnswerButton look="main" busy={late !== null} onClick={submit} disabled={form.unsupported.length > 0}>
              <AnswerName name="Submit" sending={late !== null} />
            </AnswerButton>
          ) : null}
          {(["decline", "cancel"] as const)
            .filter((action) => late === null || goes(action))
            .map((action) => (
              <AnswerButton key={action} busy={late !== null} onClick={() => answer({ action })}>
                <AnswerName name={action === "decline" ? "Decline" : "Cancel"} sending={late !== null} />
              </AnswerButton>
            ))}
        </Answers>
        <p className="type-label text-muted-foreground">Decline says no to the request. Cancel closes it without an answer.</p>
      </form>
    </Panel>
  );
}

function Open({ requested }: { requested: ElicitationRequestedData }) {
  const questions = useMemo(() => questionsOf(requested), [requested]);
  return questions ? <Asked requested={requested} questions={questions} /> : <Form requested={requested} />;
}

export function ElicitationCard({ requested, resolved }: { requested: ElicitationRequestedData; resolved: ElicitationResolvedData | null }) {
  const given = useGiven<ElicitationResolvedData>(requested.requestId);
  const going = useOnWay(requested.requestId);
  const card = useFocusKept<HTMLElement>(nextAsk);
  const said = resolved ?? given;
  return (
    <section ref={card} tabIndex={-1} data-slot="question-card" aria-label="Question from the agent" className="min-w-0 outline-hidden">
      {said ? <History requested={requested} resolved={said} sending={!resolved && going?.shown === true} /> : null}
      {/* It opens again with what you chose and wrote when the hub does not take the answer. */}
      {resolved ? null : (
        <div hidden={given !== null}>
          <Open requested={requested} />
        </div>
      )}
    </section>
  );
}
