import { createContext, useContext, useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode, type Ref } from "react";
import { Check, ChevronDown, type LucideIcon } from "lucide-react";
import "../../look.css";
import { Modal, useModalClose } from "../kit.tsx";
import { useLayout } from "../shell/layout.ts";
import { part } from "../shell/part.tsx";
import { ChipButton } from "./Chip.tsx";
import { Waiting } from "./Skeletons.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// One list for every choice: the project, the agent, the machine, the model, the permission mode. From 768 px it is a
// popover at its field, under that a sheet. A row is the choice: one tap, no button in it, no text under it. The list
// closes when the window crosses 768 px: a pick is one tap, there is nothing in it to keep.

/** A popover places itself with code of its own, which a phone never needs. A menu has the same (Menu.tsx). */
export const popovers = () => import("../shell/parts/popover.ts");
export const PickPopover = part(popovers, (m) => m.PickPopover, () => null);

const lists = () => import("../shell/parts/picks.ts");
const ListWaiting = () => <PickWaiting />;
/** The lists of an open session's bar (PickLists.tsx). */
export const MachineList = part(lists, (m) => m.MachineList, ListWaiting);
export const AgentList = part(lists, (m) => m.AgentList, ListWaiting);
export const ModelList = part(lists, (m) => m.ModelList, ListWaiting);
/** The same for the next session of a project (StartLists.tsx). */
export const StartMachines = part(lists, (m) => m.StartMachines, ListWaiting);
export const StartAgents = part(lists, (m) => m.StartAgents, ListWaiting);
export const StartModels = part(lists, (m) => m.StartModels, ListWaiting);

/** Called once the page is idle (shell/screens.tsx): the first list opens at once. They are one download. */
export function preloadPicks(): void {
  for (const list of [MachineList, AgentList, ModelList, StartMachines, StartAgents, StartModels]) list.preload();
  if (window.innerWidth >= 768) PickPopover.preload();
}

const PickClose = createContext<() => void>(() => undefined);

/** For what is inside a Pick and is no PickRow: closes it. */
export function usePickClose(): () => void {
  return useContext(PickClose);
}

/** The sheet's own way out (kit.tsx), for what is inside. */
function InSheet({ children }: { children: ReactNode }) {
  return <PickClose.Provider value={useModalClose()}>{children}</PickClose.Provider>;
}

/** The arrows go from row to row, as in a menu; from a field over the rows, down goes to the first. */
function Rows({ className, children }: { className?: string; children: ReactNode }) {
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const typing = e.target instanceof HTMLInputElement;
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key) || (typing && e.key !== "ArrowDown")) return;
    const rows = [...e.currentTarget.querySelectorAll<HTMLElement>("[data-pick-row]")];
    if (rows.length === 0) return;
    e.preventDefault();
    const at = rows.indexOf(document.activeElement as HTMLElement);
    const to = e.key === "Home" ? 0 : e.key === "End" ? rows.length - 1 : (at + (e.key === "ArrowDown" ? 1 : at < 0 ? 0 : -1) + rows.length) % rows.length;
    rows[to]!.focus();
  };
  return (
    <div data-slot="pick-rows" className={cn("flex min-w-0 flex-col", className)} onKeyDown={onKeyDown}>
      {children}
    </div>
  );
}

type ChipMarks = { "aria-busy"?: boolean } & { [name: `data-${string}`]: string | undefined };

interface Trigger {
  ref: Ref<HTMLButtonElement>;
  "aria-label": string;
  "aria-expanded": boolean;
  "aria-haspopup": "dialog";
  "data-pick"?: string;
  disabled: boolean;
  onClick: () => void;
}

/** A field of the bar (Bar.tsx) that opens its list: a wash behind it while it is open or under the mouse. */
function FieldButton({ className, children, ...props }: Trigger & { className?: string; children: ReactNode }) {
  return (
    <button
      type="button"
      data-slot="field-button"
      className={cn(
        "relative isolate outline-none press after:absolute after:inset-1 after:-z-10 after:rounded-xl after:bg-accent after:opacity-0 after:transition-opacity after:duration-(--motion-fast) hover:after:opacity-100 focus-visible:after:opacity-100 focus-visible:after:ring-[3px] focus-visible:after:ring-ring/60 disabled:opacity-60 aria-expanded:after:opacity-100",
        className,
      )}
      {...props}
    >
      {children}
      {/* At the height of the value: a lower field sets --arrow. */}
      <ChevronDown aria-hidden="true" className="absolute top-(--arrow,29px) right-3 size-4 text-muted-foreground" />
    </button>
  );
}

export function Pick({
  chip,
  name,
  title,
  description,
  slot,
  side = "bottom",
  align = "start",
  disabled = false,
  field = false,
  width,
  className,
  marks,
  children,
}: {
  /** What the chip or the field shows. */
  chip: ReactNode;
  /** Its name for a screen reader: "Machine: build-box". */
  name: string;
  /** The list's title. */
  title: string;
  description?: string;
  slot?: string;
  /** Where the popover opens: over a chip under the prompt box, else below its chip. */
  side?: "top" | "bottom";
  align?: "start" | "end";
  disabled?: boolean;
  /** A field of the bar and not a chip of its own (Bar.tsx). */
  field?: boolean;
  /** How wide the popover is, as a class; 368 px when it is not given. */
  width?: string;
  /** For the chip or the field. */
  className?: string;
  /** What else the chip says of itself: that it is busy, or its tone. */
  marks?: ChipMarks;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const wide = useLayout() !== "phone";
  const button = useRef<HTMLButtonElement>(null);
  // Once it has opened it stays in the page, closed, so that it can play its way out.
  const used = useRef(false);
  if (open && wide) used.current = true;
  useEffect(() => setOpen(false), [wide]);
  const close = () => setOpen(false);
  const trigger: Trigger = { ref: button, "aria-label": name, "aria-expanded": open, "aria-haspopup": "dialog", "data-pick": slot, disabled, onClick: () => setOpen((now) => !now) };
  return (
    <>
      {field ? (
        <FieldButton {...trigger} className={className}>
          {chip}
        </FieldButton>
      ) : (
        <ChipButton {...trigger} {...marks} className={className}>
          {chip}
        </ChipButton>
      )}
      {used.current && wide ? (
        <PickPopover open={open} chip={button} title={title} description={description} slot={slot ?? "pick"} side={side} align={align} width={width} onClose={close}>
          <PickClose.Provider value={close}>
            <Rows>{children}</Rows>
          </PickClose.Provider>
        </PickPopover>
      ) : null}
      {open && !wide ? (
        <Modal title={title} description={description} slot={slot ?? "pick"} onClose={close}>
          <InSheet>
            <Rows className="-mx-3">{children}</Rows>
          </InSheet>
        </Modal>
      ) : null}
    </>
  );
}

/** The name of a group of choices in a Pick: an agent over its models. */
export function PickGroup({ icon: Icon, title, note, children }: { icon?: LucideIcon; title: ReactNode; note?: ReactNode; children: ReactNode }) {
  const id = useId();
  return (
    <div role="group" aria-labelledby={id} className="flex min-w-0 flex-col not-first:mt-1.5">
      <p id={id} className="flex min-w-0 items-center gap-2 px-3 pt-1.5 pb-0.5 text-[13px] leading-5 font-semibold text-muted-foreground">
        {Icon ? <Icon aria-hidden="true" className="size-4 shrink-0" /> : null}
        <span className="min-w-0 truncate">{title}</span>
        {note ? <span className="shrink-0 font-normal">{note}</span> : null}
      </p>
      {children}
    </div>
  );
}

/** The row that was pressed shows it for a moment, then the list goes. What was chosen counts from the press on. */
const PRESSED_MS = 140;

const PICK_ROW = "flex min-h-[58px] w-full min-w-0 items-center gap-3.5 rounded-2xl px-3 py-2 text-left md:min-h-12 md:rounded-[14px]";
const PICK_BUTTON = "outline-none press hover:bg-accent/60 focus-visible:bg-accent/60 focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset disabled:opacity-60";

/** The rows of a list that is on its way: the same height, with a bar for each name. */
export function PickWaiting({ rows = 3 }: { rows?: number }) {
  return (
    <Waiting>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className={PICK_ROW}>
          <Skeleton className="size-[22px] shrink-0 rounded-md bg-(--bone)" />
          <Skeleton className={cn("h-3 rounded-full bg-(--bone)", ["w-28", "w-36", "w-24", "w-32"][i % 4])} />
        </div>
      ))}
    </Waiting>
  );
}

/** A row that leads on instead of choosing, quieter than the others: "Another folder", "Connect a machine". */
export function PickMore({ icon: Icon, after: After, href, onClick, slot, children }: { icon: LucideIcon; /** At the right: where it leads. */ after?: LucideIcon; href?: string; onClick?: () => void; slot?: string; children: ReactNode }) {
  const look = cn(PICK_ROW, PICK_BUTTON, "type-row font-medium text-muted-foreground");
  const inside = (
    <>
      <Icon aria-hidden="true" strokeWidth={1.8} className="size-[22px] shrink-0" />
      <span className="min-w-0 flex-1 truncate">{children}</span>
      {After ? <After aria-hidden="true" className="size-4 shrink-0" /> : null}
    </>
  );
  return href ? (
    <a href={href} data-slot={slot} data-pick-row className={look}>
      {inside}
    </a>
  ) : (
    <button type="button" data-slot={slot} data-pick-row onClick={onClick} className={look}>
      {inside}
    </button>
  );
}

/** The gold disc of the one in use. On the narrowest phone it stands closer, so that a model's name keeps its one line. */
function Chosen() {
  return (
    <span aria-hidden="true" data-slot="chosen" className="grid size-[22px] shrink-0 place-items-center rounded-full bg-(--gold) text-(--gold-ink) max-[340px]:-ml-1.5">
      <Check className="size-3.5" strokeWidth={3} />
    </span>
  );
}

/**
 * One line of a Pick: an icon, a name with one short `note` beside it, and at the right a state where it is not the
 * normal one (`aside`) and the gold check of the one in use. With `onPick` the whole line is the button that chooses it
 * and closes the list; without it the line only says something, in a quieter colour.
 */
export function PickRow({
  icon: Icon,
  mark,
  title,
  note,
  line,
  aside,
  current = false,
  disabled = false,
  onPick,
  children,
  slot = "pick-row",
}: {
  icon?: LucideIcon;
  /** Something else in the icon's place. */
  mark?: ReactNode;
  title: ReactNode;
  note?: ReactNode;
  /** A second line, where the name and the note do not say enough. */
  line?: ReactNode;
  aside?: ReactNode;
  current?: boolean;
  disabled?: boolean;
  onPick?: () => void;
  children?: ReactNode;
  slot?: string;
}) {
  const close = usePickClose();
  const [pressed, setPressed] = useState(false);
  const leaving = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(leaving.current), []);
  // Quieter than the name in whatever colour the row has: its own, the muted one, or white while it is pressed.
  const quiet = onPick || current ? "opacity-75" : "";
  const inside = (
    <>
      {Icon ? <Icon aria-hidden="true" strokeWidth={1.8} className="size-[22px] shrink-0 opacity-75" /> : mark}
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-baseline gap-2.5 max-[340px]:gap-2">
          {/* A long name takes a second line: it stands whole here, whatever a place with less room does. */}
          <span className="line-clamp-2 min-w-0 type-row font-semibold [overflow-wrap:anywhere]">{title}</span>
          {note ? <span className={cn("shrink-0 type-quiet", quiet)}>{note}</span> : null}
        </span>
        {line ? <span className={cn("mt-0.5 block type-label leading-[18px] text-pretty", quiet)}>{line}</span> : null}
      </span>
      {aside ? <span className="flex shrink-0 items-center gap-1.5 type-quiet text-muted-foreground [&>svg]:size-[15px]">{aside}</span> : null}
      {current ? <Chosen /> : null}
      {children ? <span className="shrink-0">{children}</span> : null}
    </>
  );
  if (!onPick) {
    return (
      <div data-slot={slot} aria-current={current || undefined} className={cn(PICK_ROW, !current && "text-muted-foreground")}>
        {inside}
      </div>
    );
  }
  const pick = () => {
    if (leaving.current !== undefined) return;
    // The one in use already has nothing to show: the list just goes. Any other is the one in use from here on.
    setPressed(!current);
    leaving.current = setTimeout(close, current ? 0 : PRESSED_MS);
    onPick();
  };
  return (
    <button
      type="button"
      data-slot={slot}
      data-pick-row
      data-pressed={pressed || undefined}
      aria-pressed={current}
      disabled={disabled}
      onClick={pick}
      className={cn(PICK_ROW, PICK_BUTTON, "data-pressed:bg-primary data-pressed:text-primary-foreground data-pressed:ring-[2.5px] data-pressed:ring-(--gold)")}
    >
      {inside}
    </button>
  );
}
