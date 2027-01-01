import { useEffect, useRef, useState, type ReactNode } from "react";
import { KeyRound } from "lucide-react";
import { D } from "../../contract.ts";
import type { ValuesComputer, ValuesView } from "../../../../../contracts/ts/src/values.ts";
import { isApiError } from "../../api/errors.ts";
import { valuesApi } from "../../api/values.ts";
import { unlockName } from "../../auth/unlock.ts";
import { serverClock } from "../../lib/clock.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { noteStepUp } from "../../state/app.ts";
import { useHasList } from "../../state/list.ts";
import { useMachines, type Machine } from "../../state/machines.ts";
import { ActionButton, Button, reportError } from "../kit.tsx";
import { Question } from "../machines/questions.ts";
import { CommandLine } from "../more/CopyLine.tsx";
import { timeWords } from "../more/words.ts";
import { Sentence } from "../shared/Lines.tsx";
import { Section } from "../shared/Section.tsx";
import { useValuesYes, YesButton, YesNotes } from "../shared/ValuesYes.tsx";
import { allowCommand, APART_WORDS, BRING_COMMAND, cannotOpenWords, countLines, elsewhereWords, hereWords, openWords, toCome, type NameOf } from "./words.ts";

// The values on one of the owner's computers (contracts/values.md §10.6): how many projects have theirs, what the others
// wait for, and the one thing he can do about it. Whoever has one computer sees nothing of it.

const holds = (c: ValuesComputer) => (c.heldUntil ?? 0) > serverClock.now();

/** Looks again while something is on its way, each time later, and when the hour of a new place is over. */
function useLooks(c: ValuesComputer | undefined, view: ValuesView | null, reload: () => void): void {
  const looks = useRef(0);
  const coming = c?.waits.some((w) => w.why === "coming") === true;
  useEffect(() => {
    if (!c) return;
    const held = holds(c);
    if (!held && !coming) {
      looks.current = 0;
      return;
    }
    const t = setTimeout(reload, held ? c.heldUntil! - serverClock.now() + 1 : D.webStartReadEveryMs * 2 ** looks.current++);
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `view` is new with each answer of the hub, and `c` is a part of it
  }, [coming, view, reload]);
}

export function ComputerValues({ m, view, reload }: { m: Machine; view: ValuesView | null; reload: () => void }) {
  const machines = useMachines();
  const listed = useHasList();
  const c = view?.computers?.find((x) => x.deviceId === m.id);
  useLooks(c, view, reload);
  const waited = useWaited(c);
  if (!c || c.projects === 0) return null;
  // With one computer there is nothing to say, unless one that went left values that the owner's key opens.
  if (!c.openable && machines.filter((x) => x.kind === "computer").length < 2) return null;
  const nameOf: NameOf = (id) => machines.find((x) => x.id === id)?.name ?? null;
  return (
    <Section title="Values" slot="machine-values">
      <div className="flex min-w-0 flex-col items-start gap-2.5">
        {/* With a list of machines each of its computers has a right to all of them: nothing here is asked (contracts/values.md §12.1). */}
        {listed ? <Lines>{countLines(c, nameOf)}</Lines> : <Waits c={c} m={m} nameOf={nameOf} waited={waited} reload={reload} />}
      </div>
    </Section>
  );
}

const Lines = ({ children }: { children: readonly string[] }) => (
  <div className="flex flex-col gap-0.5 type-read [overflow-wrap:anywhere]">
    {children.map((line) => (
      <p key={line}>
        <Sentence text={line} />
      </p>
    ))}
  </div>
);
const Command = ({ where, text }: { where: ReactNode; text: string }) => <CommandLine label="Command" where={where} text={text} className="w-full max-w-xl" />;

function Waits({ c, m, nameOf, waited, reload }: { c: ValuesComputer; m: Machine; nameOf: NameOf; waited: boolean; reload: () => void }) {
  const missing = toCome(c);
  const some = c.here > 0 ? [hereWords(c)] : [];
  if (missing > 0) {
    if (c.apart) {
      return (
        <>
          <Lines>{[APART_WORDS[c.apart]]}</Lines>
          <Command where={`On ${escapeRemote(m.name)}`} text={BRING_COMMAND} />
        </>
      );
    }
    if (holds(c)) return <Held c={c} m={m} reload={reload} />;
    // It has no key before its own Lunafold is newer.
    if (c.sealKey === null) return <Lines>{[...some, `${missing.toLocaleString()} ${missing === 1 ? "waits" : "wait"} for ${m.name} to update`]}</Lines>;
    if (!c.yes || c.refusedBy?.length) {
      return (
        <>
          <Lines>{[...some, elsewhereWords(missing)]}</Lines>
          <BringWithYes m={m} reload={reload} />
        </>
      );
    }
  }
  const openable = waited || !c.waits.some((w) => w.why === "coming") ? (c.openable ?? 0) : 0;
  return (
    <>
      <Lines>{[...countLines(c, nameOf), ...(openable > 0 ? [openWords(openable, unlockName())] : [])]}</Lines>
      {openable > 0 ? <BringWithKey c={c} nameOf={nameOf} reload={reload} /> : null}
    </>
  );
}

/** Whether the computers that are on had their time to send, before the owner's key is offered (values.md §11.4). */
function useWaited(c: ValuesComputer | undefined): boolean {
  const [waited, setWaited] = useState(false);
  const waits = (c?.openable ?? 0) > 0 && c!.waits.some((w) => w.why === "coming");
  useEffect(() => {
    if (!waits) return setWaited(false);
    const t = setTimeout(() => setWaited(true), D.ownerKeyAfterMs);
    return () => clearTimeout(t);
  }, [waits]);
  return waited;
}

/**
 * The hour of a new place (values.md §10.3). Only another computer can end it: whoever holds the phone has this page. Its
 * other answer, "Remove this computer", stands right under it on the page (MachinePage.tsx).
 */
function Held({ c, m, reload }: { c: ValuesComputer; m: Machine; reload: () => void }) {
  const [asks, setAsks] = useState(false);
  const name = escapeRemote(m.name);
  return (
    <>
      <Lines>{[`Values come at ${timeWords(c.heldUntil!)}. This place is new to your computers.`, "To bring them now, run on another of your computers:"]}</Lines>
      <Command where="On another computer" text={allowCommand(m.name, m.id)} />
      {c.yes ? (
        <Button variant="outline" onClick={() => setAsks(true)}>
          Stop
        </Button>
      ) : null}
      {asks ? (
        <Question
          title={`Stop the values for ${name}?`}
          onClose={() => setAsks(false)}
          action={
            <ActionButton
              variant="danger"
              onClick={async () => {
                try {
                  // One that another device stopped first is what was asked for.
                  await valuesApi.takeBack(c.yes!.yesId).catch((e: unknown) => (isApiError(e, "not_found") ? undefined : Promise.reject(e)));
                } finally {
                  reload();
                }
                setAsks(false);
              }}
            >
              Stop
            </ActionButton>
          }
        >
          {name} stays in, and gets no values from your other computers. You can bring them later on this page.
        </Question>
      ) : null}
    </>
  );
}

/** The owner's yes for a computer that has none, or whose yes another computer could not check (values.md §10.2). */
function BringWithYes({ m, reload }: { m: Machine; reload: () => void }) {
  const yes = useValuesYes(null, m.id);
  return (
    <div>
      <YesButton variant="outline" verb="Bring them" yes={yes} then={async () => reload()} />
      <YesNotes yes={yes} />
    </div>
  );
}

type Opening = ReturnType<(typeof import("../../auth/passkeys.ts"))["createKeyOpening"]>;

/** The owner's own copies, which his passkey opens here (values.md §11.4). */
function BringWithKey({ c, nameOf, reload }: { c: ValuesComputer; nameOf: NameOf; reload: () => void }) {
  const opening = useRef<Opening | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const load = async () => (opening.current ??= (await import("../../auth/passkeys.ts")).createKeyOpening());
  useEffect(() => {
    // There before the tap: a browser runs a passkey only close to one.
    void load().then((o) => o.warm(), () => undefined);
  }, []);
  const press = async () => {
    setBusy(true);
    setMessage(null);
    try {
      const { stepUpAt, opened } = await (await load()).run();
      noteStepUp(stepUpAt);
      const { brought, closed } = opened ? await (await import("../../state/bringValues.ts")).bring(c.deviceId, opened) : { brought: 0, closed: 1 };
      if (brought === 0 && closed > 0) setMessage(cannotOpenWords(c, nameOf));
      reload();
    } catch (e) {
      if ((e as { refused?: boolean }).refused) setMessage("Your browser did not ask you. Tap once more.");
      else reportError(e);
    } finally {
      opening.current?.warm();
      setBusy(false);
    }
  };
  return (
    <div>
      <Button variant="outline" busy={busy} onClick={() => void press()}>
        <KeyRound aria-hidden="true" className="size-[18px]" />
        Bring them
      </Button>
      {message ? (
        <p role="alert" className="mt-2 type-quiet text-pretty">
          <Sentence text={message} />
        </p>
      ) : null}
    </div>
  );
}
