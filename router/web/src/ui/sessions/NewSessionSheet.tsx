import { useEffect, useState } from "react";
import type { SessionRequest } from "../../contract.ts";
import { type NewSessionAt, openNewSession, toast } from "../../state/app.ts";
import { draftAgain } from "../../state/startDraft.ts";
import { browserStarter } from "../../state/starting.ts";
import { useStore } from "../../state/store.ts";
import { useMachines } from "../../state/machines.ts";
import { trustTitle } from "../../state/trustCard.ts";
import { WAIT } from "../../state/words.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { useSpaces } from "../hooks.ts";
import { ActionButton, Modal, ModalActions, useModalClose } from "../kit.tsx";
import { href, navigate } from "../router.ts";
import { NewSession } from "./NewSession.tsx";
import { TrustAsk } from "./ValuesLine.tsx";

// What the shell shows over any screen (shell/AppShell.tsx): New session, which fills the page (NewSession.tsx), or with
// `asked` the question of a start that was left and waits for its folder's trust (files-api.md §10.3, D-344), as a sheet
// over the page the owner is on. A start that asks nothing, as after Retry, shows nothing and opens its session.

const NOWHERE: NewSessionAt = { spaceId: null, cwd: null };

export function NewSessionSheet({ onClose, at = NOWHERE, asked }: { onClose(): void; /** The folder a screen asked for (openNewSession). */ at?: NewSessionAt; asked?: SessionRequest }) {
  // The sidebar beside New session can ask for the next one while a session starts: each has a page of its own here.
  const [nth, setNth] = useState(0);
  return asked ? <Asked request={asked} onClose={onClose} /> : <NewSession key={nth} at={at} next={nth > 0} onNext={() => setNth(nth + 1)} onClose={onClose} />;
}

/** The question by itself. After the tap the session opens as soon as it is there. */
function Asked({ request, onClose }: { request: SessionRequest; onClose: () => void }) {
  const [starter] = useState(() => browserStarter(request));
  const now = useStore(starter.store, (s) => s.now);
  const spaces = useSpaces();
  const machines = useMachines();
  // The card stays while the session begins, so that nothing in the sheet moves under the finger.
  const [card, setCard] = useState(request.trust ?? null);
  if (now.step === "trust" && now.card !== card) setCard(now.card);
  useEffect(() => () => starter.leave(), [starter]);
  useEffect(() => {
    if (now.step === "created") navigate(href(["s", now.sessionId]));
    // Answered on another screen, taken back or failed: there is nothing to ask any more.
    if (now.step !== "form") return;
    if (now.problem) toast(now.problem, "error");
    onClose();
  }, [now, onClose]);
  if (!card) return null;
  const waits = now.step !== "trust";
  return (
    <Modal title={escapeRemote(trustTitle(card, spaces, request.agent, machines))} onClose={onClose}>
      <TrustAsk card={card} agent={request.agent} disabled={waits} look="" trust={(listedAt) => starter.trust(listedAt)} reload={() => starter.read()}>
        {({ words, answers }) => (
          <>
            <div data-slot="trust-card">{waits ? <p role="status">{WAIT.newSession(null)}</p> : words}</div>
            <ModalActions>
              {answers}
              <NotNow disabled={waits} onNot={() => starter.cancel()} request={request} />
            </ModalActions>
          </>
        )}
      </TrustAsk>
    </Modal>
  );
}

/** The start is taken back, and the owner is in New session again with his words, where this page has them. */
function NotNow({ request, disabled, onNot }: { request: SessionRequest; disabled: boolean; onNot: () => Promise<boolean> }) {
  const close = useModalClose();
  return (
    <ActionButton
      variant="outline"
      disabled={disabled}
      onClick={async () => {
        if (!(await onNot())) return;
        if (draftAgain(request.requestId)) openNewSession();
        else close();
      }}
    >
      Not now
    </ActionButton>
  );
}
