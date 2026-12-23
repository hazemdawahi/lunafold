import { useContext } from "react";
import { Brain, Check, ChevronRight, FileText, Globe, Pencil, Search, Terminal, Wrench } from "lucide-react";
import type { AcpContentBlock } from "../../contract.ts";
import { LinkResolver } from "../../render/Markdown.tsx";
import { Escaped, RemoteText } from "../../render/remoteText.tsx";
import type { ToolState } from "../../state/chatView.ts";
import { ContentView, RawJson, useDisplay } from "./content.tsx";
import { Chip } from "./SessionChip.tsx";

// A tool call with its result and live progress (stream.md §8.3–§8.6): one row that opens to the input and output.

const KIND_ICON: Record<string, typeof Wrench> = { read: FileText, edit: Pencil, delete: Pencil, move: Pencil, execute: Terminal, search: Search, fetch: Globe, think: Brain };
const LABEL = "text-xs font-medium text-muted-foreground";

function DiffView({ path, oldText, newText }: { path: string; oldText: string | null; newText: string }) {
  const show = useDisplay();
  const oldLines = oldText === null ? [] : oldText.split("\n");
  const newLines = newText.split("\n");
  // Trim the common head and tail so the change itself stays readable on a phone.
  let head = 0;
  while (head < oldLines.length && head < newLines.length && oldLines[head] === newLines[head]) head++;
  let tail = 0;
  while (
    tail < oldLines.length - head &&
    tail < newLines.length - head &&
    oldLines[oldLines.length - 1 - tail] === newLines[newLines.length - 1 - tail]
  )
    tail++;
  const removed = oldLines.slice(head, oldLines.length - tail);
  const added = newLines.slice(head, newLines.length - tail);
  const line = "px-3 break-words whitespace-pre-wrap";
  return (
    <div className="overflow-hidden rounded-lg border">
      <div className="border-b bg-muted/60 px-3 py-1.5 font-mono text-xs text-muted-foreground">
        <RemoteText text={show(path)} />
      </div>
      <pre className="max-h-72 overflow-auto py-1 font-mono text-[12.5px] leading-relaxed">
        {removed.map((l, i) => (
          <div key={`r${i}`} className={`${line} bg-destructive/10 text-destructive`}>
            - <Escaped text={show(l)} />
          </div>
        ))}
        {added.map((l, i) => (
          <div key={`a${i}`} className={`${line} bg-emerald-500/10 text-emerald-700 dark:text-emerald-300`}>
            + <Escaped text={show(l)} />
          </div>
        ))}
      </pre>
    </div>
  );
}

function ToolContent({ items, sessionId }: { items: unknown[]; sessionId: string }) {
  return (
    <>
      {items.map((raw, i) => {
        const it = (raw ?? {}) as Record<string, unknown>;
        if (it.type === "content" && it.content && typeof it.content === "object") {
          return <ContentView key={i} block={it.content as AcpContentBlock} sessionId={sessionId} plain />;
        }
        if (it.type === "diff" && typeof it.newText === "string") {
          return <DiffView key={i} path={String(it.path ?? "")} oldText={typeof it.oldText === "string" ? it.oldText : null} newText={it.newText} />;
        }
        if (it.type === "terminal") {
          return (
            <div key={i} className="text-[13px] text-muted-foreground">
              [terminal output]
            </div>
          );
        }
        return null;
      })}
    </>
  );
}

function Status({ status }: { status: string }) {
  if (status === "completed") {
    return (
      <span className="flex items-center text-emerald-600 dark:text-emerald-400">
        <Check aria-hidden="true" className="size-4" />
        <span className="sr-only">completed</span>
      </span>
    );
  }
  if (status === "failed") return <Chip tone="red">failed</Chip>;
  if (status === "in_progress") {
    return (
      <Chip tone="violet" pulse>
        running
      </Chip>
    );
  }
  return <Chip>{status.replace("_", " ")}</Chip>;
}

export function ToolCard({ call, result, live, sessionId, truncated, stopped = false }: { call: ToolState | null; result: ToolState | null; live: ToolState | null; sessionId: string; truncated: boolean; stopped?: boolean }) {
  const show = useDisplay();
  const openFile = useContext(LinkResolver);
  const merged: ToolState = { ...(call ?? {}), ...(live ?? {}), ...(result ?? {}) };
  const title = typeof merged.title === "string" && merged.title ? merged.title : "Tool";
  const status = stopped ? "stopped" : typeof merged.status === "string" ? merged.status : "pending";
  const content = Array.isArray(merged.content) ? merged.content : [];
  const locations = Array.isArray(merged.locations) ? (merged.locations as Array<{ path?: unknown; line?: unknown }>) : [];
  const KindIcon = KIND_ICON[String(merged.kind ?? "")] ?? Wrench;
  return (
    <details data-slot="tool-row" className="group rounded-xl border bg-card/70 text-sm open:bg-card">
      <summary className="flex min-h-11 cursor-pointer list-none items-center gap-2.5 rounded-xl px-3 py-2 outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 [&::-webkit-details-marker]:hidden">
        <KindIcon aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate font-medium">
          <RemoteText text={show(title)} />
        </span>
        <Status status={status} />
        <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-90" />
      </summary>
      <div className="flex flex-col gap-2 border-t px-3 py-2.5">
        {locations.length ? (
          <div className="flex flex-col gap-0.5 font-mono text-xs text-muted-foreground">
            {locations.map((l, i) => {
              const path = String(l.path ?? "");
              const to = openFile?.(path) ?? null;
              const shown = (
                <>
                  <RemoteText text={show(path)} />
                  {typeof l.line === "number" ? `:${l.line}` : ""}
                </>
              );
              return to ? (
                <a key={i} href={to} className="w-fit break-all underline decoration-current/40 underline-offset-2 hover:text-foreground">
                  {shown}
                </a>
              ) : (
                <div key={i} className="break-all">
                  {shown}
                </div>
              );
            })}
          </div>
        ) : null}
        {merged.rawInput !== undefined ? (
          <>
            <div className={LABEL}>Input</div>
            <RawJson value={merged.rawInput} />
          </>
        ) : null}
        {content.length ? <ToolContent items={content} sessionId={sessionId} /> : null}
        {merged.rawOutput !== undefined && content.length === 0 ? (
          <>
            <div className={LABEL}>Output</div>
            <RawJson value={merged.rawOutput} />
          </>
        ) : null}
        {truncated ? <div className="text-[13px] text-muted-foreground">Long output was shortened.</div> : null}
      </div>
    </details>
  );
}
