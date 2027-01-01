import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { KeyRound } from "lucide-react";
import { D, type GuardConfirmation, type JoinRequest } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { joinsApi } from "../../api/joins.ts";
import { isCancelled } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { relativeTime } from "../../lib/format.ts";
import { escapeRemote, RemoteSentence, RemoteText } from "../../render/remoteText.tsx";
import { noteStepUp, refreshStatus } from "../../state/app.ts";
import { closeJoin, digitsOf, noteJoin, noteMine, noteTyped, sayEnding, systemWords } from "../../state/joining.ts";
import { joins } from "../../state/joins.ts";
import { useHasList } from "../../state/list.ts";
import { commandWord } from "../../state/listCommands.ts";
import { useStore } from "../../state/store.ts";
import { WAIT } from "../../state/words.ts";
import { byFinger } from "../device.ts";
import { useNow, useSettled, useSlow } from "../hooks.ts";
import { ActionButton, Button, Modal, ModalActions } from "../kit.tsx";
import { CommandLine, JoinAsks } from "../more/CopyLine.tsx";
import { cn } from "@/lib/utils";

// A new computer asks to join and shows a number (contracts/auth.md §4.7). The owner types it, and his passkey signs it. The
// card comes by itself over any page; one that he closed is the first thing on Home (home/NeedItem.tsx), with the same field.

const passkeys = () => import("../../auth/passkeys.ts");
type JoinYes = ReturnType<Awaited<ReturnType<typeof passkeys>>["createJoinYes"]>;

/** "A Mac. Type the number it shows.", and what tells it from another computer that asks too, or used the same line. */
function JoinWords({ join }: { join: JoinRequest }) {
  const asking = useStore(joins, (s) => s.list.filter((j) => j.state === "asks").length);
  const now = useNow();
  return (
    <>
      {asking > 1 ? `${asking === 2 ? "Two" : asking} computers ask. ` : null}
      {systemWords(join)}
      {asking > 1 ? `, asked ${relativeTime(join.createdAt, Math.max(now, join.createdAt))}` : null}. Type the number it shows.
      {join.values ? " It also gets the values of your projects." : null}
      {join.lineUsedTwice ? " Another computer used the same line: if yours shows no number, tap Not mine." : null}
    </>
  );
}

/** Turns it away, also while its number is being checked: the hub takes the yes back. */
function NotMine({ join }: { join: JoinRequest }) {
  const { requestId, name } = join;
  const turnAway = async () => {
    // From here on this page says nothing of how the request ends.
    noteTyped(requestId, false);
    if (join.state === "approved") noteMine(requestId, false);
    try {
      await joinsApi.deny(requestId);
    } catch (e) {
      if (isApiError(e, "already_resolved")) throw new Error(`${escapeRemote(name)} is in already. You can remove it on its page.`);
      if (!isApiError(e, "not_found")) {
        if (join.state === "approved") noteMine(requestId, true);
        throw e;
      }
    }
    noteJoin(requestId, null);
  };
  return (
    <ActionButton variant="ghost" className="text-muted-foreground" onClick={turnAway}>
      Not mine
    </ActionButton>
  );
}

/** Three boxes, one field under them: a screen reader and the phone's keypad meet one number. */
function NumberField({ id, name, value, onChange, note, focus }: { id: string; name: string; value: string; onChange: (text: string) => void; note: string; focus: boolean }) {
  const field = useRef<HTMLInputElement>(null);
  // Where there are keys the number is typed at once. A phone raises its keypad with the first tap. A moment later than the
  // card, as a sheet under it still keeps the focus to itself while this one opens.
  useEffect(() => {
    if (!focus || byFinger()) return;
    const t = setTimeout(() => field.current?.focus({ preventScroll: true }));
    return () => clearTimeout(t);
  }, [focus]);
  return (
    <div data-slot="join-number" className="relative w-fit">
      <label htmlFor={id} className="sr-only">
        The number on {escapeRemote(name)}
      </label>
      <input
        ref={field}
        id={id}
        value={value}
        onChange={(e) => onChange(e.currentTarget.value)}
        // The digits are drawn in the boxes: a new one always comes after the last.
        onSelect={({ currentTarget: at }) => at.selectionStart === at.selectionEnd && at.selectionEnd !== at.value.length && at.setSelectionRange(at.value.length, at.value.length)}
        inputMode="numeric"
        pattern="[0-9]*"
        autoComplete="off"
        aria-describedby={note}
        className="absolute -inset-1.5 z-[1] w-[calc(100%+0.75rem)] cursor-text rounded-[22px] bg-transparent text-base text-transparent caret-transparent outline-none selection:bg-transparent selection:text-transparent focus-visible:ring-[3px] focus-visible:ring-ring/60"
      />
      <div aria-hidden="true" className="flex gap-2.5">
        {Array.from({ length: D.joinNumberDigits }, (_, i) => (
          <span key={i} data-slot="join-digit" className="grid h-[76px] w-[66px] place-items-center rounded-2xl border border-foreground/45 bg-(--bar) text-[40px] leading-none font-semibold tabular-nums">
            {value[i]}
          </span>
        ))}
      </div>
    </div>
  );
}

function NumberForm({ join, focus }: { join: JoinRequest; focus: boolean }) {
  const { requestId, name } = join;
  const id = useId();
  const [number, setNumber] = useState("");
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState(join.wrongNumbers ? `That was not the number on ${name}. Type the new one.` : null);
  const slow = useSlow(busy);
  const settled = useSettled(requestId);
  const passkey = useRef<Promise<JoinYes> | null>(null);
  const yes = () => (passkey.current ??= passkeys().then((m) => m.createJoinYes(requestId)));
  // A browser opens the unlock only close to the tap: the code for it is there before, and the text to sign with the last digit.
  const ready = (digits: string) => void yes().then((y) => y.warm(digits)).catch(() => (passkey.current = null));
  useEffect(() => {
    void yes().catch(() => (passkey.current = null));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once, as the card comes
  }, []);
  const whole = number.length === D.joinNumberDigits;

  const type = (text: string) => {
    const digits = digitsOf(text, D.joinNumberDigits);
    if (busy || digits === number) return;
    setNumber(digits);
    setMessage(null);
    noteTyped(requestId, digits !== "");
    if (digits.length === D.joinNumberDigits) ready(digits);
  };

  const letIn = async (e: FormEvent) => {
    e.preventDefault();
    if (!whole || busy || !settled) return;
    setBusy(true);
    setMessage(null);
    noteMine(requestId, true);
    try {
      const answered = await (await yes()).run(number);
      noteStepUp(null);
      noteJoin(requestId, answered);
    } catch (e) {
      noteMine(requestId, false);
      if (isApiError(e, "invalid_state", "already_resolved", "expired", "not_found")) {
        // It is over, or another page has answered: one line, and the hub's list says what there is now. One that still
        // asks got the yes too late, and may show a new number since: this field is empty again, and nothing has ended.
        noteTyped(requestId, false);
        if (e.details.state === "asks") setMessage("That came too late. Type the number it shows now.");
        else sayEnding({ how: isApiError(e, "expired") ? "stopped" : "elsewhere", name, deviceId: null });
        setNumber("");
        await refreshStatus().catch(() => undefined);
      } else {
        setMessage(isCancelled(e) ? "Cancelled. Tap again to confirm." : describeError(e));
        ready(number);
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <form onSubmit={(e) => void letIn(e)} data-slot="join-form" className="flex min-w-0 flex-col gap-4">
      <p id={`${id}-note`} role="status" className="type-quiet text-pretty [overflow-wrap:anywhere]">
        {busy && slow ? WAIT.unlock(unlockName()) : message ? <RemoteSentence text={message} /> : <JoinWords join={join} />}
      </p>
      <NumberField id={id} name={name} value={number} onChange={type} note={`${id}-note`} focus={focus} />
      <ModalActions className={cn("mt-1", !settled && "pointer-events-none")}>
        <Button type="submit" busy={busy} disabled={!whole} className="whitespace-normal">
          <KeyRound aria-hidden="true" className="size-[18px]" />
          Let it in with {unlockName()}
        </Button>
        <NotMine join={join} />
      </ModalActions>
    </form>
  );
}

/**
 * The field and the answers. A new number, after a wrong one or a time that ran out, is a new field. With a list of machines the yes
 * is given on a computer (more/CopyLine.tsx).
 */
export function JoinAnswer({ join, focus = false }: { join: JoinRequest; /** The card is all there is to do now: the field has the focus. */ focus?: boolean }) {
  if (useHasList()) return <JoinAsks className="mt-1.5" />;
  return <NumberForm key={`${join.requestId} ${join.wrongNumbers ?? 0} ${join.expiresAt}`} join={join} focus={focus} />;
}

/**
 * The card over the page: it asks, and then waits until the computer has checked the number. Its Close button leaves it for Home. With
 * a list of machines nothing comes over the page: Home and the sheet that adds machines say who asks.
 */
export function JoinCard({ join }: { join: JoinRequest }) {
  const asks = join.state === "asks";
  const settled = useSettled(join.state);
  if (useHasList()) return null;
  return (
    <Modal
      slot="join-card"
      label={`Add ${escapeRemote(join.name)}?`}
      title={
        <span className="[overflow-wrap:anywhere]">
          Add <RemoteText text={join.name} />?
        </span>
      }
      onClose={() => closeJoin(join.requestId)}
      className="md:max-w-[448px]"
    >
      {asks ? (
        <JoinAnswer join={join} focus />
      ) : (
        <>
          <p role="status" className="flex items-center gap-3 type-read">
            <span aria-hidden="true" className="spinner" />
            <span className="[overflow-wrap:anywhere]">
              <RemoteText text={join.name} /> is checking the number.
            </span>
          </p>
          <ModalActions className={settled ? undefined : "pointer-events-none"}>
            <NotMine join={join} />
          </ModalActions>
        </>
      )}
    </Modal>
  );
}

/**
 * What the hub holds back, with a list of machines (contracts/auth.md §13): both answers as commands, the safe one (`back`) first. In
 * this file since Home asks for it as seldom as for a computer that joins: one download has both.
 */
export function HeldAnswers({ g, on = "one of your computers", back, onward }: { g?: GuardConfirmation; on?: string; back: string; onward: string }) {
  const id = g ? commandWord(g.confirmationId) : "";
  if (id === null) return null;
  return (
    <div data-slot="held-answers" className="mt-3 flex flex-col gap-2.5">
      <CommandLine label={`${back}: command`} where={`${back}: on ${on}`} text={`lunafold sync reject ${id}`.trim()} />
      <CommandLine label={`${onward}: command`} where={`${onward}: on ${on}`} text={`lunafold sync confirm ${id}`.trim()} />
    </div>
  );
}
