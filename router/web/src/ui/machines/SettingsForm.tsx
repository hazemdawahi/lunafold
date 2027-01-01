import { useRef, useState, type ReactNode, type Ref } from "react";
import { ChevronRight } from "lucide-react";
import { D, type PathMode, type Settings, type StorageStatus } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { statusApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { homeOf, useMachines } from "../../state/machines.ts";
import { advancedFields, draftFrom, KEEP_FIELDS, keepFields, patchFrom, rebased, shownValue, type DraftKey, type NumberField, type SettingsDraft } from "../../state/settings.ts";
import { WAIT } from "../../state/words.ts";
import { useFocusKept } from "../focus.ts";
import { Button, Field, Input, Select } from "../kit.tsx";
import { BONE, QUIET_TEXT } from "../shared/Rack.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { HistoryLossDialog, historyLossOf, type HistoryAnswer, type HistoryLoss } from "./historyLoss.tsx";
import { useQuestions } from "./questions.ts";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// The numbers of the deployment (config.md §6, files-api.md §14): what the hub keeps and what works by itself on the
// hub's page, what a day may cost in a sheet of its own (LimitsSheet.tsx). Only the web page changes them, after a
// step-up (auth.md §4.4). A lower "Keep file history" is saved only once the owner has seen what it deletes
// (historyLoss.tsx, D-334).

// Short enough to show whole in the field on a phone: a select cuts a longer choice off.
const PATH_MODES: Array<{ id: PathMode; label: string }> = [
  { id: "mirror", label: "The same as on your computer" },
  { id: "rewrite", label: "The server's own" },
];

const REFUSED = "Your hub did not accept this value.";
const REASON = "Change settings";

const HISTORY = KEEP_FIELDS.find((f) => f.key === "historyRetentionDays")!;

export interface SettingsEdit {
  draft: SettingsDraft;
  /** Something differs from what the hub has. */
  changed: boolean;
  invalid: boolean;
  errorFor(key: DraftKey): string | undefined;
  edit(key: DraftKey, value: string): void;
  discard(): void;
  /** Sends what changed; true once the hub has it. Throws what the owner has to hear. */
  save(): Promise<boolean>;
  /** The question about older history, while it is open. */
  question: ReactNode;
  historyInput: Ref<HTMLInputElement>;
}

/** What the owner types over the hub's `settings`, until it is saved. `storage`: where the hub has its files, for the limit of them. */
export function useSettingsEdit(settings: Settings, storage?: StorageStatus): SettingsEdit {
  const [draft, setDraft] = useState<SettingsDraft>(() => draftFrom(settings));
  const [base, setBase] = useState(settings);
  if (settings !== base) {
    setBase(settings);
    setDraft(rebased(draft, base, settings));
  }
  const [refused, setRefused] = useState<DraftKey | null>(null);
  const [asked, setAsked] = useState<{ loss: HistoryLoss; answer(a: HistoryAnswer): void } | null>(null);
  const historyInput = useRef<HTMLInputElement>(null);
  useQuestions();
  const { patch, errors } = patchFrom(settings, draft, storage);
  const ask = (loss: HistoryLoss) =>
    new Promise<HistoryAnswer>((resolve) =>
      setAsked({
        loss,
        answer: (a) => {
          setAsked(null);
          resolve(a);
        },
      }),
    );
  const save = async () => {
    // The same request once more, with the confirmation, after the owner chose to delete the older history.
    let confirmed: number | undefined;
    for (;;) {
      try {
        const send = () => statusApi.patchSettings(patch, confirmed);
        // The first one runs under the button's own unlock. The owner may think about the question for longer than that holds.
        const next = confirmed === undefined ? await send() : await withStepUp(send, { reason: REASON });
        // At once, not with the hub's next word about itself.
        app.set((s) => (s.status ? { status: { ...s.status, settings: next } } : {}));
        setDraft(draftFrom(next));
        setRefused(null);
        toast("Settings saved.", "success");
        return true;
      } catch (e) {
        const loss = confirmed === undefined ? historyLossOf(e) : null;
        if (loss) {
          if ((await ask(loss)) === "delete") {
            confirmed = loss.to;
            continue;
          }
          // Kept: the field shows the stored value again and nothing was saved; other changes stay in the form.
          setDraft((d) => ({ ...d, historyRetentionDays: shownValue(HISTORY, loss.from) }));
          return false;
        }
        const field = isApiError(e, "invalid_request") ? e.details.field : undefined;
        if (typeof field !== "string" || !(field in draft)) throw e;
        setRefused(field as DraftKey);
        toast("Not saved: look at the marked setting.", "error");
        return false;
      }
    }
  };
  return {
    draft,
    changed: Object.keys(patch).length > 0,
    invalid: Object.keys(errors).length > 0,
    errorFor: (key) => errors[key] ?? (refused === key ? REFUSED : undefined),
    edit: (key, value) => {
      setDraft((d) => ({ ...d, [key]: value }) as SettingsDraft);
      if (refused === key) setRefused(null);
    },
    discard: () => {
      setDraft(draftFrom(settings));
      setRefused(null);
    },
    save,
    question: asked ? <HistoryLossDialog loss={asked.loss} onAnswer={asked.answer} keepFocus={() => historyInput.current} /> : null,
    historyInput,
  };
}

/** The setting's name and its box side by side, what it means under them. A box is as wide as a number with its unit needs. */
const SIDE_BY_SIDE = "grid grid-cols-[minmax(0,1fr)_9.5rem] items-center gap-x-4 gap-y-1 [&>p]:col-span-2 [&>p]:max-w-[34rem]";
/**
 * The number and its unit, as large as each other. In a line as high as a row's (21 px from 768 px) both stand on one line
 * wherever the box is; in one of 22 px Chromium draws the number a pixel lower than the unit.
 */
const NUMBER_TEXT = "text-base leading-(--type-row-line) md:text-[15px]";

/**
 * A number with its unit inside the box, at the right ("30 days"). The unit there is for the eye: a screen reader hears it
 * with the hint. What is allowed is said when a value is not. `form` is null until the hub has said the numbers: all but
 * the number is known then, and stands there. `late` is a number that comes after that: it fades in, in its box.
 */
export function NumberSetting({ field, form, late = false, says, inputRef }: { field: NumberField; form: SettingsEdit | null; late?: boolean; /** Said in the place of what it means. */ says?: string; inputRef?: Ref<HTMLInputElement> }) {
  return (
    <Field
      label={field.label}
      className={SIDE_BY_SIDE}
      hint={
        says ?? (
          <>
            {field.hint}
            <span className="sr-only"> In {field.unit === "%" ? "percent" : field.unit}.</span>
          </>
        )
      }
      error={form?.errorFor(field.key)}
    >
      <div data-slot="number-field" className="relative">
        <Input
          ref={inputRef}
          disabled={!form}
          inputMode={field.tenths ? "decimal" : "numeric"}
          autoComplete="off"
          // Clear of the bar that saves, when the keyboard brings it into view.
          className={cn("scroll-mb-24 disabled:opacity-100", late && "starting:text-transparent", NUMBER_TEXT)}
          value={form?.draft[field.key] ?? ""}
          onChange={(e) => form?.edit(field.key, e.currentTarget.value)}
          style={{ paddingRight: `calc(${field.unit.length}ch + 1.5rem)` }}
        />
        {form ? null : <Skeleton className={cn(BONE, "absolute top-1/2 left-4 h-3 w-8 -translate-y-1/2")} />}
        <span aria-hidden="true" data-slot="field-unit" className={cn("pointer-events-none absolute inset-y-0 right-3.5 flex items-center text-muted-foreground", NUMBER_TEXT)}>
          {field.unit}
        </span>
      </div>
    </Field>
  );
}

/**
 * The numbers before the hub has said them. When that takes more than 2 seconds (`slow`), the last line says so: a line
 * that is there already, so that a sheet keeps its height.
 */
export function NumbersComing({ fields, slow = false }: { fields: readonly NumberField[]; slow?: boolean }) {
  return (
    <div data-slot="skeleton-region" aria-busy="true">
      <span role="status" className="sr-only">
        {slow ? WAIT.slow : "Loading"}
      </span>
      <div aria-hidden="true" className="flex flex-col gap-6">
        {fields.map((f, i) => (
          <NumberSetting key={f.key} field={f} form={null} says={slow && i === fields.length - 1 ? WAIT.slow : undefined} />
        ))}
      </div>
    </div>
  );
}

/** Save, with the device's unlock in the same tap. It waits for a change, and then says what it will ask for. */
export function SaveSettings({ form, className, children }: { form: SettingsEdit; className?: string; children?: ReactNode }) {
  const ready = form.changed && !form.invalid;
  return (
    <div data-slot="settings-actions" className={cn("flex flex-wrap items-center gap-x-4 gap-y-2", className)}>
      {ready ? (
        <UnlockButton reason={REASON} run={form.save} className="max-md:flex-1">
          Save
        </UnlockButton>
      ) : (
        <Button disabled className="max-md:flex-1">
          Save
        </Button>
      )}
      {children}
      {ready ? <p className={cn(QUIET_TEXT, "max-md:w-full max-md:text-center")}>Asks for {unlockName()}.</p> : null}
    </div>
  );
}

/** How many of the settings that work by themselves the owner has changed. */
const ownChanges = (s: Settings, advanced: readonly NumberField[]) => advanced.filter((f) => s[f.key] !== D[f.key as keyof typeof D]).length + (s.pathMode === "mirror" ? 0 : 1);

/** `late`: the numbers come after the page, which has shown NumbersComing in their place. */
export function SettingsForm({ settings, storage, late = false }: { settings: Settings; storage?: StorageStatus; late?: boolean }) {
  const form = useSettingsEdit(settings, storage);
  const [open, setOpen] = useState(false);
  // A value in there that cannot be saved is never out of sight.
  // How long a file app holds a file means nothing while file apps sleep (contracts/launch.md).
  const advanced = advancedFields().filter((f) => f.key !== "webdavLockTimeoutDefaultS" || app.get().status?.awake?.includes("file_apps"));
  const problem = [...advanced.map((f) => f.key), "pathMode" as const].some((k) => form.errorFor(k) !== undefined);
  const changes = ownChanges(settings, advanced);
  // A server has the paths of the computer that made the hub: with a second one it is named.
  const machines = useMachines();
  const home = machines.filter((m) => m.kind === "computer").length > 1 ? homeOf(machines)!.name : null;
  const dirty = form.changed || form.invalid;
  // Saved or taken back, the bar goes with the button that was pressed.
  const kept = useFocusKept<HTMLFormElement>();
  return (
    <form
      ref={kept}
      aria-label="What it keeps"
      className="flex min-w-0 flex-col gap-5"
      onSubmit={(e) => e.preventDefault()}
      // Safari brings a field that the keyboard reaches only to the edge of the page, under the bar that saves: it goes by
      // the field's own margin (scroll-mb) when it is told to.
      onFocus={({ target }) => {
        if (dirty && target.matches("input, select")) requestAnimationFrame(() => target.scrollIntoView({ block: "nearest" }));
      }}
    >
      <div data-slot="settings-keep" className="flex flex-col gap-6">
        {keepFields(storage, form.draft.storageBudgetBytes).map((f) => (
          <NumberSetting key={f.key} field={f} form={form} late={late} inputRef={f.key === HISTORY.key ? form.historyInput : undefined} />
        ))}
      </div>
      <Collapsible open={open || problem} onOpenChange={setOpen} className={cn(late && "appear")}>
        <CollapsibleTrigger className="group -mx-2 flex min-h-11 w-[calc(100%+1rem)] items-center gap-2.5 rounded-2xl px-2 text-left type-row font-semibold outline-none press hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/50">
          <span className="flex min-w-0 flex-1 items-baseline gap-2.5">
            <span>Advanced</span>
            <span className={cn(QUIET_TEXT, "min-w-0 truncate font-normal")}>{changes > 0 ? `${changes} changed by you` : "Works by itself"}</span>
          </span>
          <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground transition-transform duration-(--motion-base) ease-out-soft group-data-[state=open]:rotate-90" />
        </CollapsibleTrigger>
        <CollapsibleContent className="-mx-1 overflow-hidden px-1 data-[state=closed]:animate-collapsible-up data-[state=open]:animate-collapsible-down">
          <div data-slot="settings-advanced" className="flex flex-col gap-6 pt-3 pb-1">
            {advanced.map((f) => (
              <NumberSetting key={f.key} field={f} form={form} />
            ))}
            <Field label="Paths on a server" className="sm:max-w-[22rem]" hint="Where your folders are there. It counts from the server's next start." error={form.errorFor("pathMode")}>
              <Select className="scroll-mb-24" value={form.draft.pathMode} onChange={(e) => form.edit("pathMode", e.currentTarget.value)}>
                {PATH_MODES.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.id === "mirror" && home ? `The same as on ${escapeRemote(home)}` : m.label}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
        </CollapsibleContent>
      </Collapsible>
      {/* It comes with the first change, and stays at the foot of the screen however long the list is. */}
      {dirty ? (
        <SaveSettings
          form={form}
          className="sticky bottom-0 z-10 -mx-(--gutter) bg-background px-(--gutter) py-3 appear before:pointer-events-none before:absolute before:inset-x-0 before:bottom-full before:h-6 before:bg-linear-to-t before:from-background before:to-transparent"
        >
          <Button type="button" variant="outline" onClick={form.discard}>
            Discard changes
          </Button>
        </SaveSettings>
      ) : null}
      {form.question}
    </form>
  );
}
