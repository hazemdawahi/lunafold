import { useState } from "react";
import { Archive, ArchiveRestore, Pencil, RefreshCw, Trash2 } from "lucide-react";
import type { SessionSummary } from "../../contract.ts";
import { archiveSession, purgeSession, renameSession, retrySession } from "../../state/sessionActions.ts";
import { canRetry, sessionTitle } from "../../state/sessions.ts";
import { confirm } from "../dialogs.tsx";
import { Button, Field, Input, ModalActions, useModalClose } from "../kit.tsx";
import { navigate } from "../router.ts";
import { MenuRow, MenuRule } from "../shared/MenuRow.tsx";

// What the session's menu holds (SessionHeader.tsx): retry, rename, archive and delete (files-api.md §10.2, §10.5). Where
// a session runs is the machine in its bar, one tap away. What the actions do is in state/sessionActions.ts.

/** Deletes for good after a question and the unlock; false when the answer is no: the menu stays as it was. */
async function purge(s: SessionSummary): Promise<boolean> {
  const ok = await confirm(
    "Delete this session for good?",
    `“${sessionTitle(s)}”, its events and its agent files are removed from Lunafold and cannot be restored.`,
    "Delete forever",
    true,
  );
  if (!ok) return false;
  await purgeSession(s);
  navigate("#/");
  return true;
}

export function SessionMenuRows({ s, onRename }: { s: SessionSummary; onRename: () => void }) {
  // The rows are the ones it opened with: none turns into another under the finger while the menu goes.
  const [{ archived, retry }] = useState(() => ({ archived: s.archived, retry: canRetry(s) }));
  return (
    <>
      {retry ? (
        <MenuRow icon={RefreshCw} waits hint="Clears the error or the pause and tries again." onClick={() => retrySession(s.sessionId)}>
          Retry
        </MenuRow>
      ) : null}
      <MenuRow icon={Pencil} opens onClick={onRename}>
        Rename
      </MenuRow>
      {archived ? (
        <MenuRow icon={ArchiveRestore} hint="Puts it back in the list of sessions." onClick={() => archiveSession(s, false)}>
          Unarchive
        </MenuRow>
      ) : (
        <MenuRow icon={Archive} hint="Takes it out of the list. Projects has it under Archived sessions." onClick={() => archiveSession(s, true)}>
          Archive
        </MenuRow>
      )}
      <MenuRule />
      <MenuRow icon={Trash2} danger waits hint="This cannot be undone." onClick={() => purge(s)}>
        Delete forever
      </MenuRow>
    </>
  );
}

/** The new title shows at once, and the old one is back, with one line, when the hub refuses it. */
export function RenameForm({ s }: { s: SessionSummary }) {
  const close = useModalClose();
  const [title, setTitle] = useState(s.title ?? "");
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        close();
        if (title.trim() !== (s.title ?? "")) void renameSession(s, title);
      }}
    >
      <Field label="Title" hint="Leave it empty to go back to the agent's title.">
        <Input autoFocus value={title} maxLength={200} onChange={(e) => setTitle(e.currentTarget.value)} />
      </Field>
      <ModalActions>
        <Button type="submit">Save</Button>
      </ModalActions>
    </form>
  );
}
