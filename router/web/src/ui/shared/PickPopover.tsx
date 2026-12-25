import type { ReactNode, RefObject } from "react";
import { byFinger } from "../device.ts";
import { focusIsLost } from "../focus.ts";
import { useOpener } from "../dialogFrame.ts";
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover";
import { cn } from "@/lib/utils";

/**
 * The list of a Pick (Pick.tsx) from 768 px: a popover at its chip, which stays the chip whatever the width. The field
 * over it says what it is a list of, so its title is there for a screen reader only.
 */
export function PickPopover({
  open,
  chip,
  title,
  description,
  slot,
  side,
  align,
  // Two of the four fields of New session's bar: a list ends where its field's neighbour ends.
  width = "w-[368px]",
  onClose,
  children,
}: {
  open: boolean;
  chip: RefObject<HTMLButtonElement | null>;
  title: string;
  description?: string;
  slot: string;
  side: "top" | "bottom";
  align: "start" | "end";
  width?: string;
  onClose: () => void;
  children: ReactNode;
}) {
  // A row can open a card of its own (the owner's yes, an unlock): the focus comes back to the chip when that closes.
  const { frame } = useOpener();
  return (
    <Popover open={open} onOpenChange={(now) => !now && onClose()}>
      <PopoverAnchor virtualRef={chip as RefObject<HTMLButtonElement>} />
      <PopoverContent
        ref={frame}
        data-slot={slot}
        aria-label={title}
        side={side}
        align={align}
        sideOffset={8}
        collisionPadding={16}
        // The arrows start at the one in use. A field over the rows comes first, but not under a finger: it would raise
        // the keyboard over the list.
        onOpenAutoFocus={(e) => {
          const list = e.currentTarget as HTMLElement;
          const field = byFinger() ? null : list.querySelector("input");
          const to = field ?? list.querySelector<HTMLElement>("[data-pick-row][aria-pressed='true']") ?? list.querySelector<HTMLElement>("[data-pick-row]");
          if (!to) return;
          e.preventDefault();
          to.focus({ preventScroll: true });
        }}
        // A press on the chip itself is the chip's: it closes the list, and does not open it again.
        onInteractOutside={(e) => {
          if (e.target instanceof Node && chip.current?.contains(e.target)) e.preventDefault();
        }}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          if (focusIsLost()) chip.current?.focus({ preventScroll: true });
        }}
        className={cn(
          "max-h-(--radix-popover-content-available-height) max-w-[calc(100vw-2rem)] overflow-y-auto overscroll-contain rounded-[22px] border-0 p-2 shadow-[shadow:var(--edge),var(--pop)] ease-out-soft data-[state=closed]:duration-(--motion-fast) data-[state=closed]:zoom-out-97 data-[state=open]:duration-(--motion-base) data-[state=open]:zoom-in-97",
          width,
        )}
      >
        {description ? <p className="px-3 pt-1.5 pb-1 type-label leading-[18px] text-muted-foreground">{description}</p> : null}
        {children}
      </PopoverContent>
    </Popover>
  );
}
