import { useEffect, useRef, useState } from "react";
import { Check, Copy } from "lucide-react";
import { toast } from "../../state/app.ts";
import { Button, type ButtonLook } from "../kit.tsx";
import { cn } from "@/lib/utils";

/** So long the button says that it did it. */
const SAID_MS = 2000;

/**
 * Copies `text`, and says so in its own place: "Copied". `what` names it ("Password"): for a screen reader, as a page can
 * have three of them, and when the browser refuses. It has room for either word, so nothing beside it moves.
 */
export function CopyButton({ text, what, className, ...look }: ButtonLook & { text: string; what: string }) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      toast(`${what} not copied. Select the text and copy it.`, "error");
      return;
    }
    setCopied(true);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setCopied(false), SAID_MS);
  };
  return (
    <Button type="button" {...look} data-slot="copy-button" aria-label={copied ? "Copied" : `Copy ${what.toLowerCase()}`} className={cn("w-[104px] shrink-0 px-0 has-[>svg]:px-0", className)} onClick={() => void copy()}>
      {copied ? <Check aria-hidden="true" className="size-4 appear" /> : <Copy aria-hidden="true" className="size-4" />}
      <span className="grid *:[grid-area:1/1]">
        <span className={copied ? "invisible" : undefined}>Copy</span>
        <span role="status" className={copied ? undefined : "invisible"}>
          {copied ? "Copied" : ""}
        </span>
      </span>
    </Button>
  );
}
