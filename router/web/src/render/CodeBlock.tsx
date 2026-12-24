import { memo, useEffect, useRef, useState } from "react";
import { Check, Copy } from "lucide-react";
import { Coloured, useColours } from "./colours.tsx";
import { scrolls } from "./scrolls.ts";
import "./code.css";
import { cn } from "@/lib/utils";

// Code in a message or a document: its language, a button that copies it, and its colours. The colours come a moment
// later than the code and change nothing but colours, so the block keeps its height.

const SHOWN_MS = 1600;

export const codeScrolls = scrolls("Code");

/** Puts text on the clipboard. A page without the right to (an old browser, no secure address) selects and copies it. */
export async function copyText(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const area = document.createElement("textarea");
    area.value = text;
    area.setAttribute("readonly", "");
    area.style.cssText = "position:fixed;top:0;opacity:0";
    document.body.append(area);
    area.select();
    const done = document.execCommand("copy");
    area.remove();
    if (!done) throw new Error("This browser did not copy it.");
  }
}

/** Copies, and says so for a moment. */
export function CopyButton({ text, label = "Copy", className }: { text: string | (() => string); label?: string; className?: string }) {
  const [state, setState] = useState<"idle" | "done" | "failed">("idle");
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const copy = async () => {
    clearTimeout(timer.current);
    try {
      await copyText(typeof text === "string" ? text : text());
      setState("done");
    } catch {
      setState("failed");
    }
    timer.current = setTimeout(() => setState("idle"), SHOWN_MS);
  };
  const Icon = state === "done" ? Check : Copy;
  return (
    <button type="button" data-slot="copy" data-state={state} aria-label={state === "done" ? "Copied" : label} title={state === "failed" ? "This browser did not copy it." : label} className={cn("copy-button", className)} onClick={() => void copy()}>
      <Icon key={state} aria-hidden="true" className={cn("size-4", state === "done" && "appear")} strokeWidth={state === "done" ? 2.4 : 1.8} />
    </button>
  );
}

/** The word over a block: "ts", "bash". What an agent writes after the fence can be anything, so it is cut short. */
const wordOf = (lang: string | undefined): string => (lang ?? "").trim().split(/[\s,{]/)[0]!.slice(0, 20);

/** `live`: it is still being written. */
export const CodeBlock = memo(function CodeBlock({ text, lang, live = false }: { text: string; lang?: string; live?: boolean }) {
  const word = wordOf(lang);
  const colours = useColours(text, word || null, live);
  return (
    <div data-slot="code-block" className="code-block" data-bare={word === "" || undefined}>
      {word ? <span className="code-word">{word}</span> : null}
      <CopyButton text={text} label="Copy the code" className="code-copy" />
      <pre ref={codeScrolls} className="md-code" data-lang={word || undefined}>
        <code>
          <Coloured text={text} colours={colours} />
        </code>
      </pre>
    </div>
  );
});
