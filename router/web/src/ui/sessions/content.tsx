import { useEffect, useState } from "react";
import type { AcpContentBlock } from "../../contract.ts";
import { send } from "../../api/http.ts";
import { filesApi } from "../../api/routes.ts";
import { blobUrlFor } from "../../files/blobPolicy.ts";
import { Markdown } from "../../render/Markdown.tsx";
import { Escaped, RemoteText } from "../../render/remoteText.tsx";
import { displayTokens } from "../../render/tokens.ts";
import { useSpaces } from "../hooks.ts";
import { cn } from "@/lib/utils";

// ACP content blocks in chat messages and tool output.

const BLOB_URI = /^lunafold-blob:([0-9a-f]{64})$/;

/** Verbatim text of the agent (tool input and output, prompts): monospace, wrapped, scrolls when long. */
export const PRE = "max-h-72 overflow-auto rounded-lg bg-muted/70 px-3 py-2 font-mono text-[12.5px] leading-relaxed break-words whitespace-pre-wrap";
const NOTE = "text-[13px] text-muted-foreground";

export function useDisplay(): (s: string) => string {
  const spaces = useSpaces();
  return (s: string) => displayTokens(s, spaces);
}

/** Images are offloaded (`lunafold-blob:<sha256>`, stream.md §8.7) and shown through blob URLs of their own type. */
export function BlobImage({ sessionId, uri, data, mimeType, alt }: { sessionId: string; uri?: string | null; data?: string; mimeType: string; alt: string }) {
  const [url, setUrl] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let made: string | null = null;
    let live = true;
    const load = async (): Promise<BlobPart> => {
      const m = uri ? BLOB_URI.exec(uri) : null;
      if (m) {
        const res = await send("GET", filesApi.blobUrl(m[1]!, sessionId), { retries: 2 });
        return await res.arrayBuffer();
      }
      if (data) return Uint8Array.from(atob(data), (c) => c.charCodeAt(0));
      throw new Error("no image data");
    };
    load().then(
      (bytes) => {
        if (!live) return;
        try {
          made = blobUrlFor(bytes, mimeType);
          setUrl(made);
        } catch {
          setFailed(true);
        }
      },
      () => live && setFailed(true),
    );
    return () => {
      live = false;
      if (made) URL.revokeObjectURL(made);
    };
  }, [sessionId, uri, data, mimeType]);
  if (failed) return <span className={NOTE}>[image unavailable]</span>;
  if (!url) return <span className={NOTE}>[loading image]</span>;
  return <img className="mx-auto block h-auto max-h-[50dvh] max-w-full rounded-lg" src={url} alt={alt} loading="lazy" />;
}

export function ContentView({ block, sessionId, plain }: { block: AcpContentBlock; sessionId: string; plain?: boolean }) {
  const show = useDisplay();
  switch (block.type) {
    case "text":
      return plain ? <pre className={PRE}>{<Escaped text={show(block.text)} />}</pre> : <Markdown source={show(block.text)} />;
    case "image":
      return <BlobImage sessionId={sessionId} uri={block.uri ?? null} data={block.data} mimeType={block.mimeType} alt="Image from the session" />;
    case "audio":
      return <span className={NOTE}>[audio]</span>;
    case "resource_link":
      return (
        <span className={NOTE}>
          [file <RemoteText text={show(String(block.name ?? ""))} />]
        </span>
      );
    case "resource": {
      const r = block.resource as { text?: unknown; uri?: unknown };
      if (typeof r.text === "string") return <pre className={PRE}>{<Escaped text={show(r.text)} />}</pre>;
      return (
        <span className={NOTE}>
          [resource <RemoteText text={show(String(r.uri ?? ""))} />]
        </span>
      );
    }
    default:
      return null;
  }
}

/** Pretty JSON of agent data, shown verbatim (escaped hidden characters, tokens as names). `className` adds to its box. */
export function RawJson({ value, className }: { value: unknown; className?: string }) {
  const show = useDisplay();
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
    <pre className={cn(PRE, className)}>
      <Escaped text={show(text)} />
    </pre>
  );
}
