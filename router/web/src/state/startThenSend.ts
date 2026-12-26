import { isApiError } from "../api/errors.ts";
import { sessionsApi } from "../api/routes.ts";
import { D } from "../contract.ts";
import { idempotencyKey } from "../lib/ulid.ts";
import { boxOf, inBox, send, type Sendable } from "./outbox.ts";

export interface StartOf {
  /** Asks for the owner's yes, right after his tap. */
  unlock: () => Promise<void>;
  /** Starts the session's server. */
  start: () => Promise<void>;
}

/**
 * "Start and send" (modes.md §8.1): the owner's yes, the start, then what is in the box, which goes like any other message
 * from then on (state/sending.ts). When the yes or the start is refused, nothing is sent and the box keeps it. The message
 * waits at the hub for the server, so nothing here waits for that. A page that is closed while the start is on its way
 * sends the message as it goes, under the same key: the hub takes it once.
 */
export async function startThenSend(session: Sendable, { unlock, start }: StartOf, after: string | null = null): Promise<void> {
  const { sessionId: id, spaceId } = session;
  const b = boxOf(id);
  await unlock();
  const [{ text }, of] = [b.store.get(), inBox(b)];
  // A session that waits with its messages has nothing more to send.
  if (text.trim() === "" && b.attachments.list.length === 0) return start();
  if (b.tried?.of !== of) b.tried = { key: idempotencyKey(), of, content: await b.attachments.finish(text, spaceId ? { spaceId, dir: session.cwd } : null) };
  const { key, content, first } = b.tried;
  const outlives = new TextEncoder().encode(JSON.stringify(content)).length < D.leaveSendMaxBytes;
  // The hub may have it for the agent before this one: it is asked there first, as `send` does.
  const leaves = () => void sessionsApi.prompt(first ?? id, key, content, outlives).catch(() => undefined);
  window.addEventListener("pagehide", leaves);
  const stays = () => window.removeEventListener("pagehide", leaves);
  try {
    await start();
    stays();
  } catch (e) {
    // A page that goes loses its open requests a moment before it hears that it goes.
    if (isApiError(e) && e.status === 0) setTimeout(stays, D.leaveWaitMs);
    else stays();
    throw e;
  }
  void send(session, text, { after, waits: true });
}
