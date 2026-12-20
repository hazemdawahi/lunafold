import { useEffect, useRef, useState } from "react";
import { DEFAULT_REMOTE_SESSION_MODES, type CreateSessionRequest, type SessionRequest } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { pathProblem, ruleText } from "../../files/paths.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { AGENT_MODES } from "../../state/agentMode.ts";
import { promptProblem, textPrompt } from "../../state/prompt.ts";
import { pausedText } from "../../state/sessions.ts";
import { ActionButton, Button, Field, Input, Modal, ModalActions, Notice, Select, Spinner, Textarea } from "../kit.tsx";
import { useSpaces } from "../hooks.ts";
import { navigate } from "../router.ts";

// New session (files-api.md §10.3): a request the router turns into a session once a runner registers it.

const POLL_MS = 1500;

const MODE_LABEL: Record<string, string> = { default: "Ask before edits (default)", acceptEdits: "Accept edits", plan: "Plan only" };

/** What the chosen mode does, in the words of the chat's mode picker (state/agentMode.ts). */
function modeHint(mode: string): string {
  if (!mode) return "Claude starts in the mode it is set up with.";
  return AGENT_MODES.find((m) => m.id === mode)?.hint ?? "";
}

export function NewSessionSheet({ onClose, defaultSpaceId }: { onClose(): void; defaultSpaceId?: string }) {
  const spaces = useSpaces();
  const [spaceId, setSpaceId] = useState(defaultSpaceId ?? spaces[0]?.spaceId ?? "");
  const [cwd, setCwd] = useState("");
  const [mode, setMode] = useState("");
  const [text, setText] = useState("");
  const [request, setRequest] = useState<SessionRequest | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pollFailures, setPollFailures] = useState(0);
  const [cancelling, setCancelling] = useState(false);
  const keyRef = useRef<{ sig: string; key: string } | null>(null);

  useEffect(() => {
    if (!spaceId && spaces[0]) setSpaceId(spaces[0].spaceId);
  }, [spaces, spaceId]);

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
      onClose();
      navigate(`#/s/${encodeURIComponent(request.sessionId)}`);
    }
  }, [request, onClose]);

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
      ...(mode ? { agentModeId: mode } : {}),
    };
    const sig = JSON.stringify(body);
    if (!keyRef.current || keyRef.current.sig !== sig) keyRef.current = { sig, key: idempotencyKey() };
    try {
      setRequest(await sessionsApi.create({ idempotencyKey: keyRef.current.key, ...body }));
    } catch (e) {
      if (isApiError(e, "not_found", "parent_not_dir", "invalid_request")) setError(`“${cleanCwd || "/"}” is not a folder in this space.`);
      else setError(describeError(e));
    }
  };

  // Busy without a spinner of its own: the line above it is the dialog's one status.
  const cancelRequest = async () => {
    if (!request || cancelling) return;
    setCancelling(true);
    try {
      setRequest(await sessionsApi.cancelRequest(request.requestId));
    } catch (e) {
      if (isApiError(e, "invalid_state")) setError("The session is already starting.");
      else setError(describeError(e));
    } finally {
      setCancelling(false);
    }
  };

  // Both steps are the same dialog: the form, then the wait for the session it asked for.
  if (request) {
    const waiting = request.state === "pending" || request.state === "starting";
    return (
      <Modal title="Starting a session" onClose={onClose}>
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
              <span>{request.state === "pending" ? (request.pausedReason ? pausedText(request.pausedReason) : "Waiting for a runner…") : "Starting the agent…"}</span>
            </p>
          )}
          {error ? <Notice tone="error">{error}</Notice> : null}
          {waiting ? <p className="text-[13px] leading-5 text-muted-foreground">The session opens here when it is ready. You can close this; it keeps starting and shows up in the list.</p> : null}
        </div>
        <ModalActions className="md:flex-row">
          {request.state === "pending" ? (
            <Button variant="danger" busy={cancelling} onClick={() => void cancelRequest()}>
              Cancel
            </Button>
          ) : null}
          <Button variant="outline" onClick={onClose}>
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
        <Field label="Agent permissions" hint={modeHint(mode)}>
          <Select value={mode} onChange={(e) => setMode(e.currentTarget.value)}>
            <option value="">Agent default</option>
            {DEFAULT_REMOTE_SESSION_MODES.map((m) => (
              <option key={m} value={m}>
                {MODE_LABEL[m] ?? m}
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
