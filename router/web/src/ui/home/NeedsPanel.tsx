import { useLayoutEffect, useRef, useState } from "react";
import { ChevronRight } from "lucide-react";
import type { Machine } from "../../state/machines.ts";
import type { Need } from "../../state/needs.ts";
import { EDGE, Late, useGlide } from "./motion.tsx";
import { NeedItem } from "./NeedItem.tsx";
import { ASK_PANEL } from "./skeletons.tsx";
import { cn } from "@/lib/utils";

// The one panel that asks: everything that needs the owner, one card open and the others a line each. When a card is
// answered the next one opens in its place, so a full morning is one tap after the other in the same spot.

export interface Shown {
  /** The needs in the order they stand on the screen. */
  list: Need[];
  open: string | null;
}

/**
 * Which card is open, and in which order they stand. `before` is what was on the screen and `asked` the card the owner
 * has tapped. What stands over the open card stays there while it is open: something that comes in goes under it, so
 * that nothing moves away under a finger. When the open card has gone, the one after it opens where it was. `place` is
 * for an `asked` card whose answer did not get through: it stands where it stood, before the next one took its spot.
 */
export function arrange(needs: readonly Need[], before: Shown, asked: string | null, place: number | null = null): Shown {
  const now = new Map(needs.map((n) => [n.key, n]));
  const was = before.list.map((n) => n.key).filter((k) => place === null || k !== asked);
  if (place !== null && asked !== null) was.splice(place, 0, asked);
  let open = asked !== null && now.has(asked) ? asked : before.open;
  if (open === null || !now.has(open)) {
    const at = open === null ? -1 : was.indexOf(open);
    const over = was.slice(0, Math.max(0, at)).reverse();
    open = [...was.slice(at + 1), ...over].find((k) => now.has(k)) ?? needs[0]?.key ?? null;
  }
  const head = open === null ? [] : was.slice(0, was.indexOf(open) + 1).filter((k) => now.has(k));
  return { list: [...head.map((k) => now.get(k)!), ...needs.filter((n) => !head.includes(n.key))], open };
}

/**
 * `count` is how many there are, more than `needs` while some are on their way. `max` cards show, then one line leads to
 * all of them; without it all do.
 */
export function NeedsPanel({ needs, count, max = Infinity, machines, now }: { needs: readonly Need[]; count: number; max?: number; machines: readonly Machine[]; now: number }) {
  const before = useRef<Shown>({ list: [], open: null });
  // The card that was tapped, or the one that is back since its answer failed: then with the place it had.
  const [asked, setAsked] = useState<{ key: string; place: number | null } | null>(null);
  const shown = arrange(needs, before.current, asked?.key ?? null, asked?.place);
  const { open } = shown;
  const { list: parts, node: panel, edge } = useGlide<HTMLDivElement>();
  const focused = useRef<HTMLElement | null>(null);
  useLayoutEffect(() => {
    const was = before.current.open;
    before.current = shown;
    // Tapped once, gone since: when it comes back it does not open by itself.
    if (asked !== null && asked.key !== open) setAsked(null);
    else if (asked !== null && asked.place !== null) setAsked({ key: asked.key, place: null });
    // The focus went with its card, or with the line that has opened: it goes on at the words of the open card.
    if (was === null || was === open || !focused.current || focused.current.isConnected) return;
    focused.current = null;
    panel.current?.querySelector<HTMLElement>('[data-slot="need-open"] h3')?.focus({ preventScroll: true });
  });
  const list = shown.list.slice(0, max);
  const rest = max < Infinity ? count - list.length : 0;
  return (
    <div ref={parts} data-slot="needs-panel" data-ghosts className={ASK_PANEL} onFocus={(e) => void (focused.current = e.target)}>
      <Late value={before.current.open !== null}>
        {list.map((n, i) => (
          <NeedItem key={n.key} need={n} open={n.key === open} onOpen={() => setAsked({ key: n.key, place: null })} onBack={() => setAsked({ key: n.key, place: i })} machines={machines} now={now} />
        ))}
      </Late>
      {rest > 0 ? (
        <a
          href="#/needs"
          data-part="more"
          aria-label={`${rest} more: see all`}
          className={cn(
            "relative flex min-h-[52px] items-center justify-between gap-3 rounded-(--radius-panel) pr-[18px] pl-5 type-row font-semibold outline-none press focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset @2xl/page:pr-6 @2xl/page:pl-7",
            "before:absolute before:inset-x-5 before:top-0 before:h-px before:bg-(--ask-line) @2xl/page:before:inset-x-7",
          )}
        >
          {rest} more
          <ChevronRight aria-hidden="true" className="size-[18px] shrink-0" />
        </a>
      ) : null}
      <i ref={edge} aria-hidden="true" className={EDGE} />
    </div>
  );
}
