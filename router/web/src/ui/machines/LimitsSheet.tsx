import { useState } from "react";
import type { Settings } from "../../contract.ts";
import { app } from "../../state/app.ts";
import { LIMIT_FIELDS } from "../../state/settings.ts";
import { useStore } from "../../state/store.ts";
import { useSlow } from "../hooks.ts";
import { Button, Modal } from "../kit.tsx";
import { NumbersComing, NumberSetting, SaveSettings, useSettingsEdit } from "./SettingsForm.tsx";

/** On one line, by no-break spaces: a phone has it under the first sentence, and not half of it. */
const NO_LIMIT = "0 means no limit.".replaceAll(" ", String.fromCharCode(160));

/** What a day on the servers may cost at most: what an API key pays for. */
export function LimitsSheet({ onClose }: { onClose: () => void }) {
  // The copy of last time has no numbers in it: they come with the hub's answer.
  const settings = useStore(app, (s) => (s.stale ? null : (s.status?.settings ?? null)));
  const slow = useSlow(!settings);
  const [late] = useState(!settings);
  return (
    <Modal title="Daily limits" description={`For your servers, from midnight UTC. ${NO_LIMIT}`} slot="limits-sheet" onClose={onClose}>
      {settings ? (
        <LimitsForm settings={settings} late={late} onSaved={onClose} />
      ) : (
        <div className="flex flex-col gap-6 pt-1">
          <NumbersComing fields={LIMIT_FIELDS} slow={slow} />
          <Button disabled className="md:self-start">
            Save
          </Button>
        </div>
      )}
    </Modal>
  );
}

function LimitsForm({ settings, late, onSaved }: { settings: Settings; late: boolean; onSaved: () => void }) {
  const form = useSettingsEdit(settings);
  return (
    <form className="flex flex-col gap-6 pt-1" onSubmit={(e) => e.preventDefault()}>
      {LIMIT_FIELDS.map((f) => (
        <NumberSetting key={f.key} field={f} form={form} late={late} />
      ))}
      <SaveSettings
        form={{
          ...form,
          save: async () => {
            const saved = await form.save();
            if (saved) onSaved();
            return saved;
          },
        }}
      />
    </form>
  );
}
