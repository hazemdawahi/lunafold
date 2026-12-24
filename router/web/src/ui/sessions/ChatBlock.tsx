import { Check, ChevronRight, CircleDashed, ListChecks } from "lucide-react";
import type { AcpContentBlock, SessionSummary } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { Escaped, RemoteText } from "../../render/remoteText.tsx";
import type { ViewBlock } from "../../state/chatView.ts";
import { ContentView, PRE, useDisplay } from "./content.tsx";
import { ElicitationCard } from "./ElicitationCard.tsx";
import { PermissionCard } from "./PermissionCard.tsx";
import { ToolCard } from "./ToolCard.tsx";
import { cn } from "@/lib/utils";

// One block of the chat (state/chatView.ts). Each block is one element, so the list reads in order.

const STOP_TEXT: Record<string, string> = {
  end_turn: "",
  max_tokens: "Stopped: output limit reached",
  max_turn_requests: "Stopped: too many steps in one turn",
  refusal: "The agent refused",
  cancelled: "Cancelled",
  error: "Stopped by an error",
  interrupted: "Interrupted",
  // A move, a sleep or a drain cut it (stream.md §8.5).
  handoff: "Stopped",
  lease_lost: "Stopped: the machine went offline",
  unknown: "Turn ended",
};

/** A small centered line between messages: a move, a stopped turn, a title change. */
const NOTE = "px-2 py-0.5 text-center text-xs leading-5 text-muted-foreground";
const SUMMARY = "flex min-h-10 cursor-pointer list-none items-center gap-2 rounded-xl px-3 py-2 text-[13px] font-medium text-muted-foreground outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 [&::-webkit-details-marker]:hidden";
const CHEVRON = "size-4 shrink-0 transition-transform group-open:rotate-90";

function PromptBlocks({ blocks, sessionId, pre }: { blocks: AcpContentBlock[]; sessionId: string; pre?: boolean }) {
  const show = useDisplay();
  return (
    <>
      {blocks.map((c, i) =>
        c.type === "text" ? (
          pre ? (
            <pre key={i} className={PRE}>
              <Escaped text={show(c.text)} />
            </pre>
          ) : (
            <div key={i} className="break-words whitespace-pre-wrap">
              <Escaped text={show(c.text)} />
            </div>
          )
        ) : (
          <ContentView key={i} block={c} sessionId={sessionId} />
        ),
      )}
    </>
  );
}

export function ChatBlock({ b, sessionId, session }: { b: ViewBlock; sessionId: string; session: SessionSummary | null }) {
  const show = useDisplay();
  switch (b.kind) {
    case "user":
      if (b.source === "continuation") {
        // Lunafold's continuation prompt (handoff.md §11) is no message of the owner's: a note that opens to its text.
        return (
          <details data-slot="sys-note" className="group rounded-xl border border-dashed">
            <summary className={SUMMARY}>
              <ChevronRight aria-hidden="true" className={CHEVRON} />
              Lunafold asked the agent to continue
            </summary>
            <div data-slot="sys-note-body" className="flex flex-col gap-2 px-3 pb-3">
              <PromptBlocks blocks={b.blocks} sessionId={sessionId} pre />
              {b.truncated ? <div className="text-xs text-muted-foreground">(shortened)</div> : null}
            </div>
          </details>
        );
      }
      return (
        <div
          data-slot="msg-user"
          className={cn(
            "ml-auto flex max-w-[88%] min-w-0 flex-col gap-1.5 rounded-[1.25rem] rounded-br-md px-3.5 py-2.5 text-[15px] leading-relaxed sm:max-w-[80%]",
            // No glow under the owner's own words: the eye goes to what needs an answer.
            b.source === "terminal" || b.source === "transcript" ? "bg-secondary text-secondary-foreground" : "bg-brand-violet-deep text-white",
          )}
        >
          <PromptBlocks blocks={b.blocks} sessionId={sessionId} />
          {b.truncated ? <div className="text-xs opacity-80">(shortened)</div> : null}
        </div>
      );
    case "assistant":
      return (
        <div data-slot="msg-assistant" data-live={b.live ? "true" : undefined} className="lf-prose flex min-w-0 flex-col gap-2">
          {b.parts.map((p, i) =>
            p.thought ? (
              <div key={i} data-slot="thought" className="border-l-2 border-border pl-3 text-[14px] text-muted-foreground italic">
                <ContentView block={p.block} sessionId={sessionId} />
              </div>
            ) : (
              <ContentView key={i} block={p.block} sessionId={sessionId} />
            ),
          )}
          {b.truncated ? <div className="text-[13px] text-muted-foreground">Long text was shortened.</div> : null}
        </div>
      );
    case "tool":
      return <ToolCard call={b.call} result={b.result} live={b.live} sessionId={sessionId} truncated={b.truncated} stopped={b.stopped} />;
    case "plan":
      return (
        <div data-slot="plan" aria-label="Plan" className="rounded-xl border bg-card/70 px-3.5 py-3 text-sm">
          <div className="flex items-center gap-2 text-xs font-semibold tracking-[0.1em] text-muted-foreground uppercase">
            <ListChecks aria-hidden="true" className="size-4" />
            Plan{b.live ? " (updating)" : ""}
          </div>
          <ol className="mt-2 flex flex-col gap-1.5">
            {b.entries.map((e, i) => (
              <li key={i} className={cn("flex items-start gap-2", e.status === "completed" && "text-muted-foreground line-through decoration-current/50")}>
                {e.status === "completed" ? (
                  <Check aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-emerald-600 no-underline dark:text-emerald-400" />
                ) : (
                  <CircleDashed aria-hidden="true" className={cn("mt-0.5 size-4 shrink-0", e.status === "in_progress" ? "text-brand-violet dark:text-brand-lilac" : "text-muted-foreground")} />
                )}
                <span className="min-w-0">
                  <RemoteText text={show(e.content)} />
                  {e.status === "in_progress" ? <span className="text-[13px] text-muted-foreground"> · in progress</span> : null}
                </span>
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
      return (
        <div data-slot="chat-note" className={NOTE}>
          Going on
        </div>
      );
    case "turn_end": {
      // Until the next agent has the session the chat cannot tell a move from a reply that was cut for the owner's pick.
      const text = b.data.stopReason === "handoff" && session?.wantedAgentModeId ? "Stopped to change the mode" : (STOP_TEXT[b.data.stopReason] ?? "Turn ended");
      if (!text && !b.data.error) return null;
      return (
        <div data-slot="chat-note" className={NOTE}>
          {text}
          {b.data.error ? <span>: {describeError(b.data.error)}</span> : null}
        </div>
      );
    }
    case "handoff": {
      // The move's one marker: where the session went (a continuation shows as its own note when it starts).
      const where = b.data.to.where === "cloud" ? "the cloud machine" : "your laptop";
      return (
        <div data-slot="chat-note" className={cn(NOTE, "flex items-center gap-3 before:h-px before:flex-1 before:bg-border after:h-px after:flex-1 after:bg-border")}>
          {b.data.from && b.data.from.deviceId !== b.data.to.deviceId ? `Moved to ${where}` : `Resumed on ${where}`}
        </div>
      );
    }
    case "error":
      return (
        <div data-slot="chat-alert" role="alert" className="rounded-xl border border-destructive/40 bg-destructive/10 px-3.5 py-2.5 text-sm">
          <RemoteText text={b.data.error?.message || b.data.error?.code || "Error"} />
        </div>
      );
    case "notice":
      return (
        <div
          data-slot="chat-notice"
          className={cn(
            "rounded-xl border px-3.5 py-2.5 text-sm",
            b.severity === "error" ? "border-destructive/40 bg-destructive/10" : b.severity === "warning" ? "border-amber-600/35 bg-amber-500/10 dark:border-brand-gold/35" : "bg-muted/60",
          )}
        >
          <strong className="font-semibold">
            <RemoteText text={show(b.title)} />
          </strong>{" "}
          <RemoteText text={show(b.description)} />
        </div>
      );
    case "compaction":
      return (
        <details data-slot="compaction" className="group rounded-xl border border-dashed">
          <summary className={SUMMARY}>
            <ChevronRight aria-hidden="true" className={CHEVRON} />
            Conversation compacted
          </summary>
          {b.summary ? (
            <div className="px-3 pb-3">
              <pre className={PRE}>
                <Escaped text={show(b.summary)} />
              </pre>
            </div>
          ) : null}
        </details>
      );
    case "info":
      return (
        <div data-slot="chat-note" className={NOTE}>
          <RemoteText text={show(b.text)} />
        </div>
      );
    default:
      return null;
  }
}
