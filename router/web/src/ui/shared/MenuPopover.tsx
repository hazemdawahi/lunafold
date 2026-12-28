import type { ReactNode, RefObject } from "react";
import { focusIsLost } from "../focus.ts";
import { focusBack, useOpener } from "../dialogFrame.ts";
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover";

/** The panel of a Menu (Menu.tsx) from 768 px: at its three dots. What it is about stands beside it on the page. */
export function MenuPopover({
  title,
  description,
  slot,
  gap = 8,
  button,
  open,
  onClose,
  children,
}: {
  title: string;
  description?: string;
  slot: string;
  gap?: number;
  button: RefObject<HTMLButtonElement | null>;
  open: boolean;
  onClose: () => void;
  children: ReactNode;
}) {
  const { opener, frame } = useOpener();
  return (
    <Popover open={open} onOpenChange={(now) => !now && onClose()}>
      <PopoverAnchor virtualRef={button as RefObject<HTMLButtonElement>} />
      <PopoverContent
        ref={frame}
        data-slot={slot}
        aria-label={title}
        aria-description={description}
        align="end"
        sideOffset={gap}
        collisionPadding={16}
        // A press on the dots is the button's: it closes the menu, and does not open it again.
        onInteractOutside={(e) => {
          if (e.target instanceof Node && button.current?.contains(e.target)) e.preventDefault();
        }}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          // Its dots can have gone with their row: then the list has it.
          if (focusIsLost()) focusBack(button.current ?? opener);
        }}
        className="max-h-(--radix-popover-content-available-height) w-[320px] overflow-y-auto overscroll-contain p-2 ease-out-soft data-[state=closed]:duration-(--motion-fast) data-[state=closed]:zoom-out-97 data-[state=open]:duration-(--motion-base) data-[state=open]:zoom-in-97"
      >
        {children}
      </PopoverContent>
    </Popover>
  );
}
