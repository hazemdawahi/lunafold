import { createContext, useContext, useId, useRef, useState, type ReactNode } from "react";
import { Ellipsis, type LucideIcon } from "lucide-react";
import { Modal, reportError, Spinner, useModalClose } from "../kit.tsx";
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

/** The panel places itself with code of its own, which a phone never needs. */
const MenuPopover = part(popovers, (m) => m.MenuPopover, () => null);

interface Ways {
  /** With its way out. */
  close: () => void;
  /** At once: something else opens in its place. */
  swap: () => void;
}
const MenuWays = createContext<Ways>({ close: () => undefined, swap: () => undefined });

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

const ROW =
  "flex min-h-12 w-full items-center gap-3.5 rounded-[14px] px-3 py-1.5 text-left type-row font-medium outline-none transition-colors duration-(--motion-fast) hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset active:bg-accent aria-disabled:opacity-60 [&>svg]:size-5 [&>svg]:shrink-0 [&>svg]:text-muted-foreground";

/**
 * One action. `href` leads somewhere; `opens` marks one that shows a sheet in the menu's place; `waits` keeps the menu
 * with a busy row until the action is done, for one that may fail before anything shows, and for good when it answers
 * false: nothing was done.
 */
export function MenuRow({
  icon: Icon,
  danger = false,
  href,
  opens = false,
  waits = false,
  note,
  hint,
  onClick,
  children,
}: {
  icon: LucideIcon;
  danger?: boolean;
  href?: string;
  opens?: boolean;
  waits?: boolean;
  /** A word at the right of the row. */
  note?: ReactNode;
  /** A line under its name, for what the name does not say. */
  hint?: string;
  onClick?: () => Promise<unknown> | unknown;
  children: ReactNode;
}) {
  const { close, swap } = useContext(MenuWays);
  const [busy, setBusy] = useState(false);
  const id = useId();
  const named = hint ? { "aria-labelledby": `${id}n`, "aria-describedby": `${id}h` } : {};
  const look = cn(ROW, danger && "text-destructive hover:bg-destructive/10 active:bg-destructive/10 [&>svg]:text-destructive");
  const inside = (
    <>
      {busy ? <Spinner label="Working" /> : <Icon aria-hidden="true" strokeWidth={1.8} />}
      <span className="min-w-0 flex-1">
        <span id={hint ? `${id}n` : undefined} className="block">
          {children}
        </span>
        {hint ? (
          <span id={`${id}h`} className="block type-quiet font-normal text-pretty text-muted-foreground">
            {hint}
          </span>
        ) : null}
      </span>
      {note ? <span className="shrink-0 type-quiet font-normal text-muted-foreground">{note}</span> : null}
    </>
  );
  if (href !== undefined) {
    return (
      <a data-slot="menu-row" href={href} onClick={close} className={look} {...named}>
        {inside}
      </a>
    );
  }
  const run = async () => {
    if (busy) return;
    if (opens) swap();
    else if (!waits) close();
    else setBusy(true);
    try {
      const done = await onClick?.();
      if (waits && done !== false) close();
    } catch (e) {
      reportError(e);
    } finally {
      if (waits) setBusy(false);
    }
  };
  return (
    <button type="button" data-slot="menu-row" aria-busy={busy || undefined} aria-disabled={busy || undefined} onClick={() => void run()} className={look} {...named}>
      {inside}
    </button>
  );
}

/** Between two kinds of rows. */
export function MenuRule() {
  return <div role="separator" className="mx-3 my-1.5 h-px bg-border" />;
}
