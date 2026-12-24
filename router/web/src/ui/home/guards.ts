import type { GuardConfirmation } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { statusApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { app, refreshStatus, toast } from "../../state/app.ts";
import { optimistic } from "../../state/optimistic.ts";
import { confirm } from "../dialogs.tsx";

// A large delete or change that the hub holds until the owner has chosen (files-api.md §8.8, state.md §9). Putting the
// files back needs nothing more and shows at once; letting it happen everywhere asks once and then for the unlock
// (auth.md §4.4). Not every held change deletes: one that wrote over many files, or over what another machine had just
// changed, is no disaster, and its words say what it is.

export interface HeldChoice {
  /** "412 of 3,120 files"; null where the hub does not say how many. */
  count: string | null;
  /** The two answers. */
  back: string;
  onward: string;
  deletes: boolean;
}

export function heldChoice(g: GuardConfirmation): HeldChoice {
  const deletes = g.deleteCount > 0;
  const n = deletes ? g.deleteCount : (g.changeCount ?? 0);
  return {
    count: n > 0 ? `${n.toLocaleString()} of ${g.trackedCount.toLocaleString()} files` : null,
    ...(deletes ? { back: "Restore the files", onward: "Delete everywhere" } : { back: "Put the files back", onward: "Keep the changes" }),
    deletes,
  };
}

/** Takes a held change off the page; what comes back puts it there again. */
function takeGuard(id: string): () => void {
  const before = app.get().status?.guards;
  if (!before) return () => undefined;
  app.set((s) => (s.status ? { status: { ...s.status, guards: s.status.guards.filter((g) => g.confirmationId !== id) } } : {}));
  return () => app.set((s) => (s.status ? { status: { ...s.status, guards: before } } : {}));
}

/** Lets it happen on every machine. */
export async function goOnEverywhere(g: GuardConfirmation): Promise<void> {
  const { count, onward, deletes } = heldChoice(g);
  const ok = deletes
    ? await confirm("Delete them everywhere?", `${count} are deleted or changed on every machine. For a while you can bring them back: a folder has them under “Deleted here”.`, onward, true)
    : await confirm("Change them on every machine?", `${count ? `${count} are` : "They are"} changed on every machine. Each keeps the version it had for a while.`, onward);
  if (!ok) return;
  try {
    await withStepUp(() => statusApi.confirmGuard(g.confirmationId), { reason: deletes ? "Confirm a large delete" : "Confirm a large change" });
    toast("Done on every machine.", "success");
  } catch (e) {
    if (isApiError(e, "already_resolved")) toast("This was settled already.");
    else if (isApiError(e, "expired")) toast("Too late: the files stay as they were.", "error");
    else if (isApiError(e, "conflict")) toast(`The files changed meanwhile, so nothing was ${deletes ? "deleted" : "changed"}.`, "error");
    else throw e;
  }
  await refreshStatus().catch(() => undefined);
}

/** Leaves the files as every other machine has them. False when the hub did not do it: the question is back. */
export async function putBack(g: GuardConfirmation): Promise<boolean> {
  const { deletes } = heldChoice(g);
  const reject = async () => {
    try {
      await statusApi.rejectGuard(g.confirmationId);
      toast(deletes ? "The files are being restored." : "The files are being put back.", "success");
    } catch (e) {
      if (isApiError(e, "already_resolved")) toast("This was settled already.");
      else throw e;
    }
  };
  const done = await optimistic(() => takeGuard(g.confirmationId), reject, deletes ? "Not restored." : "Not put back.");
  await refreshStatus().catch(() => undefined);
  return done;
}
