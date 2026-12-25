import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { X } from "lucide-react";
import { AlertDialog as AlertDialogPrimitive, Dialog as DialogPrimitive } from "radix-ui";
import { optionTabInside } from "./focus.ts";
import { Button, ModalClose, type DialogChoice } from "./kit.tsx";
import { FRAME, useGiveFocusBack } from "./dialogFrame.ts";
import { LEAVE_MAX_MS, lessMotion } from "./motion.ts";
import { useSheetDrag } from "./sheetDrag.ts";
import { AlertDialog, AlertDialogDescription, AlertDialogOverlay, AlertDialogPortal, AlertDialogTitle } from "@/components/ui/alert-dialog";
import { Button as BaseButton } from "@/components/ui/button";
import { Dialog, DialogClose, DialogDescription, DialogOverlay, DialogPortal, DialogTitle } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

// The kit's sheet and its question (kit.tsx says what to use for what), on shadcn/ui's Dialog and AlertDialog. Import
// them from kit.tsx: there they are downloaded when the first one shows, or before.

const TITLE = "tracking-[-0.008em] text-balance type-big font-semibold";

/** The phone sheet's handle, a mark: what follows the finger is the sheet's whole top (sheetDrag.ts). */
function Grabber() {
  return <div aria-hidden="true" data-slot="sheet-handle" className="mx-auto mt-[9px] h-[5px] w-10 shrink-0 rounded-full bg-input md:hidden" />;
}

/** Whether `el` moves on its way out: not with reduced motion, and not where nothing can move. */
function movesOut(el: HTMLElement | null): boolean {
  if (!el || document.visibilityState !== "visible" || lessMotion()) return false;
  const { animationName } = getComputedStyle(el);
  return !!animationName && animationName !== "none";
}

/**
 * The way out of a sheet: `leave` plays it (index.css `sheet-motion`, by `data-leaving`), then calls `onClose`, which
 * takes the sheet away. Where nothing moves, `onClose` is called at once. Its owner may keep the sheet all the same:
 * then it comes back, and the next call asks again.
 */
function useLeaving(content: RefObject<HTMLElement | null>, onClose: () => void): { leaving: boolean; leave: () => void; onAnimationEnd: (e: { target: EventTarget; currentTarget: EventTarget }) => void } {
  const [leaving, setLeaving] = useState(false);
  const going = useRef(false);
  const close = useRef(onClose);
  close.current = onClose;
  const end = useCallback(() => {
    if (!going.current) return;
    going.current = false;
    close.current();
    setLeaving(false);
  }, []);
  const leave = useCallback(() => {
    if (going.current) return;
    if (!movesOut(content.current)) return close.current();
    going.current = true;
    setLeaving(true);
  }, [content]);
  useEffect(() => {
    if (!leaving) return;
    const t = setTimeout(end, LEAVE_MAX_MS);
    return () => clearTimeout(t);
  }, [leaving, end]);
  // Taken away while it leaves (its action was done): there is nothing left to close.
  useLayoutEffect(() => () => void (going.current = false), []);
  const onAnimationEnd = useCallback((e: { target: EventTarget; currentTarget: EventTarget }) => e.target === e.currentTarget && end(), [end]);
  return { leaving, leave, onAnimationEnd };
}

/**
 * The frame of a sheet or of a question: `setContent` is its ref, and `giveBack` returns the focus when it goes. A phone's
 * stands on the lower edge, where the toasts are: `--sheet-room` says how high it is, and they stand over it instead of
 * on its buttons (kit.tsx TOASTS_BOTTOM).
 */
function useFrame() {
  const content = useRef<HTMLDivElement | null>(null);
  const { frame, giveBack } = useGiveFocusBack();
  const setContent = useCallback(
    (el: HTMLDivElement | null) => {
      content.current = el;
      frame(el);
    },
    [frame],
  );
  useEffect(() => {
    const el = content.current;
    if (!el || typeof ResizeObserver !== "function") return;
    const { style } = document.documentElement;
    const size = new ResizeObserver(() => style.setProperty("--sheet-room", window.matchMedia("(min-width: 768px)").matches ? "0px" : `${el.offsetHeight}px`));
    size.observe(el);
    return () => {
      size.disconnect();
      style.removeProperty("--sheet-room");
    };
  }, []);
  return { content, setContent, giveBack };
}

/**
 * A sheet under 768 px, a dialog from there: one element at every width, so a phone that is turned keeps what was
 * typed. `onClose` runs on Escape, on the Close button, on a click beside it and when a finger pulls the sheet down,
 * after its way out; with `busy` none of these does anything. The dialog itself takes the focus as it opens, so a phone
 * does not raise its keyboard before the owner chose a field.
 */
export function Modal({
  title,
  description,
  onClose,
  busy = false,
  label,
  slot = "modal",
  className,
  children,
}: {
  title: ReactNode;
  /** A line under the title, read out with it. */
  description?: ReactNode;
  onClose: () => void;
  /** While its action runs: the sheet stays, whatever asks it to close. */
  busy?: boolean;
  /** The dialog's name when the title is not plain text. */
  label?: string;
  slot?: string;
  className?: string;
  children: ReactNode;
}) {
  const { content, setContent, giveBack } = useFrame();
  const { leaving, leave, onAnimationEnd } = useLeaving(content, onClose);
  const drag = useSheetDrag(content, { off: busy || leaving, onAway: leave });
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) leave();
      }}
    >
      <DialogPortal>
        <DialogOverlay data-leaving={leaving || undefined} className="data-leaving:opacity-0 data-leaving:transition-opacity data-leaving:duration-(--motion-base)" />
        <DialogPrimitive.Content
          ref={setContent}
          data-slot={slot}
          data-leaving={leaving || undefined}
          aria-label={label ?? (typeof title === "string" ? title : undefined)}
          aria-busy={busy || undefined}
          className={cn(FRAME, className)}
          onAnimationEnd={onAnimationEnd}
          onOpenAutoFocus={(e) => {
            e.preventDefault();
            content.current?.focus({ preventScroll: true });
          }}
          onCloseAutoFocus={giveBack}
          onKeyDownCapture={optionTabInside}
        >
          <div data-slot="modal-header" {...drag} className="shrink-0 max-md:touch-none">
            <Grabber />
            <div className="px-6 pt-4 pr-14 pb-1 md:px-7 md:pt-6 md:pr-16">
              <DialogTitle className={TITLE}>{title}</DialogTitle>
              {description ? <DialogDescription className="mt-1 type-quiet">{description}</DialogDescription> : null}
            </div>
          </div>
          <div data-slot="modal-body" className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-6 pt-3 pb-[calc(max(0px,env(safe-area-inset-bottom)-0.5rem)+1.5rem)] type-row md:px-7 md:pb-7">
            <ModalClose.Provider value={leave}>{children}</ModalClose.Provider>
          </div>
          <DialogClose asChild>
            <BaseButton variant="ghost" size="icon-lg" aria-label="Close" aria-disabled={busy || undefined} className="absolute top-3 right-3 rounded-full text-muted-foreground aria-disabled:opacity-50 max-md:size-11 md:top-[18px] md:right-[18px]">
              <X className="size-5" strokeWidth={1.8} />
            </BaseButton>
          </DialogClose>
        </DialogPrimitive.Content>
      </DialogPortal>
    </Dialog>
  );
}

/**
 * The answers of a question stand in one row from 768 px. Where their words do not fit in it they stand under each
 * other, as on a phone: no answer is left alone in a row of its own. The dialog is as wide at every such width, so the
 * words decide; they are measured as a row, before the dialog is first drawn.
 */
function useAnswersRow(choices: readonly DialogChoice[]): (el: HTMLDivElement | null) => (() => void) | undefined {
  return useCallback(
    (el: HTMLDivElement | null) => {
      if (!el) return undefined;
      const fit = () => {
        el.removeAttribute("data-stacked");
        const [first, last] = [el.firstElementChild, el.lastElementChild] as [HTMLElement | null, HTMLElement | null];
        // A phone has no row, and nothing to decide.
        if (first && last && getComputedStyle(el).flexDirection === "row" && last.offsetTop > first.offsetTop) el.setAttribute("data-stacked", "");
      };
      fit();
      // The page's font may come after the dialog, and its words are a little wider or narrower than the device's.
      void document.fonts?.ready.then(fit);
      const wide = window.matchMedia("(min-width: 768px)");
      wide.addEventListener("change", fit);
      return () => wide.removeEventListener("change", fit);
    },
    // Another question in the same dialog has other words.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [choices],
  );
}

/**
 * The question behind confirm() and choose() (dialogs.tsx): an alert dialog. It opens with the focus on Cancel, a
 * click beside it does nothing, and Escape or Cancel answer `null`.
 */
export function ChoiceDialog({ title, body, choices, onChoose }: { title: string; body: ReactNode; choices: DialogChoice[]; onChoose: (id: string | null) => void }) {
  const { setContent, giveBack } = useFrame();
  const answers = useAnswersRow(choices);
  return (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open) onChoose(null);
      }}
    >
      <AlertDialogPortal>
        <AlertDialogOverlay />
        <AlertDialogPrimitive.Content
          ref={setContent}
          data-slot="alert-dialog-content"
          aria-label={title}
          className={FRAME}
          onCloseAutoFocus={giveBack}
          onKeyDownCapture={optionTabInside}
        >
          {/* No handle: only an answer takes a question away, and nothing here is to be pulled. */}
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-6 pt-6 md:px-7 md:pt-7">
            <AlertDialogTitle className={TITLE}>{title}</AlertDialogTitle>
            <AlertDialogDescription asChild>
              <div className="mt-1.5 type-read text-pretty text-muted-foreground [&_li]:my-0.5 [&_p]:my-0 [&_p+p]:mt-2 [&_strong]:text-foreground [&_ul]:my-2 [&_ul]:list-disc [&_ul]:pl-5">{body}</div>
            </AlertDialogDescription>
          </div>
          <div ref={answers} data-slot="alert-dialog-footer" className="flex shrink-0 flex-col gap-2.5 px-4 pt-5 pb-[max(1rem,env(safe-area-inset-bottom))] md:flex-row md:flex-wrap md:px-5 md:pb-5 md:data-stacked:flex-col md:data-stacked:flex-nowrap">
            {choices.map((c) => (
              <Button key={c.id} variant={c.kind === "danger" ? "danger" : c.kind === "primary" ? "default" : "outline"} onClick={() => onChoose(c.id)} className="whitespace-normal">
                {c.label}
              </Button>
            ))}
            <AlertDialogPrimitive.Cancel asChild>
              <Button variant="ghost" className="text-muted-foreground md:px-3.5">
                Cancel
              </Button>
            </AlertDialogPrimitive.Cancel>
          </div>
        </AlertDialogPrimitive.Content>
      </AlertDialogPortal>
    </AlertDialog>
  );
}
