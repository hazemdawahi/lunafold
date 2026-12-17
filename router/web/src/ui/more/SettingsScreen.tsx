import { useState } from "preact/hooks";
import type { PathMode, Settings } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { statusApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { allowedText, draftFrom, patchFrom, SETTING_GROUPS, type DraftKey, type NumberField, type SettingsDraft } from "../../state/settings.ts";
import { ActionButton, Empty, ErrorBanner, Spinner, TopBar, useAsync } from "../kit.tsx";

// Deployment settings (config.md §6, files-api.md §14). Only the web page changes them, after a step-up (auth.md §4.4).

const PATH_MODES: Array<{ id: PathMode; label: string }> = [
  { id: "mirror", label: "Mirror: the machine uses your laptop's paths" },
  { id: "rewrite", label: "Rewrite: the machine uses its own paths" },
];

const REFUSED = "Your router did not accept this value.";

function FieldError({ id, error }: { id: string; error: string | undefined }) {
  return error ? (
    <div class="field-error" id={id}>
      {error}
    </div>
  ) : null;
}

function NumberInput({ field, value, error, onInput }: { field: NumberField; value: string; error: string | undefined; onInput(v: string): void }) {
  const errId = `${field.key}-error`;
  return (
    <label class="field">
      <span>{field.label}</span>
      <input
        inputMode="numeric"
        autoComplete="off"
        value={value}
        aria-invalid={error ? "true" : undefined}
        aria-describedby={error ? errId : undefined}
        onInput={(e) => onInput(e.currentTarget.value)}
      />
      <div class="hint">
        {field.hint} {allowedText(field)}.
      </div>
      <FieldError id={errId} error={error} />
    </label>
  );
}

function SettingsForm({ settings, onSaved }: { settings: Settings; onSaved(s: Settings): void }) {
  const [draft, setDraft] = useState<SettingsDraft>(() => draftFrom(settings));
  const [refused, setRefused] = useState<DraftKey | null>(null);
  const { patch, errors } = patchFrom(settings, draft);
  const changed = Object.keys(patch).length > 0;
  const invalid = Object.keys(errors).length > 0;
  const errorFor = (key: DraftKey) => errors[key] ?? (refused === key ? REFUSED : undefined);
  const edit = (key: DraftKey, value: string) => {
    setDraft((d) => ({ ...d, [key]: value }) as SettingsDraft);
    if (refused === key) setRefused(null);
  };
  const save = async () => {
    try {
      const next = await withStepUp(() => statusApi.patchSettings(patch), { reason: "Change settings" });
      onSaved(next);
      setDraft(draftFrom(next));
      setRefused(null);
      toast("Settings saved.", "success");
    } catch (e) {
      const field = isApiError(e, "invalid_request") ? e.details.field : undefined;
      if (typeof field !== "string" || !(field in draft)) throw e;
      setRefused(field as DraftKey);
      toast("Not saved: check the marked setting.", "error");
    }
  };
  return (
    <>
      {SETTING_GROUPS.map((g) => (
        <section class="card" key={g.title}>
          <h2>{g.title}</h2>
          {g.fields.map((f) => (
            <NumberInput key={f.key} field={f} value={draft[f.key]} error={errorFor(f.key)} onInput={(v) => edit(f.key, v)} />
          ))}
        </section>
      ))}
      <section class="card">
        <h2>Cloud machine</h2>
        <label class="field">
          <span>Paths on the machine</span>
          <select value={draft.pathMode} onChange={(e) => edit("pathMode", e.currentTarget.value)}>
            {PATH_MODES.map((m) => (
              <option key={m.id} value={m.id}>
                {m.label}
              </option>
            ))}
          </select>
          <div class="hint">Applies at the next machine start.</div>
          <FieldError id="pathMode-error" error={errorFor("pathMode")} />
        </label>
        <p class="muted small-text">
          Size <RemoteText text={settings.machineSize} />
          {settings.machineRegion ? (
            <>
              {" "}
              · region <RemoteText text={settings.machineRegion} />
            </>
          ) : null}
          . Change the mode and the size on the Status tab.
        </p>
      </section>
      <ActionButton class="btn primary block" onClick={save} disabled={!changed || invalid}>
        Save
      </ActionButton>
      {changed || invalid ? (
        <button type="button" class="btn block" style={{ marginTop: "8px" }} onClick={() => setDraft(draftFrom(settings))}>
          Discard changes
        </button>
      ) : null}
    </>
  );
}

export function SettingsScreen() {
  const res = useAsync(() => statusApi.settings(), []);
  return (
    <div class="screen">
      <TopBar backHref="#/more" title="Settings" />
      <div class="content">
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {res.data ? (
          <SettingsForm settings={res.data} onSaved={res.setData} />
        ) : res.loading ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : null}
      </div>
    </div>
  );
}
