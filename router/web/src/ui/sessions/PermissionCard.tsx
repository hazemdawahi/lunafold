import { D, type AcpPermissionOption, type PermissionRequestedData, type PermissionResolvedData, type SessionSummary } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { ActionButton } from "../kit.tsx";
import { RawJson, useDisplay } from "./content.tsx";

// Permission requests come from the agent: tool name and raw input shown verbatim, options unchanged (auth.md §9,
// stream.md §10). Allowing an action of a session on a laptop needs a recent step-up (auth.md §4.4).

export function needsApproveStepUp(option: AcpPermissionOption, session: Pick<SessionSummary, "where"> | null): boolean {
  return option.kind.startsWith("allow") && session?.where === "laptop";
}

export async function answerPermission(sessionId: string, requestId: string, option: AcpPermissionOption, session: Pick<SessionSummary, "where"> | null): Promise<void> {
  const answer = () => sessionsApi.answerPermission(sessionId, requestId, option.optionId);
  try {
    // A laptop allow asks for the passkey first. Any other answer asks only when the router says so: the session may
    // have moved to the laptop since this page last heard of it.
    await withStepUp(answer, {
      reason: "Allow this action on your laptop",
      maxAgeMs: D.stepUpApproveMaxAgeMs,
      precheck: needsApproveStepUp(option, session),
    });
  } catch (e) {
    if (isApiError(e, "already_resolved")) {
      toast("This request was already answered.");
      return;
    }
    throw e;
  }
}

function outcomeText(resolved: PermissionResolvedData, options: AcpPermissionOption[]): string {
  const by = resolved.by === "viewer" ? "" : resolved.by === "terminal" ? " in the terminal" : resolved.by === "router" ? " (cancelled by Lunafold)" : " by the runner";
  if (resolved.outcome.outcome === "cancelled") return `Cancelled${by}`;
  const id = resolved.outcome.optionId;
  const opt = options.find((o) => o.optionId === id);
  return `${opt ? opt.name : id}${by}`;
}

export function PermissionCard({
  sessionId,
  session,
  requested,
  resolved,
}: {
  sessionId: string;
  session: SessionSummary | null;
  requested: PermissionRequestedData;
  resolved: PermissionResolvedData | null;
}) {
  const show = useDisplay();
  const tc = requested.toolCall ?? { toolCallId: "" };
  const title = typeof tc.title === "string" && tc.title ? tc.title : "Tool";
  const options = Array.isArray(requested.options) ? requested.options : [];
  return (
    <section class={resolved ? "input-card resolved" : "input-card"} aria-label="Permission request">
      <div class="small-text muted">{resolved ? "Permission" : "Permission needed"}</div>
      <div style={{ fontWeight: 600 }}>
        <RemoteText text={show(title)} />
        {tc.kind ? <span class="muted small-text"> · {String(tc.kind)}</span> : null}
      </div>
      {tc.rawInput !== undefined ? <RawJson value={tc.rawInput} /> : null}
      {resolved ? (
        <div class="small-text" style={{ marginTop: "6px" }}>
          Answer: <RemoteText text={outcomeText(resolved, options)} />
        </div>
      ) : (
        <div class="options">
          {options.map((o) => (
            <ActionButton
              key={o.optionId}
              class={o.kind.startsWith("allow") ? "btn primary block" : "btn danger block"}
              onClick={() => answerPermission(sessionId, requested.requestId, o, session)}
            >
              <RemoteText text={o.name} />
            </ActionButton>
          ))}
          {session?.where === "laptop" && options.some((o) => o.kind.startsWith("allow")) ? (
            <div class="small-text muted">Allowing runs it on your laptop and asks for your passkey.</div>
          ) : null}
        </div>
      )}
    </section>
  );
}
