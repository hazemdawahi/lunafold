import { useEffect, useRef, useState } from "react";
import type { CreateSessionRequest, SessionRequest } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { StepUpCancelled, withOwnerYes, withStepUp } from "../../auth/stepUp.ts";
import { pathProblem, ruleText } from "../../files/paths.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app, leaveRequest } from "../../state/app.ts";
import { AGENT_MODES, modeChangeProblem, startMode } from "../../state/agentMode.ts";
import { promptProblem, textPrompt } from "../../state/prompt.ts";
import { pausedText } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { trustText, trustTitle } from "../../state/trustCard.ts";
import { ActionButton, Button, Field, Input, Modal, ModalActions, Notice, Select, Spinner, Textarea } from "../kit.tsx";
import { useSpaces } from "../hooks.ts";
import { navigate } from "../router.ts";
import { TrustButton } from "./TrustButton.tsx";

// New session (files-api.md §10.3): a request the router turns into a session once a runner registers it. With
// `asked` it opens on the question of a request that waits for its folder's trust (D-344), from the list or by itself.

const POLL_MS = 1500;

interface Form {
  spaceId: string;
  cwd: string;
  mode: string;
  text: string;
}

/** What the owner typed for each request of this page, so that "Not now" gives it back. */
const forms = new Map<string, Form>();
app.subscribe((s) => {
  if (s.auth === "signed_out") forms.clear();
});

export function NewSessionSheet({ onClose, defaultSpaceId, asked }: { onClose(): void; defaultSpaceId?: string; asked?: SessionRequest }) {
  const spaces = useSpaces();
  const [form] = useState(() => (asked ? forms.get(asked.requestId) : undefined));
  const [spaceId, setSpaceId] = useState(form?.spaceId ?? defaultSpaceId ?? spaces[0]?.spaceId ?? "");
  const [cwd, setCwd] = useState(form?.cwd ?? "");
  // The owner's default (D-377), read once: an open form does not change under him. Until the first status it is the mode
  // that asks.
  const settings = useStore(app, (s) => s.status?.settings);
  const [chosen, setChosen] = useState<string | null>(() => form?.mode ?? (settings ? startMode(settings) : null));
  const mode = chosen ?? startMode(null);
  const [text, setText] = useState(form?.text ?? "");
  const [request, setRequest] = useState<SessionRequest | null>(asked ?? null);
  const [error, setError] = useState<string | null>(null);
  const [pollFailures, setPollFailures] = useState(0);
  const [cancelling, setCancelling] = useState(false);
  const keyRef = useRef<{ sig: string; key: string } | null>(null);

  useEffect(() => {
    if (!spaceId && spaces[0]) setSpaceId(spaces[0].spaceId);
  }, [spaces, spaceId]);
  useEffect(() => {
    if (chosen === null && settings) setChosen(startMode(settings));
  }, [chosen, settings]);

  // Poll the request until it is created, failed or cancelled.
  useEffect(() => {
    if (!request || request.state === "created" || request.state === "failed" || request.state === "cancelled") return;
    const t = window.setTimeout(async () => {
      try {
        setRequest(await sessionsApi.request(request.requestId));
        setError(null);
      } catch (e) {
        setError(describeError(e));
        // A dropped connection must not leave the sheet waiting forever: poll again unless the router said no.
        if (!isApiError(e) || e.retryable) setPollFailures((n) => n + 1);
      }
    }, POLL_MS);
    return () => window.clearTimeout(t);
  }, [request, pollFailures]);

  useEffect(() => {
    if (request?.state === "created" && request.sessionId) {
      forms.delete(request.requestId);
      onClose();
      navigate(`#/s/${encodeURIComponent(request.sessionId)}`);
    }
  }, [request, onClose]);

  // What the owner is asked, or that it still starts. Closed during the start, in any way, the sheet comes back by itself
  // when the request waits or fails. One that says for what already waits in the list, where closing leaves it (leaveRequest()).
  const card = request?.state === "pending" && request.pausedReason === "trust_needed" ? (request.trust ?? null) : null;
  const waiting = !!request && !card && (request.state === "pending" || request.state === "starting");
  const left = useRef<SessionRequest | null>(null);
  left.current = waiting ? request : null;
  useEffect(() => () => void (left.current && leaveRequest(left.current.requestId, left.current.pausedReason)), []);

  const cleanCwd = cwd.trim().replace(/^\/+|\/+$/g, "");
  const cwdProblem = cleanCwd ? pathProblem(cleanCwd) : null;

  const create = async () => {
    setError(null);
    if (text.trim()) {
      const p = promptProblem(text);
      if (p) return setError(p);
    }
    const body: Omit<CreateSessionRequest, "idempotencyKey"> = {
      agent: "claude",
      spaceId,
      cwd: cleanCwd,
      prompt: text.trim() ? textPrompt(text) : null,
      agentModeId: mode,
    };
    const sig = JSON.stringify(body);
    if (!keyRef.current || keyRef.current.sig !== sig) keyRef.current = { sig, key: idempotencyKey() };
    const { key } = keyRef.current;
    try {
      // The router asks for the passkey for a prompt that changes plugins or Claude's settings (files-api.md §10.6), and
      // for a mode that approves by itself where a laptop would run the session (§10.3).
      const made = await withOwnerYes(mode, () => withStepUp(() => sessionsApi.create({ idempotencyKey: key, ...body }), { reason: "Start this session", precheck: false }));
      forms.set(made.requestId, { spaceId, cwd, mode, text });
      setRequest(made);
    } catch (e) {
      if (e instanceof StepUpCancelled) return;
      const refused = isApiError(e, "invalid_request") ? modeChangeProblem(e) : null;
      if (refused) setError(refused);
      else if (isApiError(e, "not_found", "parent_not_dir", "invalid_request")) setError(`“${cleanCwd || "/"}” is not a folder in this space.`);
      else setError(describeError(e));
    }
  };

  // Busy without a spinner of its own: the line above it is the dialog's one status.
  const cancelRequest = async (): Promise<boolean> => {
    if (!request || cancelling) return false;
    setCancelling(true);
    try {
      setRequest(await sessionsApi.cancelRequest(request.requestId));
      return true;
    } catch (e) {
      if (isApiError(e, "invalid_state")) setError("The session is already starting.");
      else setError(describeError(e));
      return false;
    } finally {
      setCancelling(false);
    }
  };

  // "Not now": the request is gone, and the owner is back in his form with his words in it, where this page has them.
  const notNow = async () => {
    if (!(await cancelRequest())) return;
    keyRef.current = null;
    if (asked && !form) onClose();
    else setRequest(null);
  };

  // A start that failed stays in the list, and rings, until its owner has closed it (files-api.md §10.3).
  const close = () => {
    if (request?.state === "failed") void sessionsApi.cancelRequest(request.requestId).catch(() => undefined);
    onClose();
  };

  // Both steps are the same dialog: the form, then the wait for the session it asked for.
  if (request) {
    if (card) {
      // D-344: what the folder's own files can run, by name and count; nothing starts until the owner trusts it.
      return (
        <Modal title={escapeRemote(trustTitle(card, spaces))} onClose={onClose}>
          <div data-slot="trust-card" className="flex flex-col gap-3">
            <p role="status">
              <RemoteText text={trustText(card)} />
            </p>
            {error ? <Notice tone="error">{error}</Notice> : null}
          </div>
          <ModalActions>
            <TrustButton
              variant="default"
              card={card}
              trust={async (listedAt) => setRequest(await sessionsApi.trustRequest(request.requestId, listedAt))}
              reload={async () => setRequest(await sessionsApi.request(request.requestId))}
            />
            <Button variant="outline" busy={cancelling} onClick={() => void notNow()}>
              Not now
            </Button>
          </ModalActions>
        </Modal>
      );
    }
    return (
      <Modal title="Starting a session" onClose={close}>
        <div data-slot="new-session-progress" className="flex flex-col gap-3">
          {request.state === "failed" ? (
            <Notice tone="error" role="alert">
              The session could not be created. {request.error ? describeError(request.error) : ""}
            </Notice>
          ) : request.state === "cancelled" ? (
            <Notice role="status">Cancelled.</Notice>
          ) : (
            <p role="status" className="flex items-start gap-2.5">
              {/* The words beside it say what is going on; the spinner is not a second status. */}
              <span aria-hidden="true" className="flex h-6 shrink-0 items-center">
                <Spinner />
              </span>
              <span>{request.state === "pending" ? (request.pausedReason ? pausedText(request.pausedReason) : "Starting…") : "Starting the agent…"}</span>
            </p>
          )}
          {error ? <Notice tone="error">{error}</Notice> : null}
          {waiting ? (
            <p className="text-[13px] leading-5 text-muted-foreground">
              {request.pausedReason ? "You can close this. It waits in the list, and starts when it can." : "The session opens here when it is ready. You can close this; it keeps starting and shows up in the list."}
            </p>
          ) : null}
        </div>
        <ModalActions className="md:flex-row">
          {request.state === "pending" ? (
            <Button variant="danger" busy={cancelling} onClick={() => void cancelRequest()}>
              Cancel
            </Button>
          ) : null}
          <Button variant="outline" onClick={close}>
            Close
          </Button>
        </ModalActions>
      </Modal>
    );
  }

  return (
    <Modal title="New session" onClose={onClose}>
      <form
        data-slot="new-session-form"
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
        }}
      >
        {spaces.length > 1 ? (
          <Field label="Space">
            <Select value={spaceId} onChange={(e) => setSpaceId(e.currentTarget.value)}>
              {spaces.map((s) => (
                <option key={s.spaceId} value={s.spaceId}>
                  {escapeRemote(s.name)}
                </option>
              ))}
            </Select>
          </Field>
        ) : null}
        <Field label="Folder" hint="A folder inside the space, for example projects/app." error={cwdProblem ? ruleText(cwdProblem, "path") : undefined}>
          <Input value={cwd} onChange={(e) => setCwd(e.currentTarget.value)} placeholder="Space root" autoCapitalize="off" autoCorrect="off" spellCheck={false} />
        </Field>
        <Field label="Permission mode" hint={AGENT_MODES.find((m) => m.id === mode)?.hint}>
          <Select value={mode} onChange={(e) => setChosen(e.currentTarget.value)}>
            {AGENT_MODES.map((m) => (
              <option key={m.id} value={m.id}>
                {m.label}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="First prompt">
          {/* It grows with what is typed, so it needs no handle to drag. */}
          <Textarea rows={4} className="resize-none" value={text} onChange={(e) => setText(e.currentTarget.value)} placeholder="What should the agent do?" />
        </Field>
        {error ? (
          <Notice tone="error" role="alert">
            {error}
          </Notice>
        ) : null}
        <ModalActions className="mt-0">
          <ActionButton variant="default" onClick={create} disabled={!spaceId || !!cwdProblem}>
            Start session
          </ActionButton>
        </ModalActions>
      </form>
    </Modal>
  );
}
