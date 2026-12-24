import { createContext, useRef, useState, type ReactNode } from "react";
import { Ellipsis } from "lucide-react";
import { Modal, useModalClose } from "../kit.tsx";
import { useLayout } from "../shell/layout.ts";
import { part } from "../shell/part.tsx";
import { HEADER_ICON } from "../shell/ScreenHeader.tsx";
import { useMenuArrows } from "./arrows.ts";
import { popovers } from "./Pick.tsx";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// What can be done with a session, a project, a folder or a file, behind its three dots: a popover at the button from
// 768 px, a sheet under that. A row answers with one tap: the menu goes and its action runs. A row that opens a sheet of
// its own takes the menu's place at once, and the focus comes back to the dots when that sheet closes (kit.tsx useOpener).
// The rows are in MenuRow.tsx: they come with what is behind the dots, which no first screen shows.

/** The panel places itself with code of its own, which a phone never needs. */
const MenuPopover = part(popovers, (m) => m.MenuPopover, () => null);

interface Ways {
  /** With its way out. */
  close: () => void;
  /** At once: something else opens in its place. */
  swap: () => void;
}
/** Read by the rows (MenuRow.tsx). */
export const MenuWays = createContext<Ways>({ close: () => undefined, swap: () => undefined });

/** The rows: the arrow keys go through them wherever the focus is in the menu. */
function Rows({ className, children }: { className?: string; children: ReactNode }) {
  const list = useRef<HTMLDivElement>(null);
  useMenuArrows(list);
  return (
    <div ref={list} className={cn("flex flex-col", className)}>
      {children}
    </div>
  );
}

function InSheet({ onSwap, children }: { onSwap: () => void; children: ReactNode }) {
  const close = useModalClose();
  return (
    <MenuWays.Provider value={{ close, swap: onSwap }}>
      <Rows className="-mx-3">{children}</Rows>
    </MenuWays.Provider>
  );
}

/**
 * `label` names the button ("Folder actions"), `title` what the menu is about: the folder's name. `description` is a line
 * under the title of a sheet, for a name that is long. `onNear` runs when the button is about to be pressed, to have ready
 * what the rows need. `gap` is the room between the dots and the menu, where something taller stands beside them.
 */
export function Menu({
  label,
  title,
  description,
  slot = "menu",
  gap,
  disabled = false,
  className,
  onNear,
  children,
}: {
  label: string;
  title: string;
  description?: string;
  slot?: string;
  gap?: number;
  disabled?: boolean;
  className?: string;
  onNear?: () => void;
  children: ReactNode;
}) {
  const wide = useLayout() !== "phone";
  const button = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  // Each opening is another panel, so that each one knows what had the focus before it.
  const [times, setTimes] = useState(0);
  const close = () => setOpen(false);
  const near = () => {
    if (wide) MenuPopover.preload();
    onNear?.();
  };
  const toggle = () => {
    // Safari gives a tapped button no focus: the menu would not know where to give it back.
    button.current?.focus({ preventScroll: true });
    if (!open) setTimes((n) => n + 1);
    setOpen(!open);
  };
  return (
    <>
      <Button
        ref={button}
        variant="ghost"
        size="icon-lg"
        aria-label={label}
        aria-haspopup="dialog"
        aria-expanded={open}
        disabled={disabled}
        onPointerEnter={near}
        onPointerDown={near}
        onFocus={near}
        onClick={toggle}
        // The last one in a phone's bar: its dots end where the back arrow at the other side begins.
        className={cn(HEADER_ICON, "shrink-0 rounded-full press max-md:last:-mr-1.5", className)}
      >
        <Ellipsis aria-hidden="true" className="size-5 fill-current" strokeWidth={0.7} />
      </Button>
      {wide && times > 0 ? (
        <MenuPopover key={times} title={title} description={description} slot={slot} gap={gap} button={button} open={open} onClose={close}>
          <MenuWays.Provider value={{ close, swap: close }}>
            <Rows>{children}</Rows>
          </MenuWays.Provider>
        </MenuPopover>
      ) : null}
      {!wide && open ? (
        <Modal title={title} description={description ? <span className="line-clamp-2 [overflow-wrap:anywhere]">{description}</span> : undefined} slot={slot} onClose={close}>
          <InSheet onSwap={close}>{children}</InSheet>
        </Modal>
      ) : null}
    </>
  );
}
