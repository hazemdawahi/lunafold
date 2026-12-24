import { useEffect, useId, useRef, useState } from "react";
import { Archive, ArchiveRestore, Laptop, Pencil, Play, RefreshCw, Trash2, type LucideIcon } from "lucide-react";
import type { BringBackRequest, SessionSummary } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { canRetry, movesAtTurnEnd, sessionTitle } from "../../state/sessions.ts";
import { choose, confirm } from "../dialogs.tsx";
import { ActionButton, Button, Field, Input, Modal, ModalActions, reportError, Spinner } from "../kit.tsx";
import { navigate } from "../router.ts";
import { cn } from "@/lib/utils";

// Cancel, switch to laptop, retry, rename, archive, resume and purge (files-api.md §10.2, §10.5, §10.7).

export function isTurnRunning(s: SessionSummary): boolean {
  return s.state === "running" || s.state === "awaiting_permission" || movesAtTurnEnd(s);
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

/**
 * One action of the session menu: a row that says what it is called and, under that, what it does. The action runs
 * once at a time. While it runs, or while the question it asks is open, the row is busy and not disabled: a disabled
 * button would lose the focus, and with it the place a dialog gives the focus back to.
 */
function MenuAction({ icon: Icon, label, hint, danger = false, onClick }: { icon: LucideIcon; label: string; hint: string; danger?: boolean; onClick: () => Promise<unknown> | unknown }) {
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  useEffect(() => () => void (mounted.current = false), []);
  const hintId = useId();
  const run = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await onClick();
    } catch (e) {
      reportError(e);
    } finally {
      if (mounted.current) setBusy(false);
    }
  };
  return (
    <button
      type="button"
      data-slot="menu-action"
      // The row's name is its first line; the second line describes it.
      aria-label={label}
      aria-describedby={hintId}
      aria-busy={busy}
      aria-disabled={busy || undefined}
      onClick={() => void run()}
      className="flex min-h-14 w-full items-center gap-3 rounded-xl px-2.5 py-2 text-left transition-colors outline-none hover:bg-accent/70 focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-disabled:cursor-default aria-disabled:opacity-60 dark:hover:bg-accent/60"
    >
      <span aria-hidden="true" className={cn("grid size-9 shrink-0 place-items-center rounded-lg border", danger ? "border-destructive/35 bg-destructive/10 text-destructive" : "bg-muted/70 text-muted-foreground")}>
        {busy ? <Spinner label="Working" /> : <Icon className="size-[18px]" />}
      </span>
      <span className="min-w-0 flex-1">
        <span className={cn("block text-[15px] leading-5 font-medium", danger && "text-destructive")}>{label}</span>
        <span id={hintId} className="mt-0.5 block text-[13px] leading-[1.35] text-muted-foreground">
          {hint}
        </span>
      </span>
    </button>
  );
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
    toast(res.uploadRequested ? "Asked your laptop for this session's state." : "Ready. Send a prompt to go on.", "success");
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
    <Modal
      title="Session"
      description={
        <span className="line-clamp-2 [overflow-wrap:anywhere]">
          <RemoteText text={sessionTitle(s)} />
        </span>
      }
      onClose={onClose}
    >
      {renaming ? (
        <form
          onSubmit={(e) => {
            e.preventDefault();
          }}
        >
          <Field label="Title" hint="Leave it empty to go back to the agent's title.">
            <Input autoFocus value={title} maxLength={200} onChange={(e) => setTitle(e.currentTarget.value)} />
          </Field>
          <ModalActions>
            <ActionButton variant="default" type="submit" onClick={rename}>
              Save title
            </ActionButton>
            <Button type="button" variant="outline" onClick={() => setRenaming(false)}>
              Back
            </Button>
          </ModalActions>
        </form>
      ) : (
        <div data-slot="session-menu" className="-mx-2.5 flex flex-col gap-0.5">
          {s.canSwitchToLaptop === true ? (
            <MenuAction icon={Laptop} label="Switch to laptop" hint="Moves this session from the cloud machine to your laptop." onClick={() => switchToLaptop(s).then(onClose)} />
          ) : null}
          {canRetry(s) ? <MenuAction icon={RefreshCw} label="Retry" hint="Clears the error or the pause and tries again." onClick={() => retrySession(s.sessionId).then(onClose)} /> : null}
          <MenuAction icon={Pencil} label="Rename" hint="Give this session a title of your own." onClick={() => setRenaming(true)} />
          {s.archived ? (
            <MenuAction icon={ArchiveRestore} label="Unarchive" hint="Puts it back in the list of sessions." onClick={archive} />
          ) : (
            <MenuAction icon={Archive} label="Archive" hint="Takes it out of the list. You find it again under Archived." onClick={archive} />
          )}
          {!s.pinned ? (
            <MenuAction
              icon={Play}
              label="Resume here"
              hint="Gets this past session ready to continue. Nothing runs until you send a prompt."
              onClick={() =>
                resume().catch((e: unknown) => {
                  if (isApiError(e, "state_unavailable")) toast("The laptop that has this session is offline.", "error");
                  else throw e;
                })
              }
            />
          ) : null}
          <div role="separator" className="mx-2.5 my-1.5 h-px bg-border" />
          <MenuAction danger icon={Trash2} label="Delete forever" hint="Removes the session, its events and its agent files. This cannot be undone." onClick={purge} />
        </div>
      )}
    </Modal>
  );
}
