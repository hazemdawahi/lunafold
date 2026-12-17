import { useState } from "preact/hooks";
import type { SessionSummary } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { app, toast } from "../../state/app.ts";
import { canRetry, sessionTitle } from "../../state/sessions.ts";
import { confirm } from "../dialogs.tsx";
import { ActionButton, Icon, Sheet } from "../kit.tsx";
import { navigate } from "../router.ts";

// Cancel, bring back, retry, rename, archive, resume and purge (files-api.md §10.2, §10.5, §10.7).

export function isTurnRunning(s: Pick<SessionSummary, "state">): boolean {
  return s.state === "running" || s.state === "awaiting_permission";
}

export async function cancelTurn(id: string): Promise<void> {
  const res = await sessionsApi.cancel(id);
  toast(res.sent ? "Stopping the turn…" : "No turn is running.");
}

export async function bringBack(s: SessionSummary): Promise<void> {
  if (!(await confirm("Bring back to your laptop?", "The session moves from the cloud machine to your laptop. A running turn is stopped first.", "Bring back"))) return;
  const res = await sessionsApi.bringBack(s.sessionId);
  if ("changed" in res && res.changed === false) toast("This session is not on the cloud machine.");
  else toast("Moving the session to your laptop…", "success");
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
          {s.where === "cloud" ? (
            <ActionButton class="btn block" onClick={() => bringBack(s).then(onClose)}>
              <Icon name="laptop" size={18} /> Bring back to laptop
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
