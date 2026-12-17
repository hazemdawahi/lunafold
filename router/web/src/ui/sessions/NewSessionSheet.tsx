import { useEffect, useRef, useState } from "preact/hooks";
import { DEFAULT_REMOTE_SESSION_MODES, type CreateSessionRequest, type SessionRequest } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { pathProblem } from "../../files/paths.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { promptProblem, textPrompt } from "../../state/prompt.ts";
import { pausedText } from "../../state/sessions.ts";
import { ActionButton, Sheet, Spinner } from "../kit.tsx";
import { useSpaces } from "../hooks.ts";
import { navigate } from "../router.ts";

// New session (files-api.md §10.3): a request the router turns into a session once a runner registers it.

const POLL_MS = 1500;

const MODE_LABEL: Record<string, string> = { default: "Ask before edits (default)", acceptEdits: "Accept edits", plan: "Plan only" };

export function NewSessionSheet({ onClose, defaultSpaceId }: { onClose(): void; defaultSpaceId?: string }) {
  const spaces = useSpaces();
  const [spaceId, setSpaceId] = useState(defaultSpaceId ?? spaces[0]?.spaceId ?? "");
  const [cwd, setCwd] = useState("");
  const [mode, setMode] = useState("");
  const [text, setText] = useState("");
  const [request, setRequest] = useState<SessionRequest | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pollFailures, setPollFailures] = useState(0);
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

  const cancelRequest = async () => {
    if (!request) return;
    try {
      setRequest(await sessionsApi.cancelRequest(request.requestId));
    } catch (e) {
      if (isApiError(e, "invalid_state")) setError("The session is already starting.");
      else throw e;
    }
  };

  if (request) {
    return (
      <Sheet title="Starting a session" onClose={onClose}>
        {request.state === "failed" ? (
          <div class="banner error" role="alert">
            The session could not be created. {request.error ? describeError(request.error) : ""}
          </div>
        ) : request.state === "cancelled" ? (
          <div class="banner">Cancelled.</div>
        ) : (
          <p>
            <Spinner /> {request.state === "pending" ? (request.pausedReason ? pausedText(request.pausedReason) : "Waiting for a runner…") : "Starting the agent…"}
          </p>
        )}
        {error ? <div class="banner error">{error}</div> : null}
        <div class="actions">
          {request.state === "pending" ? (
            <ActionButton class="btn block danger" onClick={cancelRequest}>
              Cancel
            </ActionButton>
          ) : null}
          <button class="btn block" onClick={onClose}>
            Close
          </button>
        </div>
      </Sheet>
    );
  }

  return (
    <Sheet title="New session" onClose={onClose}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
        }}
      >
        {spaces.length > 1 ? (
          <label class="field">
            <span>Space</span>
            <select value={spaceId} onChange={(e) => setSpaceId(e.currentTarget.value)}>
              {spaces.map((s) => (
                <option key={s.spaceId} value={s.spaceId}>
                  {s.name}
                </option>
              ))}
            </select>
          </label>
        ) : null}
        <label class="field">
          <span>Folder</span>
          <input value={cwd} onInput={(e) => setCwd(e.currentTarget.value)} placeholder="Space root" autoCapitalize="off" autoCorrect="off" spellcheck={false} />
          <div class="hint">{cwdProblem ? `Not a valid path (${cwdProblem}).` : "A folder inside the space, for example projects/app."}</div>
        </label>
        <label class="field">
          <span>Agent permissions</span>
          <select value={mode} onChange={(e) => setMode(e.currentTarget.value)}>
            <option value="">Agent default</option>
            {DEFAULT_REMOTE_SESSION_MODES.map((m) => (
              <option key={m} value={m}>
                {MODE_LABEL[m] ?? m}
              </option>
            ))}
          </select>
        </label>
        <label class="field">
          <span>First prompt</span>
          <textarea rows={4} value={text} onInput={(e) => setText(e.currentTarget.value)} placeholder="What should the agent do?" />
        </label>
        {error ? (
          <div class="banner error" role="alert">
            {error}
          </div>
        ) : null}
        <div class="actions">
          <ActionButton class="btn primary block" onClick={create} disabled={!spaceId || !!cwdProblem}>
            Start session
          </ActionButton>
        </div>
      </form>
    </Sheet>
  );
}
