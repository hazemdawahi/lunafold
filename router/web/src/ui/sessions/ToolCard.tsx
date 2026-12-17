import type { AcpContentBlock } from "../../contract.ts";
import { Escaped, RemoteText } from "../../render/remoteText.tsx";
import type { ToolState } from "../../state/chatView.ts";
import { Icon, Pill } from "../kit.tsx";
import { ContentView, RawJson, useDisplay } from "./content.tsx";

// A tool call with its result and live progress (stream.md §8.3–§8.6).

const STATUS_KIND: Record<string, string> = { completed: "ok", failed: "danger", in_progress: "accent", pending: "" };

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
  return (
    <div>
      <div class="small-text mono">
        <RemoteText text={show(path)} />
      </div>
      <pre>
        {removed.map((l, i) => (
          <div key={`r${i}`} style={{ color: "var(--danger)" }}>
            - <Escaped text={show(l)} />
          </div>
        ))}
        {added.map((l, i) => (
          <div key={`a${i}`} style={{ color: "var(--ok)" }}>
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
        if (it.type === "terminal") return <div key={i} class="muted small-text">[terminal output]</div>;
        return null;
      })}
    </>
  );
}

export function ToolCard({ call, result, live, sessionId, truncated }: { call: ToolState | null; result: ToolState | null; live: ToolState | null; sessionId: string; truncated: boolean }) {
  const show = useDisplay();
  const merged: ToolState = { ...(call ?? {}), ...(live ?? {}), ...(result ?? {}) };
  const title = typeof merged.title === "string" && merged.title ? merged.title : "Tool";
  const status = typeof merged.status === "string" ? merged.status : "pending";
  const content = Array.isArray(merged.content) ? merged.content : [];
  const locations = Array.isArray(merged.locations) ? (merged.locations as Array<{ path?: unknown; line?: unknown }>) : [];
  return (
    <details class="tool">
      <summary>
        <Icon name={merged.kind === "edit" ? "edit" : merged.kind === "execute" ? "status" : "file"} size={18} />
        <span class="tool-title">
          <RemoteText text={show(title)} />
        </span>
        <Pill kind={STATUS_KIND[status] ?? ""}>{status.replace("_", " ")}</Pill>
      </summary>
      <div class="tool-body">
        {locations.length ? (
          <div class="small-text muted">
            {locations.map((l, i) => (
              <div key={i}>
                <RemoteText text={show(String(l.path ?? ""))} />
                {typeof l.line === "number" ? `:${l.line}` : ""}
              </div>
            ))}
          </div>
        ) : null}
        {merged.rawInput !== undefined ? (
          <>
            <div class="small-text muted">Input</div>
            <RawJson value={merged.rawInput} />
          </>
        ) : null}
        {content.length ? <ToolContent items={content} sessionId={sessionId} /> : null}
        {merged.rawOutput !== undefined && content.length === 0 ? (
          <>
            <div class="small-text muted">Output</div>
            <RawJson value={merged.rawOutput} />
          </>
        ) : null}
        {truncated ? <div class="small-text muted">Long output was shortened.</div> : null}
      </div>
    </details>
  );
}
