import { Fragment, useState } from "react";
import type { AcpContentBlock } from "../../contract.ts";
import { CopyButton } from "../../render/CodeBlock.tsx";
import { Markdown } from "../../render/Markdown.tsx";
import { Escaped, RemoteText } from "../../render/remoteText.tsx";
import { scrolls } from "../../render/scrolls.ts";
import { displayTokens } from "../../render/tokens.ts";
import type { RequestField } from "../../state/requestWords.ts";
import { useSpaces } from "../hooks.ts";
import { Picture } from "./Picture.tsx";
import { useHere } from "./context.ts";
import { cn } from "@/lib/utils";

// What a message or a tool's answer is made of (ACP content blocks).

const NOTE = "text-[13px] leading-5 text-muted-foreground";

export function useDisplay(): (s: string) => string {
  const spaces = useSpaces();
  return (s: string) => displayTokens(s, spaces);
}

/** A file as the session names it: from its own folder on, and whole where it is outside of that. */
export function usePathWords(): (path: string) => string {
  const show = useDisplay();
  const { session } = useHere();
  const own = session?.spaceId ? `@@LF_SPACE:${session.spaceId}@@/${session.cwd ? `${session.cwd}/` : ""}` : null;
  return (path) => show(own && path.startsWith(own) ? path.slice(own.length) : path);
}

/** So many lines of a text show before it is asked for whole. */
export const LINES = 12;

const textScrolls = scrolls("Text");

/**
 * Text as it is, in mono: a command's output, the words of a prompt of Lunafold's. A long one shows its beginning and a
 * button for the rest. `quiet` is for what came back, in the colour of second lines.
 */
export function PlainText({ text, quiet = false, lines = LINES, label = "Copy" }: { text: string; quiet?: boolean; lines?: number; label?: string }) {
  const show = useDisplay();
  const [open, setOpen] = useState(false);
  const all = show(text);
  const list = all.split("\n");
  // One or two lines more are shown at once: the button would take their place.
  const folded = !open && list.length > lines + 2;
  return (
    <>
      <div className="step-text" data-quiet={quiet || undefined}>
        <pre ref={textScrolls}>
          <Escaped text={folded ? list.slice(0, lines).join("\n") : all} />
        </pre>
        <CopyButton text={all} label={label} />
      </div>
      {folded ? (
        <button type="button" data-grows className="more-button" onClick={() => setOpen(true)}>
          Show all {list.length} lines
        </button>
      ) : null}
    </>
  );
}

/** Text whose end the hub left out. */
export function Shortened({ children = "Long text was shortened." }: { children?: string }) {
  return <p className={NOTE}>{children}</p>;
}

export function ContentView({ block, live }: { block: AcpContentBlock; live?: boolean }) {
  const { sessionId } = useHere();
  const show = useDisplay();
  switch (block.type) {
    case "text":
      return <Markdown source={show(block.text)} live={live} />;
    case "image":
      return <Picture source={{ sessionId, uri: block.uri, data: block.data, mimeType: block.mimeType }} alt="Picture from the session" />;
    case "audio":
      return <p className={NOTE}>A sound. It cannot be played here.</p>;
    case "resource_link":
      return (
        <p className={NOTE}>
          File: <RemoteText text={show(String(block.name ?? ""))} />
        </p>
      );
    case "resource": {
      const r = block.resource as { text?: unknown; uri?: unknown };
      if (typeof r.text === "string") return <PlainText text={r.text} />;
      return (
        <p className={NOTE}>
          File: <RemoteText text={show(String(r.uri ?? ""))} />
        </p>
      );
    }
    default:
      return null;
  }
}

/** A value of an input. A path, which is one long word, breaks after a folder and not inside a name. */
function Value({ text }: { text: string }) {
  if (/\s/.test(text) || !text.includes("/")) return <RemoteText text={text} />;
  return (
    <bdi className="remote">
      {text.split(/(?<=\/)/).map((piece, i) => (
        <Fragment key={i}>
          {i > 0 ? <wbr /> : null}
          <Escaped text={piece} />
        </Fragment>
      ))}
    </bdi>
  );
}

/** What is left of an input: each field by its name, with its value. */
export function Fields({ list, slot }: { list: readonly RequestField[]; slot?: string }) {
  const show = useDisplay();
  return list.length === 0 ? null : (
    <dl data-slot={slot} className="step-fields">
      {list.map((f) => (
        <div key={f.name} className="contents">
          <dt>
            <RemoteText text={f.name} />
          </dt>
          <dd>
            <Value text={show(f.value)} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** Data of the agent as JSON, exactly as it sent it. */
export function RawJson({ value, className }: { value: unknown; className?: string }) {
  let text: string;
  if (typeof value === "string") text = value;
  else {
    try {
      text = JSON.stringify(value, null, 2) ?? "";
    } catch {
      text = String(value);
    }
  }
  return (
    <div className={cn("contents", className)}>
      <PlainText text={text} />
    </div>
  );
}
