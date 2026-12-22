import { useRef, useState, type Ref } from "react";
import type { PathMode, Settings } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { statusApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { allowedText, draftFrom, NUMBER_FIELDS, patchFrom, SETTING_GROUPS, shownValue, type DraftKey, type NumberField, type SettingsDraft } from "../../state/settings.ts";
import { ActionButton, Button, Field, Input, Select, useAsync } from "../kit.tsx";
import { NotificationSettings } from "../notifications/Notifications.tsx";
import { HistoryLossDialog, historyLossOf, type HistoryAnswer, type HistoryLoss } from "./historyLoss.tsx";
import { MoreFrame } from "./MoreFrame.tsx";
import { Failed, Loading, Panel } from "./page.tsx";

// Deployment settings (config.md §6, files-api.md §14). Only the web page changes them, after a step-up (auth.md §4.4).
// A lower "Keep file history" is saved only once the owner has seen what it deletes (historyLoss.tsx, D-334).

// Short enough to show whole in the field on a phone: a select cuts a longer choice off.
const PATH_MODES: Array<{ id: PathMode; label: string }> = [
  { id: "mirror", label: "Mirror: your laptop's paths" },
  { id: "rewrite", label: "Rewrite: the machine's own paths" },
];

const REFUSED = "Your router did not accept this value.";

const HISTORY = NUMBER_FIELDS.find((f) => f.key === "historyRetentionDays")!;

/**
 * A number with its unit inside the box, at the right ("30 days"). The unit is for the eye: the hint under the box
 * says it too. A phone's box is as wide as the card; from 640 px it is as wide as a number needs.
 */
function NumberInput({ field, value, error, onInput, inputRef }: { field: NumberField; value: string; error: string | undefined; onInput(v: string): void; inputRef?: Ref<HTMLInputElement> }) {
  return (
    <Field
      label={field.label}
      hint={
        <>
          {field.hint} <span className="whitespace-nowrap">{allowedText(field)}.</span>
        </>
      }
      error={error}
    >
      <div data-slot="number-field" className="relative w-full sm:w-48">
        <Input
          ref={inputRef}
          inputMode="numeric"
          autoComplete="off"
          value={value}
          onChange={(e) => onInput(e.currentTarget.value)}
          style={{ paddingRight: `calc(${field.unit.length}ch + 1.75rem)` }}
        />
        <span aria-hidden="true" data-slot="field-unit" className="pointer-events-none absolute inset-y-0 right-3.5 flex items-center text-base text-muted-foreground md:text-sm">
          {field.unit}
        </span>
      </div>
    </Field>
  );
}

function SettingsForm({ settings, onSaved }: { settings: Settings; onSaved(s: Settings): void }) {
  const [draft, setDraft] = useState<SettingsDraft>(() => draftFrom(settings));
  const [refused, setRefused] = useState<DraftKey | null>(null);
  const [question, setQuestion] = useState<{ loss: HistoryLoss; answer(a: HistoryAnswer): void } | null>(null);
  const historyInput = useRef<HTMLInputElement>(null);
  const { patch, errors } = patchFrom(settings, draft);
  const changed = Object.keys(patch).length > 0;
  const invalid = Object.keys(errors).length > 0;
  const errorFor = (key: DraftKey) => errors[key] ?? (refused === key ? REFUSED : undefined);
  const edit = (key: DraftKey, value: string) => {
    setDraft((d) => ({ ...d, [key]: value }) as SettingsDraft);
    if (refused === key) setRefused(null);
  };
  const ask = (loss: HistoryLoss) =>
    new Promise<HistoryAnswer>((resolve) =>
      setQuestion({
        loss,
        answer: (a) => {
          setQuestion(null);
          resolve(a);
        },
      }),
    );
  const save = async () => {
    // The same request once more, with the confirmation, after the owner chose to delete the older history.
    let confirmed: number | undefined;
    for (;;) {
      try {
        const next = await withStepUp(() => statusApi.patchSettings(patch, confirmed), { reason: "Change settings" });
        onSaved(next);
        setDraft(draftFrom(next));
        setRefused(null);
        toast("Settings saved.", "success");
        return;
      } catch (e) {
        const loss = confirmed === undefined ? historyLossOf(e) : null;
        if (loss) {
          if ((await ask(loss)) === "delete") {
            confirmed = loss.to;
            continue;
          }
          // Kept: the field shows the stored value again and nothing was saved; other changes stay in the form.
          setDraft((d) => ({ ...d, historyRetentionDays: shownValue(HISTORY, loss.from) }));
          return;
        }
        const field = isApiError(e, "invalid_request") ? e.details.field : undefined;
        if (typeof field !== "string" || !(field in draft)) throw e;
        setRefused(field as DraftKey);
        toast("Not saved: check the marked setting.", "error");
        return;
      }
    }
  };
  const group = (g: (typeof SETTING_GROUPS)[number]) => (
    <Panel key={g.title} title={g.title} className="gap-4">
      {g.fields.map((f) => (
        <NumberInput
          key={f.key}
          field={f}
          value={draft[f.key]}
          error={errorFor(f.key)}
          onInput={(v) => edit(f.key, v)}
          inputRef={f.key === "historyRetentionDays" ? historyInput : undefined}
        />
      ))}
    </Panel>
  );
  return (
    <>
      {/* One column on a phone. Where there is room, two: the last group, the longest, starts the second. */}
      <div data-slot="settings-groups" className="grid items-start gap-4 @2xl/pane:grid-cols-2">
        <div className="flex min-w-0 flex-col gap-4">{SETTING_GROUPS.slice(0, -1).map(group)}</div>
        <div className="flex min-w-0 flex-col gap-4">
          {SETTING_GROUPS.slice(-1).map(group)}
          <Panel title="Cloud machine" className="gap-4">
            <Field label="Paths on the machine" hint="Applies at the next machine start." error={errorFor("pathMode")}>
              <Select value={draft.pathMode} onChange={(e) => edit("pathMode", e.currentTarget.value)}>
                {PATH_MODES.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.label}
                  </option>
                ))}
              </Select>
            </Field>
            <p className="text-[13px] leading-5 text-muted-foreground">
              Size <RemoteText text={settings.machineSize} />
              {settings.machineRegion ? (
                <>
                  {" "}
                  · region <RemoteText text={settings.machineRegion} />
                </>
              ) : null}
              . Change the mode and the size on the Status tab.
            </p>
          </Panel>
        </div>
      </div>
      <div data-slot="settings-actions" className="flex flex-col gap-2 @2xl/pane:flex-row-reverse @2xl/pane:justify-start">
        <ActionButton variant="default" className="@2xl/pane:min-w-32" onClick={save} disabled={!changed || invalid}>
          Save
        </ActionButton>
        {changed || invalid ? (
          <Button variant="outline" onClick={() => setDraft(draftFrom(settings))}>
            Discard changes
          </Button>
        ) : null}
      </div>
      {question ? <HistoryLossDialog loss={question.loss} onAnswer={question.answer} keepFocus={() => historyInput.current} /> : null}
    </>
  );
}

export function SettingsScreen() {
  const res = useAsync(() => statusApi.settings(), []);
  return (
    <MoreFrame slot="settings-screen" title="Settings" active="settings">
      <NotificationSettings />
      <Failed error={res.error} onRetry={res.reload} />
      {res.data ? <SettingsForm settings={res.data} onSaved={res.setData} /> : res.loading ? <Loading /> : null}
    </MoreFrame>
  );
}
