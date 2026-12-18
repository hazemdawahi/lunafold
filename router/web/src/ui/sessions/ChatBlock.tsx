import type { SessionSummary } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { Escaped, RemoteText } from "../../render/remoteText.tsx";
import type { ViewBlock } from "../../state/chatView.ts";
import { ContentView, useDisplay } from "./content.tsx";
import { ElicitationCard } from "./ElicitationCard.tsx";
import { PermissionCard } from "./PermissionCard.tsx";
import { ToolCard } from "./ToolCard.tsx";

const STOP_TEXT: Record<string, string> = {
  end_turn: "",
  max_tokens: "Stopped: output limit reached",
  max_turn_requests: "Stopped: too many steps in one turn",
  refusal: "The agent refused",
  cancelled: "Cancelled",
  error: "Stopped by an error",
  interrupted: "Interrupted",
  handoff: "Stopped for the move",
  lease_lost: "The runner lost the session",
  unknown: "Turn ended",
};

export function ChatBlock({ b, sessionId, session }: { b: ViewBlock; sessionId: string; session: SessionSummary | null }) {
  const show = useDisplay();
  switch (b.kind) {
    case "user":
      if (b.source === "continuation") {
        // Lunafold's continuation prompt (handoff.md §11) is no message of the owner's: a note that opens to its text.
        return (
          <details class="sys-note">
            <summary>Lunafold asked the agent to continue</summary>
            <div class="sys-note-body">
              {b.blocks.map((c, i) => (c.type === "text" ? <pre key={i}>{<Escaped text={show(c.text)} />}</pre> : <ContentView key={i} block={c} sessionId={sessionId} />))}
              {b.truncated ? <div class="small-text">(shortened)</div> : null}
            </div>
          </details>
        );
      }
      return (
        <div class={b.source === "terminal" || b.source === "transcript" ? "msg-user terminal" : "msg-user"}>
          {b.blocks.map((c, i) => (c.type === "text" ? <pre key={i}>{<Escaped text={show(c.text)} />}</pre> : <ContentView key={i} block={c} sessionId={sessionId} />))}
          {b.truncated ? <div class="small-text">(shortened)</div> : null}
        </div>
      );
    case "assistant":
      return (
        <div class={b.live ? "msg-assistant live" : "msg-assistant"}>
          {b.parts.map((p, i) =>
            p.thought ? (
              <div key={i} class="thought">
                <ContentView block={p.block} sessionId={sessionId} />
              </div>
            ) : (
              <ContentView key={i} block={p.block} sessionId={sessionId} />
            ),
          )}
          {b.truncated ? <div class="small-text muted">Long text was shortened.</div> : null}
        </div>
      );
    case "tool":
      return <ToolCard call={b.call} result={b.result} live={b.live} sessionId={sessionId} truncated={b.truncated} />;
    case "plan":
      return (
        <div class="plan" aria-label="Plan">
          <div class="small-text muted">Plan{b.live ? " (updating)" : ""}</div>
          <ol>
            {b.entries.map((e, i) => (
              <li key={i} class={e.status === "completed" ? "completed" : undefined}>
                <RemoteText text={show(e.content)} />
                {e.status === "in_progress" ? <span class="muted small-text"> · in progress</span> : null}
              </li>
            ))}
          </ol>
        </div>
      );
    case "permission":
      return <PermissionCard sessionId={sessionId} session={session} requested={b.requested} resolved={b.resolved} />;
    case "elicitation":
      return <ElicitationCard sessionId={sessionId} requested={b.requested} resolved={b.resolved} />;
    case "turn_start":
      return <div class="notice-line">Continuing after a move</div>;
    case "turn_end": {
      const text = STOP_TEXT[b.data.stopReason] ?? "Turn ended";
      if (!text && !b.data.error) return null;
      return (
        <div class="turn-end">
          {text}
          {b.data.error ? <span>: {describeError(b.data.error)}</span> : null}
        </div>
      );
    }
    case "handoff": {
      // The move's one marker: where the session went (a continuation shows as its own note when it starts).
      const where = b.data.to.where === "cloud" ? "the cloud machine" : "your laptop";
      return <div class="notice-line">{b.data.from?.deviceId === b.data.to.deviceId ? `Resumed on ${where}` : `Moved to ${where}`}</div>;
    }
    case "error":
      return (
        <div class="banner error" role="alert">
          <RemoteText text={b.data.error?.message || b.data.error?.code || "Error"} />
        </div>
      );
    case "notice":
      return (
        <div class={b.severity === "error" ? "banner error" : b.severity === "warning" ? "banner" : "banner info"}>
          <strong>
            <RemoteText text={show(b.title)} />
          </strong>{" "}
          <RemoteText text={show(b.description)} />
        </div>
      );
    case "compaction":
      return (
        <details class="tool">
          <summary>
            <span class="tool-title">Conversation compacted</span>
          </summary>
          {b.summary ? (
            <div class="tool-body">
              <pre>
                <Escaped text={show(b.summary)} />
              </pre>
            </div>
          ) : null}
        </details>
      );
    case "info":
      return (
        <div class="notice-line">
          <RemoteText text={show(b.text)} />
        </div>
      );
    default:
      return null;
  }
}
