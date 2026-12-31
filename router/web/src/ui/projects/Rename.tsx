import { useState } from "react";
import { baseName } from "../../files/paths.ts";
import { app } from "../../state/app.ts";
import { hasList } from "../../state/list.ts";
import { optimistic } from "../../state/optimistic.ts";
import { renameProject, type ProjectView } from "../../state/projects.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { Button, Field, Input, Modal, ModalActions, useModalClose } from "../kit.tsx";

/** Only a project the hub knows has a name of its own to give, and with a list of machines the page gives none. */
export const canRename = (p: ProjectView): boolean => !hasList(app.get().status) && p.hubId !== null && p.root !== "";

/** The new name shows at once, and the old one is back when the hub refuses it (state/optimistic.ts). */
function rename(p: ProjectView, name: string | null): Promise<boolean> {
  const show = (to: string) =>
    app.set((s) => {
      const list = s.projects[p.spaceId];
      return list ? { projects: { ...s.projects, [p.spaceId]: list.map((x) => (x.projectId === p.hubId ? { ...x, name: to } : x)) } } : {};
    });
  return optimistic(
    () => {
      show(name ?? baseName(p.root));
      return () => show(p.name);
    },
    () => renameProject(p, name),
    "Not renamed.",
  );
}

const NAME_MAX = 64;

function RenameForm({ p }: { p: ProjectView }) {
  const close = useModalClose();
  const [name, setName] = useState(p.name);
  const folder = baseName(p.root);
  const clean = name.trim();
  const save = () => {
    close();
    // Its folder's own name is no name of the owner's: the project follows the folder again.
    if (clean !== p.name) void rename(p, clean === "" || clean === folder ? null : clean);
  };
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        save();
      }}
    >
      <Field
        label="Name"
        hint={
          <>
            Leave it empty to use the folder’s name, <RemoteText text={folder} />. The folder itself keeps its name.
          </>
        }
      >
        <Input autoFocus value={name} maxLength={NAME_MAX} onChange={(e) => setName(e.currentTarget.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} />
      </Field>
      <ModalActions>
        <Button type="submit">Save</Button>
      </ModalActions>
    </form>
  );
}

/** The sheet that gives a project another name. */
export function RenameSheet({ p, onClose }: { p: ProjectView; onClose: () => void }) {
  return (
    <Modal title="Rename this project" onClose={onClose}>
      <RenameForm p={p} />
    </Modal>
  );
}
