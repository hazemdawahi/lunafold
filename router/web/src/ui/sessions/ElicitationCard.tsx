import { useMemo, useState } from "preact/hooks";
import type { ElicitationAnswer, ElicitationRequestedData, ElicitationResolvedData } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { URL_IN_TEXT, urlParts } from "../../render/links.ts";
import { Escaped, RemoteText } from "../../render/remoteText.tsx";
import { buildContent, initialValues, parseSchema, type FieldValue, type FormField, type FormValues } from "../../state/elicitation.ts";
import { toast } from "../../state/app.ts";
import { ActionButton } from "../kit.tsx";
import { useDisplay } from "./content.tsx";

// Form elicitation (stream.md §10). URLs in the message are text with the host highlighted, never links (auth.md §9).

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
    <bdi class="remote" style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
      {parts.map((p, i) => {
        if (typeof p === "string") return <Escaped key={i} text={p} />;
        const u = urlParts(p.url);
        if (!u) return <Escaped key={i} text={p.url} />;
        return (
          <span key={i} class="mono">
            <Escaped text={u.before} />
            <span class="host">
              <Escaped text={u.host} />
            </span>
            <Escaped text={u.after} />
          </span>
        );
      })}
    </bdi>
  );
}

function Field({ f, value, error, onChange }: { f: FormField; value: FieldValue; error?: string; onChange(v: FieldValue): void }) {
  const label = (
    <span>
      <RemoteText text={f.title} />
      {f.required ? " *" : ""}
    </span>
  );
  const hint = f.description ? (
    <div class="hint">
      <RemoteText text={f.description} />
    </div>
  ) : null;
  const err = error ? (
    <div class="hint" style={{ color: "var(--danger)" }} role="alert">
      {error}
    </div>
  ) : null;
  switch (f.kind) {
    case "boolean":
      return (
        <label class="check">
          <input type="checkbox" checked={value === true} onChange={(e) => onChange(e.currentTarget.checked)} />
          {label}
        </label>
      );
    case "select":
      return (
        <label class="field">
          {label}
          <select value={typeof value === "string" ? value : ""} onChange={(e) => onChange(e.currentTarget.value)}>
            <option value="">Choose…</option>
            {f.options.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
          {hint}
          {err}
        </label>
      );
    case "multiselect": {
      const list = Array.isArray(value) ? value : [];
      return (
        <fieldset class="field" style={{ border: "none", padding: 0, margin: "0 0 14px" }}>
          <legend style={{ fontWeight: 560, fontSize: "14px", marginBottom: "6px" }}>{label}</legend>
          {f.options.map((o) => (
            <label key={o.value} class="check">
              <input
                type="checkbox"
                checked={list.includes(o.value)}
                onChange={(e) => onChange(e.currentTarget.checked ? [...list, o.value] : list.filter((x) => x !== o.value))}
              />
              <RemoteText text={o.label} />
            </label>
          ))}
          {hint}
          {err}
        </fieldset>
      );
    }
    default: {
      const common = {
        value: typeof value === "string" ? value : "",
        onInput: (e: { currentTarget: HTMLInputElement }) => onChange(e.currentTarget.value),
        autoComplete: "off",
        spellcheck: false,
      };
      return (
        <label class="field">
          {label}
          {f.secret ? (
            <input type="password" {...common} />
          ) : f.kind === "integer" || f.kind === "number" ? (
            <input type="text" inputMode={f.kind === "integer" ? "numeric" : "decimal"} {...common} />
          ) : f.format === "email" ? (
            <input type="email" {...common} />
          ) : f.format === "date" ? (
            <input type="date" {...common} />
          ) : (
            <input type="text" {...common} />
          )}
          {hint}
          {err}
        </label>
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
      setErrors(built.errors);
      return;
    }
    setErrors({});
    await answer({ action: "accept", content: built.content });
  };

  return (
    <section class={resolved ? "input-card resolved" : "input-card"} aria-label="Question from the agent">
      <div class="small-text muted">{resolved ? "Question" : "The agent asks"}</div>
      <div style={{ margin: "4px 0 10px" }}>
        <MessageWithUrls text={show(requested.message ?? "")} />
      </div>
      {resolved ? (
        <div class="small-text">{resolvedText(resolved)}</div>
      ) : (
        <form
          onSubmit={(e) => {
            e.preventDefault();
          }}
        >
          {form.asksForSecret ? (
            <div class="banner" role="alert">
              This form asks for a password, token or key. The agent will see what you type. Answer only if you expected this.
            </div>
          ) : null}
          {form.fields.map((f) => (
            <Field key={f.name} f={f} value={values[f.name] ?? ""} error={errors[f.name]} onChange={(v) => setValues((s) => ({ ...s, [f.name]: v }))} />
          ))}
          {form.unsupported.length ? <div class="small-text muted">Some fields cannot be shown here; you can decline.</div> : null}
          <div class="options">
            <ActionButton class="btn primary block" onClick={submit} disabled={form.unsupported.length > 0}>
              Submit
            </ActionButton>
            <ActionButton class="btn block" onClick={() => answer({ action: "decline" })}>
              Decline
            </ActionButton>
            <ActionButton class="btn block" onClick={() => answer({ action: "cancel" })}>
              Cancel
            </ActionButton>
          </div>
        </form>
      )}
    </section>
  );
}
