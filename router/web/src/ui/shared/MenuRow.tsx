import { useContext, useId, useState, type ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { reportError, Spinner } from "../kit.tsx";
import { MenuWays } from "./Menu.tsx";
import { cn } from "@/lib/utils";

// The rows of a menu (Menu.tsx).

const ROW =
  "flex min-h-12 w-full items-center gap-3.5 rounded-[14px] px-3 py-1.5 text-left type-row font-medium outline-none transition-colors duration-(--motion-fast) hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset active:bg-accent aria-disabled:opacity-60 [&>svg]:size-5 [&>svg]:shrink-0 [&>svg]:text-muted-foreground";

/**
 * One action. `href` leads somewhere; `opens` marks one that shows a sheet in the menu's place; `waits` keeps the menu
 * with a busy row until the action is done, for one that may fail before anything shows, and for good when it answers
 * false: nothing was done. `off` says why a row cannot be pressed now, under its name.
 */
export function MenuRow({
  icon: Icon,
  danger = false,
  href,
  opens = false,
  waits = false,
  note,
  off,
  hint = off,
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
  off?: string;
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
    if (busy || off) return;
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
    <button type="button" data-slot="menu-row" aria-busy={busy || undefined} aria-disabled={busy || off !== undefined || undefined} onClick={() => void run()} className={look} {...named}>
      {inside}
    </button>
  );
}

/** Between two kinds of rows. */
export function MenuRule() {
  return <div role="separator" className="mx-3 my-1.5 h-px bg-border" />;
}
