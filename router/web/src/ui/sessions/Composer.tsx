import { useEffect, useRef, useState } from "react";
import { ArrowUp, Square, X } from "lucide-react";
import { D, type QueuedPrompt, type SessionDetail } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { promptBytes, promptPreview, promptProblem, textPrompt } from "../../state/prompt.ts";
import { app, toast } from "../../state/app.ts";
import { Escaped } from "../../render/remoteText.tsx";
import { ActionButton, reportError, Spinner } from "../kit.tsx";
import { Button, buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// Prompt box and queue (files-api.md §10.6, modes.md §7).

const SMALL = "px-1 text-[13px] leading-5 text-muted-foreground";

/**
 * What is typed and not yet sent, per session, while the page is signed in. The chat screen is built again when the
 * layout changes (a phone turned on its side is wider than a tablet's 768 px) and when a file opens as its own screen
 * on a phone: a half written prompt is still there afterwards.
 */
const drafts = new Map<string, string>();
app.subscribe((s) => {
  if (s.auth === "signed_out") drafts.clear();
});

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
    <div data-slot="queue" aria-label="Queued prompts" className="mb-2 rounded-2xl border bg-card/70 px-3 py-2">
      <div className="text-xs font-semibold tracking-[0.1em] text-muted-foreground uppercase">
        Queued ({queue.length}/{D.promptQueueMax})
      </div>
      {queue.map((p) => (
        <div data-slot="queue-item" className="flex min-h-9 items-center gap-2 text-sm" key={p.promptId}>
          <span className="min-w-0 flex-1 truncate">
            <Escaped text={promptPreview(p.content)} />
          </span>
          {p.state === "delivering" ? (
            <span className="text-[13px] text-muted-foreground">sending…</span>
          ) : (
            <ActionButton className={buttonVariants({ variant: "ghost", size: "icon-sm" })} label="Remove from queue" onClick={() => remove(p)}>
              <X className="size-4" />
            </ActionButton>
          )}
        </div>
      ))}
    </div>
  );
}

export function Composer({ sessionId, detail, onStop }: { sessionId: string; detail: SessionDetail | null; onStop?: (() => Promise<unknown>) | null }) {
  const [text, setText] = useState(() => drafts.get(sessionId) ?? "");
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

  useEffect(() => {
    if (text) drafts.set(sessionId, text);
    else drafts.delete(sessionId);
  }, [sessionId, text]);
  // A draft that came back may fill more than the one line the box starts with.
  useEffect(() => {
    if (drafts.has(sessionId)) resize();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const sendPrompt = async () => {
    const p = promptProblem(text);
    if (p) {
      setProblem(p);
      return;
    }
    if (!keyRef.current || keyRef.current.text !== text) keyRef.current = { text, key: idempotencyKey() };
    const { key } = keyRef.current;
    setBusy(true);
    setProblem(null);
    try {
      // Only a prompt that changes plugins or Claude's settings needs the passkey (files-api.md §10.6).
      const res = await withStepUp(() => sessionsApi.prompt(sessionId, key, textPrompt(text)), { reason: "Change Claude's plugins or settings", precheck: false });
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
    <div data-slot="composer" className="flex flex-col gap-1.5">
      {attachedUnwrapped ? <div className={SMALL}>This session is open in a terminal on your laptop; prompts sent here wait until it closes.</div> : null}
      {problem ? (
        <div className={cn(SMALL, "text-destructive")} role="alert">
          {problem}
        </div>
      ) : null}
      <form
        className="flex items-end gap-2 rounded-[1.6rem] border border-input bg-card py-1.5 pr-1.5 pl-4 shadow-sm transition-[box-shadow,border-color] focus-within:border-ring focus-within:ring-[3px] focus-within:ring-ring/40 dark:bg-white/[0.04]"
        onSubmit={(e) => {
          e.preventDefault();
          void sendPrompt();
        }}
      >
        <textarea
          ref={area}
          rows={1}
          value={text}
          placeholder="Message Claude"
          aria-label="Message"
          className="max-h-[40dvh] min-h-9 flex-1 resize-none self-center bg-transparent py-1.5 text-base leading-6 outline-none placeholder:text-muted-foreground"
          onChange={(e) => {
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
        {onStop ? (
          <ActionButton className={cn(buttonVariants({ variant: "outline", size: "icon" }), "size-10 shrink-0 rounded-full")} label="Stop the reply" onClick={onStop}>
            <Square className="size-3.5 fill-current" />
          </ActionButton>
        ) : null}
        <Button type="submit" size="icon" className="size-10 shrink-0 rounded-full" disabled={busy || !text.trim()} aria-label="Send">
          {busy ? <Spinner label="Sending" /> : <ArrowUp className="size-5" />}
        </Button>
      </form>
      {bytes > D.promptMaxBytes * 0.8 ? (
        <div className={SMALL}>
          {Math.ceil(bytes / 1024)} KB of {D.promptMaxBytes / 1024} KB
        </div>
      ) : null}
    </div>
  );
}
