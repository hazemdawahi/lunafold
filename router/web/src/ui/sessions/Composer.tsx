import { useRef, useState } from "preact/hooks";
import { D, type QueuedPrompt, type SessionDetail } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { promptBytes, promptPreview, promptProblem, textPrompt } from "../../state/prompt.ts";
import { toast } from "../../state/app.ts";
import { Escaped } from "../../render/remoteText.tsx";
import { ActionButton, Icon, reportError, Spinner } from "../kit.tsx";

// Prompt box and queue (files-api.md §10.6, modes.md §7).

export function QueueList({ sessionId, queue }: { sessionId: string; queue: QueuedPrompt[] }) {
  if (queue.length === 0) return null;
  const remove = async (p: QueuedPrompt) => {
    try {
      await sessionsApi.deleteQueued(sessionId, p.promptId);
      toast("Removed from the queue.");
    } catch (e) {
      if (isApiError(e, "invalid_state")) toast("That prompt is already being delivered.");
      else if (isApiError(e, "not_found")) toast("That prompt is no longer queued.");
      else throw e;
    }
  };
  return (
    <div class="queue" aria-label="Queued prompts">
      <div class="small-text muted">
        Queued ({queue.length}/{D.promptQueueMax})
      </div>
      {queue.map((p) => (
        <div class="queue-item" key={p.promptId}>
          <span class="text">
            <Escaped text={promptPreview(p.content)} />
          </span>
          {p.state === "delivering" ? (
            <span class="small-text muted">sending…</span>
          ) : (
            <ActionButton class="icon-btn" label="Remove from queue" onClick={() => remove(p)}>
              <Icon name="x" size={18} />
            </ActionButton>
          )}
        </div>
      ))}
    </div>
  );
}

export function Composer({ sessionId, detail }: { sessionId: string; detail: SessionDetail | null }) {
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<string | null>(null);
  // One key per message: a resend after a network failure is the same prompt (idempotent, files-api.md §4).
  const keyRef = useRef<{ text: string; key: string } | null>(null);
  const area = useRef<HTMLTextAreaElement>(null);
  const bytes = text ? promptBytes(textPrompt(text)) : 0;
  const attachedUnwrapped = !!detail?.attached && !detail.attached.wrapped;

  const resize = () => {
    const el = area.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, window.innerHeight * 0.4)}px`;
  };

  const sendPrompt = async () => {
    const p = promptProblem(text);
    if (p) {
      setProblem(p);
      return;
    }
    if (!keyRef.current || keyRef.current.text !== text) keyRef.current = { text, key: idempotencyKey() };
    setBusy(true);
    setProblem(null);
    try {
      const res = await sessionsApi.prompt(sessionId, keyRef.current.key, textPrompt(text));
      keyRef.current = null;
      setText("");
      requestAnimationFrame(resize);
      if (res.position > 0) toast(`Queued (${res.position + 1} in line).`);
    } catch (e) {
      if (isApiError(e, "queue_full", "open_in_terminal", "too_large")) setProblem(describeError(e));
      else reportError(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div>
      {attachedUnwrapped ? <div class="queue small-text">This session is open in a terminal on your laptop; prompts sent here wait until it closes.</div> : null}
      {problem ? (
        <div class="queue small-text" role="alert" style={{ color: "var(--danger)" }}>
          {problem}
        </div>
      ) : null}
      <form
        class="composer"
        onSubmit={(e) => {
          e.preventDefault();
          void sendPrompt();
        }}
      >
        <textarea
          ref={area}
          rows={1}
          value={text}
          placeholder="Message the agent"
          aria-label="Message"
          onInput={(e) => {
            setText(e.currentTarget.value);
            setProblem(null);
            resize();
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              void sendPrompt();
            }
          }}
        />
        <button class="btn primary send" type="submit" disabled={busy || !text.trim()} aria-label="Send">
          {busy ? <Spinner label="Sending" /> : <Icon name="send" />}
        </button>
      </form>
      {bytes > D.promptMaxBytes * 0.8 ? (
        <div class="queue small-text muted">
          {Math.ceil(bytes / 1024)} KB of {D.promptMaxBytes / 1024} KB
        </div>
      ) : null}
    </div>
  );
}
