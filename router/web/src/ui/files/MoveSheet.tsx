import { useState } from "react";
import type { Entry } from "../../contract.ts";
import { unlockName } from "../../auth/unlock.ts";
import { commitOne, moveChange } from "../../files/fileOps.ts";
import { isProtectedPath } from "../../files/pathRules.ts";
import { baseName, joinPath, nameProblem, parentOf, pathProblem } from "../../files/paths.ts";
import { ruleText } from "../../files/ruleText.ts";
import { toast } from "../../state/app.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { confirm } from "../dialogs.tsx";
import { useSpaces } from "../hooks.ts";
import { ActionButton, Field, Input, Modal, ModalActions, useModalClose } from "../kit.tsx";
import { cleanFolder, FolderField } from "./FolderField.tsx";

function MoveForm({ ns, entry, onMoved }: { ns: string; entry: Entry; onMoved: (to: string) => void }) {
  const close = useModalClose();
  const space = useSpaces().find((s) => s.spaceId === ns);
  const [name, setName] = useState(baseName(entry.path));
  const [folder, setFolder] = useState(parentOf(entry.path));
  const clean = name.trim().normalize("NFC");
  const problem = nameProblem(clean);
  const dir = cleanFolder(folder);
  const wrong = dir === "" ? null : pathProblem(dir);
  const to = joinPath(dir, clean);
  const save = async () => {
    if ((await isProtectedPath(ns, to)) || (await isProtectedPath(ns, entry.path))) {
      if (!(await confirm("Change a protected file?", `This file can make tools run code. Changing it asks for ${unlockName()}.`, "Continue", true))) return;
    }
    await commitOne(ns, moveChange(entry, to), "web move");
    toast(dir === parentOf(entry.path) ? "Renamed." : "Moved.", "success");
    close();
    onMoved(to);
  };
  return (
    <form className="flex flex-col gap-4" onSubmit={(e) => e.preventDefault()}>
      <Field label="Name" error={problem ? ruleText(problem, "name") : null}>
        <Input value={name} onChange={(e) => setName(e.currentTarget.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} />
      </Field>
      <FolderField
        ns={ns}
        value={folder}
        onChange={setFolder}
        error={wrong ? ruleText(wrong, "path") : null}
        hint={
          <>
            Leave it empty for <RemoteText text={space?.name ?? "your linked folder"} /> itself. A new name makes a new folder.
          </>
        }
      />
      <ModalActions className="mt-1">
        <ActionButton type="submit" variant="default" onClick={save} disabled={!!problem || !!wrong || to === entry.path}>
          Save
        </ActionButton>
      </ModalActions>
    </form>
  );
}

/** Another name, another folder, or both. `onMoved` gets the file's new path. */
export function MoveSheet({ ns, entry, onClose, onMoved }: { ns: string; entry: Entry; onClose: () => void; onMoved: (to: string) => void }) {
  return (
    <Modal title="Rename or move" onClose={onClose}>
      <MoveForm ns={ns} entry={entry} onMoved={onMoved} />
    </Modal>
  );
}
