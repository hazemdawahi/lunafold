import { useState } from "preact/hooks";
import type { BringBackRequest, SessionSummary } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { app, toast } from "../../state/app.ts";
import { canRetry, sessionTitle } from "../../state/sessions.ts";
import { choose, confirm } from "../dialogs.tsx";
import { ActionButton, Icon, Sheet } from "../kit.tsx";
import { navigate } from "../router.ts";

// Cancel, switch to laptop, retry, rename, archive, resume and purge (files-api.md §10.2, §10.5, §10.7).

export function isTurnRunning(s: Pick<SessionSummary, "state">): boolean {
  return s.state === "running" || s.state === "awaiting_permission";
}

export async function cancelTurn(id: string): Promise<void> {
  const res = await sessionsApi.cancel(id);
  toast(res.sent ? "Stopping the reply…" : "No reply is running.");
}

type SwitchWhen = NonNullable<BringBackRequest["when"]>;

async function sendSwitch(id: string, when: SwitchWhen): Promise<void> {
  const res = await sessionsApi.bringBack(id, when);
  if ("changed" in res && res.changed === false) toast("This session is not on the cloud machine.");
  else if ("session" in res && res.session.switchAtTurnEnd === true) toast("Moving to your laptop when this reply ends.", "success");
  else toast("Switching to your laptop…", "success");
}

/**
 * "Switch to laptop" for a session that stays on the cloud machine (modes.md §4.1, D-129). An idle session asks once
 * and sends `turn_end`, so a reply that started meanwhile is not cut. A busy one offers both timings.
 */
export async function switchToLaptop(s: SessionSummary): Promise<void> {
  if (!isTurnRunning(s)) {
    if (await confirm("Switch to your laptop?", "The session moves from the cloud machine to your laptop.", "Switch")) await sendSwitch(s.sessionId, "turn_end");
    return;
  }
  const when = await choose<SwitchWhen>(
    "Switch to your laptop?",
    "The session is working on the cloud machine. It can move when this reply ends, or the reply stops on the cloud machine now and continues on your laptop.",
    [
      { id: "turn_end", label: "Switch when this reply ends", kind: "primary" },
      { id: "now", label: "Stop and switch now" },
    ],
  );
  if (when !== null) await sendSwitch(s.sessionId, when);
}

/** While a switch waits for the reply to end: cut the reply and switch now. */
export async function switchNow(s: SessionSummary): Promise<void> {
  if (await confirm("Stop and switch now?", "The reply stops on the cloud machine and continues on your laptop.", "Stop and switch now")) await sendSwitch(s.sessionId, "now");
}

export async function retrySession(id: string): Promise<void> {
  await sessionsApi.retry(id);
  toast("Trying again…", "success");
}

function keepSummary(s: SessionSummary): void {
  app.set((st) => ({ sessions: { ...st.sessions, [s.sessionId]: s } }));
}

export function SessionMenu({ s, onClose }: { s: SessionSummary; onClose(): void }) {
  const [title, setTitle] = useState(s.title ?? "");
  const [renaming, setRenaming] = useState(false);

  const rename = async () => {
    const t = title.trim();
    keepSummary(await sessionsApi.patch(s.sessionId, { title: t ? t.slice(0, 200) : null }));
    setRenaming(false);
    onClose();
  };
  const archive = async () => {
    keepSummary(await sessionsApi.patch(s.sessionId, { archived: !s.archived }));
    toast(s.archived ? "Moved back to the session list." : "Archived.");
    onClose();
  };
  const resume = async () => {
    const res = await sessionsApi.resume(s.sessionId);
    keepSummary(res.session);
    toast(res.uploadRequested ? "Asked your laptop for this session's state." : "The session can run here now.", "success");
    onClose();
  };
  const purge = async () => {
    const ok = await confirm(
      "Delete this session for good?",
      `“${sessionTitle(s)}”, its events and its agent files are removed from Lunafold and cannot be restored.`,
      "Delete forever",
      true,
    );
    if (!ok) return;
    await withStepUp(() => sessionsApi.purge(s.sessionId), { reason: "Delete a session for good" });
    app.set((st) => {
      const next = { ...st.sessions };
      delete next[s.sessionId];
      return { sessions: next };
    });
    onClose();
    navigate("#/");
  };

  return (
    <Sheet title="Session" onClose={onClose}>
      {renaming ? (
        <form
          onSubmit={(e) => {
            e.preventDefault();
          }}
        >
          <label class="field">
            <span>Title</span>
            <input value={title} maxLength={200} onInput={(e) => setTitle(e.currentTarget.value)} placeholder="Empty restores the agent's title" />
          </label>
          <ActionButton class="btn primary block" onClick={rename}>
            Save title
          </ActionButton>
        </form>
      ) : (
        <div class="actions">
          {s.canSwitchToLaptop === true ? (
            <ActionButton class="btn block" onClick={() => switchToLaptop(s).then(onClose)}>
              <Icon name="laptop" size={18} /> Switch to laptop
            </ActionButton>
          ) : null}
          {canRetry(s) ? (
            <ActionButton class="btn block" onClick={() => retrySession(s.sessionId).then(onClose)}>
              <Icon name="refresh" size={18} /> Retry
            </ActionButton>
          ) : null}
          <button class="btn block" onClick={() => setRenaming(true)}>
            <Icon name="edit" size={18} /> Rename
          </button>
          <ActionButton class="btn block" onClick={archive}>
            {s.archived ? "Unarchive" : "Archive"}
          </ActionButton>
          {!s.pinned ? (
            <ActionButton
              class="btn block"
              onClick={() =>
                resume().catch((e: unknown) => {
                  if (isApiError(e, "state_unavailable")) toast("The laptop that has this session is offline.", "error");
                  else throw e;
                })
              }
            >
              Resume here
            </ActionButton>
          ) : null}
          <ActionButton class="btn block danger" onClick={purge}>
            <Icon name="trash" size={18} /> Delete forever
          </ActionButton>
        </div>
      )}
    </Sheet>
  );
}
