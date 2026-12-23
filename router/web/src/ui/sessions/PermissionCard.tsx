import { ShieldQuestion } from "lucide-react";
import { D, type AcpPermissionOption, type PermissionRequestedData, type PermissionResolvedData, type SessionSummary } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { sessionsApi } from "../../api/routes.ts";
import { unlockName } from "../../auth/passkeys.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { yesStands } from "../../state/agentMode.ts";
import { app, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { ActionButton } from "../kit.tsx";
import { RawJson, useDisplay } from "./content.tsx";
import { buttonVariants } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";

// Permission requests come from the agent: tool name and raw input shown verbatim, options unchanged (auth.md §9,
// stream.md §10). Allowing an action of a session on a laptop needs a recent step-up (auth.md §4.4), or the owner's yes to
// the modes in which nothing asks: who allowed that has allowed this (D-378).

export function needsApproveStepUp(option: AcpPermissionOption, session: Pick<SessionSummary, "where"> | null): boolean {
  return option.kind.startsWith("allow") && session?.where === "laptop" && !yesStands(app.get().status);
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
  const by = resolved.by === "terminal" ? " in the terminal" : resolved.by === "router" ? " (cancelled by Lunafold)" : "";
  if (resolved.outcome.outcome === "cancelled") return `Cancelled${by}`;
  const id = resolved.outcome.optionId;
  const opt = options.find((o) => o.optionId === id);
  return `${opt ? opt.name : id}${by}`;
}

/** The first allow is the main button; a reject never is. */
function optionClass(o: AcpPermissionOption, firstAllow: AcpPermissionOption | undefined): string {
  const size = "min-h-11 flex-1 rounded-xl px-4 text-[15px] font-semibold sm:min-h-10 sm:flex-none sm:text-sm";
  if (o === firstAllow) return cn(buttonVariants({ variant: "default" }), size, "shadow-[0_8px_24px_-8px_rgb(107_75_216/0.7)]");
  if (o.kind.startsWith("allow")) return cn(buttonVariants({ variant: "outline" }), size);
  return cn(buttonVariants({ variant: "outline" }), size, "border-destructive/40 text-destructive hover:bg-destructive/10 hover:text-destructive dark:border-destructive/50");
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
  const yes = useStore(app, (s) => yesStands(s.status));
  const tc = requested.toolCall ?? { toolCallId: "" };
  const title = typeof tc.title === "string" && tc.title ? tc.title : "Tool";
  const options = Array.isArray(requested.options) ? requested.options : [];
  const firstAllow = options.find((o) => o.kind.startsWith("allow"));
  return (
    <section data-slot="permission-card" aria-label="Permission request" className="min-w-0">
      <Card
        className={cn(
          "min-w-0 gap-2.5 rounded-2xl p-3.5 sm:p-4",
          resolved ? "bg-card/60 shadow-none" : "border-brand-violet/45 bg-brand-violet/[0.07] shadow-[0_18px_50px_-24px_rgb(107_75_216/0.55)] dark:border-brand-lilac/40 dark:bg-brand-violet/[0.14]",
        )}
      >
        {/* On the violet wash of an open card the gold of the light theme needs the darker amber to read. */}
        <div className={cn("flex items-center gap-1.5 text-xs font-semibold tracking-[0.1em] uppercase", resolved ? "text-muted-foreground" : "text-amber-800 dark:text-brand-gold")}>
          <ShieldQuestion aria-hidden="true" className="size-4" />
          {resolved ? "Permission" : "Permission needed"}
        </div>
        <div className="text-[15px] leading-snug font-semibold">
          <RemoteText text={show(title)} />
          {tc.kind ? <span className="text-[13px] font-normal text-muted-foreground"> · {String(tc.kind)}</span> : null}
        </div>
        {/* A box of its own on the card's violet wash, so that the input reads as the command it is. */}
        {tc.rawInput !== undefined ? <RawJson value={tc.rawInput} className="border bg-card dark:border-input" /> : null}
        {resolved ? (
          <div className="text-[13px] text-muted-foreground">
            Answer: <RemoteText text={outcomeText(resolved, options)} />
          </div>
        ) : (
          <>
            <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap">
              {options.map((o) => (
                <ActionButton key={o.optionId} className={optionClass(o, firstAllow)} onClick={() => answerPermission(sessionId, requested.requestId, o, session)}>
                  <RemoteText text={o.name} />
                </ActionButton>
              ))}
            </div>
            {session?.where === "laptop" && options.some((o) => o.kind.startsWith("allow")) ? (
              <div className="text-[13px] text-muted-foreground">Allowing runs it on your laptop{yes ? "" : ` and asks for ${unlockName()}`}.</div>
            ) : null}
          </>
        )}
      </Card>
    </section>
  );
}
