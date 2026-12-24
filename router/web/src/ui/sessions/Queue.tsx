import { useRef } from "react";
import { Pencil, X } from "lucide-react";
import type { QueuedPrompt } from "../../contract.ts";
import { Escaped, escapeRemote } from "../../render/remoteText.tsx";
import { loadPicture } from "../../state/pictures.ts";
import { boxOf, giveBack, unqueue, type Arranged, type Outgoing } from "../../state/outbox.ts";
import { promptPreview } from "../../state/prompt.ts";
import { cancelTurn } from "../../state/sessionActions.ts";
import { hasMouse } from "../device.ts";
import { useFocusKept } from "../focus.ts";
import { ActionButton } from "../kit.tsx";

// The prompts that wait for the reply to end (files-api.md §10.6), as lines over your words. The first one can go now:
// that ends the reply, and the hub runs the next prompt after it. Edit takes one back into the box.

const PICTURE = /^lunafold-blob:([0-9a-f]{64})$/;

const words = () => document.querySelector<HTMLElement>('[data-slot="composer"] textarea');

/** Takes a waiting prompt back into the box: its words over what is typed, its pictures among the others. */
async function edit(sessionId: string, q: QueuedPrompt, own: Outgoing | null): Promise<void> {
  if (!(await unqueue(sessionId, q.promptId, own))) return;
  const pictures = q.content.flatMap((b) => (b.type === "image" ? [{ sha256: PICTURE.exec(b.uri)?.[1] ?? "", mimeType: b.mimeType }] : [])).filter((p) => p.sha256 !== "");
  boxOf(sessionId).attachments.addStored(pictures, (sha256, mimeType) => loadPicture({ sessionId, uri: `lunafold-blob:${sha256}`, mimeType }));
  giveBack(sessionId, q.content.flatMap((b) => (b.type === "text" ? [b.text] : [])).join("\n\n"));
  words()?.focus();
}

export function QueueRows({
  sessionId,
  rows,
  running,
  turn,
}: {
  sessionId: string;
  rows: Arranged["queue"];
  /** A reply is running: the first one waits for it. */
  running: boolean;
  /** The turn that runs, for "Send now". */
  turn: string | null;
}) {
  // A row goes with its buttons. The keyboard goes on in the one that takes its place, and after the last one in the
  // words. Without a mouse those would raise the keyboard of a phone: there it goes on in the box around them.
  const pressed = useRef(0);
  const part = useFocusKept<HTMLDivElement>((el) => {
    const left = [...el.querySelectorAll<HTMLElement>(".queue-row")].filter((row) => row.querySelector("button"));
    return left[Math.min(pressed.current, left.length - 1)]?.querySelector("button") ?? (hasMouse() ? words() : null);
  });
  return (
    <div ref={part} className="contents">
      {rows.length === 0 ? null : (
        <div data-slot="queue" role="group" aria-label="Queued prompts" className="queue-rows">
          {rows.map(({ key, item, own }, i) => {
            const text = (item ? promptPreview(item.content) : (own?.text ?? "").trim().split("\n")[0]!) || (own && !item ? own.attachments.list.map((a) => a.name).join(", ") : "");
            const there = item !== null && item.state !== "delivering";
            const named = escapeRemote(text);
            return (
              <div key={key} data-slot="queue-item" className="queue-row" onClickCapture={() => void (pressed.current = i)}>
                <span title={text}>
                  <Escaped text={text} />
                </span>
                {there ? (
                  <>
                    {i === 0 && running ? (
                      <ActionButton className="queue-word" onClick={() => cancelTurn(sessionId, turn)}>
                        Send now
                      </ActionButton>
                    ) : null}
                    <ActionButton className="foot-button" label={`Edit: ${named}`} onClick={() => edit(sessionId, item, own)}>
                      <Pencil aria-hidden="true" className="size-[18px]" strokeWidth={1.8} />
                    </ActionButton>
                    <ActionButton className="foot-button -ml-1.5" label={`Remove from queue: ${named}`} onClick={() => unqueue(sessionId, item.promptId, own)}>
                      <X aria-hidden="true" className="size-[19px]" strokeWidth={1.8} />
                    </ActionButton>
                  </>
                ) : (
                  <span className="queue-state">sending…</span>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
