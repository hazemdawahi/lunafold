import { Fragment, useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { Check, MessageCircleQuestion } from "lucide-react";
import type { ElicitationAnswer, ElicitationRequestedData, ElicitationResolvedData } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { URL_IN_TEXT, urlParts } from "../../render/links.ts";
import { escapeRemote, Escaped, RemoteText } from "../../render/remoteText.tsx";
import { buildContent, initialValues, parseSchema, type FieldValue, type FormField, type FormValues } from "../../state/elicitation.ts";
import { toast } from "../../state/app.ts";
import { ActionButton, Field, Input, Notice, Select } from "../kit.tsx";
import { useDisplay } from "./content.tsx";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";

// Form elicitation (stream.md §10): a question of the agent's with a form made from its schema. It is the permission
// card's sibling in the chat: the same frame, the same place for its buttons. URLs in the message are text with the
// host highlighted, never links (auth.md §9).

export function MessageWithUrls({ text }: { text: string }) {
  const parts: Array<string | { url: string }> = [];
  let last = 0;
  for (const m of text.matchAll(URL_IN_TEXT)) {
    if (m.index > last) parts.push(text.slice(last, m.index));
    parts.push({ url: m[0] });
    last = m.index + m[0].length;
  }
  if (last < text.length) parts.push(text.slice(last));
  return (
    <bdi className="remote" style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
      {parts.map((p, i) => {
        if (typeof p === "string") return <Escaped key={i} text={p} />;
        const u = urlParts(p.url);
        if (!u) return <Escaped key={i} text={p.url} />;
        return (
          <span key={i} className="mono">
            <Escaped text={u.before} />
            <span className="host">
              <Escaped text={u.host} />
            </span>
            <BreaksAfterSlashes text={u.after} />
          </span>
        );
      })}
    </bdi>
  );
}

/** A URL's path, with a place to break the line after each "/": a narrow card breaks it there, not inside a word. */
function BreaksAfterSlashes({ text }: { text: string }) {
  return text.split(/(?<=\/)/).map((part, i) => (
    <Fragment key={i}>
      {i > 0 ? <wbr /> : null}
      <Escaped text={part} />
    </Fragment>
  ));
}

/**
 * The kit's checkbox row (kit.tsx `Checkbox`) with a box the page draws: Safari draws no focus ring around a native
 * checkbox, and every control of the card shows where the focus is.
 */
function Tick({ checked, onChange, children }: { checked: boolean; onChange(checked: boolean): void; children: ReactNode }) {
  return (
    <label data-slot="checkbox-field" className="flex min-h-11 items-center gap-3 text-[15px] leading-5 sm:min-h-10 sm:text-sm">
      <span className="relative grid size-5 shrink-0 place-items-center">
        <input
          type="checkbox"
          checked={checked}
          onChange={(e) => onChange(e.currentTarget.checked)}
          className="peer size-5 appearance-none rounded-[5px] border-[1.5px] border-muted-foreground/70 bg-background transition-[background-color,border-color,box-shadow] outline-none checked:border-primary checked:bg-primary focus-visible:ring-[3px] focus-visible:ring-ring/50 dark:bg-input/30 dark:checked:bg-primary"
        />
        <Check aria-hidden="true" strokeWidth={3} className="pointer-events-none absolute size-3.5 text-primary-foreground opacity-0 peer-checked:opacity-100" />
      </span>
      <span className="min-w-0">{children}</span>
    </label>
  );
}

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
      <legend className="text-sm leading-5 font-medium">
        <FieldName f={f} />
      </legend>
      <div className="mt-0.5 flex flex-col">
        {f.options.map((o) => (
          <Tick key={o.value} checked={list.includes(o.value)} onChange={(on) => onChange(on ? [...list, o.value] : list.filter((x) => x !== o.value))}>
            <RemoteText text={o.label} />
          </Tick>
        ))}
      </div>
      {note ? (
        <p id={noteId} data-slot={error ? "field-error" : "field-hint"} className={cn("mt-1 text-[13px] leading-5", error ? "text-destructive" : "text-muted-foreground")}>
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
        <Tick checked={value === true} onChange={onChange}>
          <RemoteText text={f.title} />
          {f.description ? (
            <span className="block text-[13px] leading-5 text-muted-foreground">
              <RemoteText text={f.description} />
            </span>
          ) : null}
        </Tick>
      );
    case "select":
      return (
        <Field label={<FieldName f={f} />} hint={hint} error={problem}>
          <Select value={typeof value === "string" ? value : ""} aria-required={required} onChange={(e) => onChange(e.currentTarget.value)}>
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

function resolvedText(r: ElicitationResolvedData): string {
  const who = r.by === "viewer" ? "" : r.by === "terminal" ? " in the terminal" : r.by === "router" ? " by Lunafold" : " by the runner";
  return r.response.action === "accept" ? `Answered${who}` : r.response.action === "decline" ? `Declined${who}` : `Cancelled${who}`;
}

export function ElicitationCard({ sessionId, requested, resolved }: { sessionId: string; requested: ElicitationRequestedData; resolved: ElicitationResolvedData | null }) {
  const show = useDisplay();
  const form = useMemo(() => parseSchema(requested.requestedSchema), [requested.requestedSchema]);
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

  const answer = async (response: ElicitationAnswer) => {
    try {
      await sessionsApi.answerElicitation(sessionId, requested.requestId, response);
    } catch (e) {
      if (isApiError(e, "already_resolved")) return toast("This question was already answered.");
      if (isApiError(e, "invalid_request")) {
        const field = (e.details as { field?: unknown }).field;
        if (typeof field === "string") setErrors({ [field]: "The agent did not accept this value" });
      }
      throw e;
    }
  };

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
    <section data-slot="question-card" aria-label="Question from the agent" className="min-w-0">
      <Card
        className={cn(
          "min-w-0 gap-2.5 rounded-2xl p-3.5 sm:p-4",
          resolved ? "bg-card/60 shadow-none" : "border-brand-violet/45 bg-brand-violet/[0.07] shadow-[0_18px_50px_-24px_rgb(107_75_216/0.55)] dark:border-brand-lilac/40 dark:bg-brand-violet/[0.14]",
        )}
      >
        {/* On the violet wash of an open card the gold of the light theme needs the darker amber to read. */}
        <div className={cn("flex items-center gap-1.5 text-xs font-semibold tracking-[0.1em] uppercase", resolved ? "text-muted-foreground" : "text-amber-800 dark:text-brand-gold")}>
          <MessageCircleQuestion aria-hidden="true" className="size-4" />
          {resolved ? "Question" : "Claude asks"}
        </div>
        <div data-slot="question-text" className="text-[15px] leading-relaxed">
          <MessageWithUrls text={show(requested.message ?? "")} />
        </div>
        {resolved ? (
          <div className="text-[13px] text-muted-foreground">{resolvedText(resolved)}</div>
        ) : (
          <form
            ref={formEl}
            noValidate
            className="mt-1 flex flex-col gap-3.5"
            onSubmit={(e) => {
              e.preventDefault();
            }}
          >
            {form.asksForSecret ? (
              <Notice tone="warn" role="alert">
                This form asks for a password, token or key. The agent will see what you type. Answer only if you expected this.
              </Notice>
            ) : null}
            {form.fields.length ? (
              <div data-slot="question-fields" className="flex flex-col gap-3.5 sm:max-w-md">
                {form.fields.map((f) => (
                  <FormRow key={f.name} f={f} value={values[f.name] ?? ""} error={errors[f.name]} onChange={(v) => setValues((s) => ({ ...s, [f.name]: v }))} />
                ))}
              </div>
            ) : null}
            {form.unsupported.length ? <p className="text-[13px] leading-5 text-muted-foreground">Some fields cannot be shown here; you can decline.</p> : null}
            <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap">
              <ActionButton variant="default" className="shadow-[0_8px_24px_-8px_rgb(107_75_216/0.7)] sm:min-w-28" onClick={submit} disabled={form.unsupported.length > 0}>
                Submit
              </ActionButton>
              <ActionButton variant="outline" onClick={() => answer({ action: "decline" })}>
                Decline
              </ActionButton>
              <ActionButton variant="outline" onClick={() => answer({ action: "cancel" })}>
                Cancel
              </ActionButton>
            </div>
            <p className="text-[13px] leading-5 text-muted-foreground">Decline says no to the request. Cancel closes it without an answer.</p>
          </form>
        )}
      </Card>
    </section>
  );
}
