import { useRef, useState } from "react";
import type { SessionUsage } from "../../contract.ts";
import { Modal } from "../kit.tsx";
import { PickPopover } from "../shared/Pick.tsx";
import { useLayout } from "../shell/layout.ts";

const number = (n: number): string => n.toLocaleString();

/** From here on a phone shows the ring, without its number: before that there is nothing to know. */
const PHONE_FROM = 0.5;
const FULL_FROM = 0.85;

function Facts({ usage, share }: { usage: SessionUsage; share: number }) {
  return (
    <div className="px-3 py-2 type-quiet text-muted-foreground max-md:px-0">
      <p className="type-row font-semibold text-foreground">{share}% of the context window is used</p>
      <p className="mt-1 tabular-nums">
        {number(usage.used)} of {number(usage.size)} tokens{typeof usage.costUsd === "number" ? `, $${usage.costUsd.toFixed(2)} so far` : ""}
      </p>
      <p className="mt-2">When it is full, the agent sums the conversation up and goes on.</p>
    </div>
  );
}

/**
 * How much of what the agent can keep in mind is used: a small ring beside the mode, with its number where there is
 * room. A ring alone that is a quarter full looks like something that loads.
 */
export function ContextRing({ usage }: { usage: SessionUsage | null | undefined }) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const phone = useLayout() === "phone";
  if (!usage || !(usage.size > 0) || !(usage.used >= 0)) return null;
  const part = Math.min(1, usage.used / usage.size);
  if (phone && part < PHONE_FROM) return null;
  const share = Math.round(part * 100);
  const facts = <Facts usage={usage} share={share} />;
  return (
    <>
      <button ref={button} type="button" data-slot="context" aria-label={`Context: ${share}% used`} aria-expanded={open} aria-haspopup="dialog" className="foot-button context-button" onClick={() => setOpen((now) => !now)}>
        <svg viewBox="0 0 20 20" aria-hidden="true" className="size-5 -rotate-90 fill-none stroke-[2.4]">
          <circle cx="10" cy="10" r="7.6" className="stroke-(--input)" />
          <circle cx="10" cy="10" r="7.6" pathLength={100} strokeDasharray={`${share} 100`} strokeLinecap="round" className={part >= FULL_FROM ? "stroke-destructive" : "stroke-muted-foreground"} />
        </svg>
        {phone ? null : (
          <span aria-hidden="true" className={part >= FULL_FROM ? "text-destructive" : undefined}>
            {share}%
          </span>
        )}
      </button>
      {phone ? (
        open ? (
          <Modal title="Context" slot="context-facts" onClose={() => setOpen(false)}>
            {facts}
          </Modal>
        ) : null
      ) : (
        <PickPopover open={open} chip={button} title="Context" slot="context-facts" side="top" align="start" onClose={() => setOpen(false)}>
          {facts}
        </PickPopover>
      )}
    </>
  );
}
