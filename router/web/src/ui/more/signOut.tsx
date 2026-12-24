import { baseName } from "../../files/paths.ts";
import { drafts, forgetRecords } from "../../files/records.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { leave } from "../../state/app.ts";
import { confirm } from "../dialogs.tsx";

/** So many files are named; the rest are counted. */
const NAMES_MAX = 3;

/** "notes.md, plan.md and 2 more". */
export function draftNames(paths: readonly string[]): string {
  const names = paths.slice(0, NAMES_MAX).map(baseName);
  const last = paths.length > NAMES_MAX ? `${paths.length - NAMES_MAX} more` : names.pop();
  return names.length > 0 ? `${names.join(", ")} and ${last}` : (last ?? "");
}

/**
 * Signs this browser out, once the owner has said yes. Changes to a file that were never saved are nowhere but here: they
 * are named first, and go with the sign-out, so that whoever opens this browser next does not find them.
 */
export async function signOut(): Promise<void> {
  // A browser that keeps nothing (private mode) has none.
  const unsaved = (await drafts.list().catch(() => [])).map((d) => d.path);
  const words =
    unsaved.length === 0 ? (
      "You sign in again with your passkey."
    ) : (
      <>
        <RemoteText text={draftNames(unsaved)} className="font-semibold" /> {unsaved.length === 1 ? "has" : "have"} changes that are not saved. They are only on this device, and signing out deletes them.
      </>
    );
  if (!(await confirm("Sign out?", words, "Sign out", unsaved.length > 0))) return;
  await forgetRecords().catch(() => undefined);
  await leave();
}
