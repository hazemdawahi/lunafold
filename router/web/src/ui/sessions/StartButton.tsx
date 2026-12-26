import { useImperativeHandle, useState, type RefObject } from "react";
import type { SessionSummary } from "../../contract.ts";
import { stepUpFresh } from "../../auth/stepUp.ts";
import type { Machine } from "../../state/machines.ts";
import { startThenSend } from "../../state/startThenSend.ts";
import { reportError } from "../kit.tsx";
import { sendPower } from "../machines/power.ts";
import { useUnlock } from "../shared/useUnlock.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { cn } from "@/lib/utils";

/**
 * In the place of Send while the session's server is off: one tap and the owner's unlock start the server and send what is
 * in the box (state/startThenSend.ts). The box is held until the server starts, and is as it was when the start is refused.
 */
export function StartButton({
  session,
  server,
  words,
  off,
  settled,
  after,
  press,
  onStarting,
  onSent,
}: {
  session: SessionSummary;
  server: Machine;
  words: string;
  /** There is nothing to send, or it cannot be sent. */
  off: boolean;
  settled: boolean;
  /** The key of the chat's last block. */
  after: string | null;
  /** What a submit of the box does, by the button or by a key. */
  press: RefObject<(() => void) | null>;
  onStarting: (on: boolean) => void;
  onSent?: (() => void) | undefined;
}) {
  /** Its words of the tap, while that is on its way. */
  const [busy, setBusy] = useState<string | null>(null);
  const { confirm } = useUnlock(`Start ${escapeRemote(server.name)}`);
  const start = async () => {
    setBusy(words);
    onStarting(true);
    try {
      const unlock = () => (stepUpFresh() ? Promise.resolve() : confirm());
      await startThenSend(session, { unlock, start: () => sendPower(server, { words, action: "start" }, confirm) }, after);
      onSent?.();
    } catch (e) {
      reportError(e);
    } finally {
      setBusy(null);
      onStarting(false);
    }
  };
  useImperativeHandle(press, () => () => void start());
  return (
    <button type="submit" className={cn("send-button start-button", !settled && "pointer-events-none")} disabled={off && !busy} aria-busy={busy !== null || undefined} aria-disabled={busy !== null || undefined}>
      {busy ?? words}
    </button>
  );
}
