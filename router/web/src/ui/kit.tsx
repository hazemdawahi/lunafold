import { Component, createContext, lazy, Suspense, useCallback, useContext, useEffect, useId, useRef, useState, type ComponentProps, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { CircleCheck, OctagonX, X } from "lucide-react";
import { AlertDialog as AlertDialogPrimitive, Dialog as DialogPrimitive } from "radix-ui";
import { describeError } from "../api/errors.ts";
import { PasskeyCancelled } from "../auth/passkeys.ts";
import { StepUpCancelled } from "../auth/stepUp.ts";
import { app, toast, type Toast } from "../state/app.ts";
import { useStore } from "../state/store.ts";
import { optionTabInside } from "./focus.ts";
import { AlertDialog, AlertDialogDescription, AlertDialogOverlay, AlertDialogPortal, AlertDialogTitle } from "@/components/ui/alert-dialog";
import { Button as BaseButton, buttonVariants } from "@/components/ui/button";
import { Dialog, DialogClose, DialogDescription, DialogOverlay, DialogPortal, DialogTitle } from "@/components/ui/dialog";
import { Input as BaseInput } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import { Textarea as BaseTextarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";

// The shared parts of every screen (D-142). What to use for what:
// - A sheet or a dialog: Modal, with ModalActions for its buttons. Under 768 px it is a sheet from the bottom, from
//   there a dialog in the middle. It keeps the focus inside, closes on Escape, on its Close button and on a click
//   beside it, and gives the focus back.
// - A question with a few answers: confirm() and choose() in dialogs.tsx. They show ChoiceDialog, an alert dialog:
//   it starts on Cancel and only an answer or Escape closes it.
// - A short message: toast() in state/app.ts. Toasts shows them and a screen reader announces them.
// - A button: Button (shadcn/ui's, in the app's size; variant "danger" is the red outline, "destructive" the red one;
//   `busy` while its action runs). ActionButton runs an async action once at a time and reports its error.
//   buttonClass() dresses a link as a button. Never disable a button for the time it is busy: it would lose the focus.
// - A form field: Field (label, hint, error) around Input, Textarea or Select; Checkbox for a ticked option.
// - A message inside a screen: Notice. Something loading: Spinner.

export function Logo({ size = 64 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 64 64" aria-hidden="true">
      <path fill="#5a3ccc" d="M4 14a6 6 0 0 1 6-6h12.6a4 4 0 0 1 3.1 1.5L29 14h25a6 6 0 0 1 6 6v30a6 6 0 0 1-6 6H10a6 6 0 0 1-6-6z" />
      <path fill="#6b4bd8" d="M4 24.5a4.5 4.5 0 0 1 4.5-4.5h47a4.5 4.5 0 0 1 4.5 4.5V50a6 6 0 0 1-6 6H10a6 6 0 0 1-6-6z" />
      <path fill="#7e60ee" d="M4 24.5a4.5 4.5 0 0 1 4.5-4.5h47a4.5 4.5 0 0 1 4.5 4.5V26H4z" />
      <path fill="#f2c14e" d="M35.09 26.65A12.5 12.5 0 1 0 48.81 43.11A10.8 10.8 0 0 1 35.09 26.65Z" />
      <path fill="#fff4cf" d="M18.5 28Q18.5 33 23.5 33Q18.5 33 18.5 38Q18.5 33 13.5 33Q18.5 33 18.5 28Z" />
    </svg>
  );
}

export function Spinner({ label = "Loading" }: { label?: string }) {
  return <span className="spinner" role="status" aria-label={label} />;
}

const NOTICE_TONES = {
  info: "border-brand-violet/30 bg-brand-violet/[0.07] dark:border-brand-lilac/30 dark:bg-brand-violet/[0.14]",
  warn: "border-amber-600/30 bg-amber-500/15 dark:border-brand-gold/30 dark:bg-brand-gold/10",
  error: "border-destructive/40 bg-destructive/10",
};

/** A message inside a screen. Give it `role="alert"` for a failure or `role="status"` for news the owner waits for. */
export function Notice({ tone = "info", className, ...props }: ComponentProps<"div"> & { tone?: keyof typeof NOTICE_TONES }) {
  return <div data-slot="notice" data-tone={tone} className={cn("rounded-2xl border px-4 py-3 text-sm leading-relaxed text-foreground", NOTICE_TONES[tone], className)} {...props} />;
}

/** Errors the owner caused on purpose (cancelled passkey prompt) are not reported. */
export function reportError(e: unknown): void {
  if (e instanceof StepUpCancelled || e instanceof PasskeyCancelled) return;
  if ((e as { name?: string })?.name === "AbortError") return;
  toast(describeError(e), "error", 7000);
}

// Buttons. The app's size on shadcn/ui's Button: 44 px high under 640 px, for a thumb, and 40 px from there.

const BUTTON_SIZE = "min-h-11 rounded-xl px-4 text-[15px] font-semibold sm:min-h-10 sm:text-sm";
const BUTTON_DANGER = "border-destructive/40 text-destructive hover:bg-destructive/10 hover:text-destructive dark:border-destructive/50 dark:hover:bg-destructive/10";
// A busy button is dimmed and takes no click, but it is not disabled: a disabled button loses the focus, and with it a
// keyboard user's place and the button a dialog gives the focus back to.
const BUTTON_BUSY = "aria-disabled:cursor-default aria-disabled:opacity-50";

type BaseButtonProps = ComponentProps<typeof BaseButton>;
export type ButtonVariant = NonNullable<BaseButtonProps["variant"]> | "danger";

export interface ButtonLook {
  /** "default" is the violet main button, "outline" the plain one, "danger" a red outline, "destructive" solid red. */
  variant?: ButtonVariant;
  /** Unset is the app's size; shadcn/ui's sizes ("sm", "icon", ...) are for tight places. */
  size?: BaseButtonProps["size"];
  /** As wide as its parent. */
  block?: boolean;
  className?: string;
}

/** The class names of the app's button, for a link or another element that looks like one. */
export function buttonClass({ variant = "default", size, block = false, className }: ButtonLook = {}): string {
  return cn(buttonVariants({ variant: variant === "danger" ? "outline" : variant, size }), size == null && BUTTON_SIZE, variant === "danger" && BUTTON_DANGER, block && "w-full", BUTTON_BUSY, className);
}

/** `busy` is for the time its action runs: the button keeps the focus and takes no second click. */
export function Button({ variant = "default", size, block = false, busy = false, className, onClick, ...props }: Omit<BaseButtonProps, "variant"> & ButtonLook & { busy?: boolean }) {
  return (
    <BaseButton
      variant={variant === "danger" ? "outline" : variant}
      size={size}
      aria-busy={busy || undefined}
      aria-disabled={busy || undefined}
      className={cn(size == null && BUTTON_SIZE, variant === "danger" && BUTTON_DANGER, block && "w-full", BUTTON_BUSY, className)}
      onClick={busy ? (e) => e.preventDefault() : onClick}
      {...props}
    />
  );
}

/**
 * A button that runs an async action once at a time and reports failures. It takes a `variant` (and `size`, `block`)
 * as Button does, or with none of them a `className` of its own (a menu row). While the action runs the button is
 * dimmed and takes no click, and it keeps the focus (see BUTTON_BUSY).
 */
export function ActionButton({
  onClick,
  children,
  className,
  variant,
  size,
  block,
  disabled,
  label,
  type = "button",
}: ButtonLook & {
  onClick: () => Promise<unknown> | unknown;
  children: ReactNode;
  disabled?: boolean;
  label?: string;
  type?: "button" | "submit";
}) {
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  useEffect(() => () => void (mounted.current = false), []);
  const run = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await onClick();
    } catch (e) {
      reportError(e);
    } finally {
      if (mounted.current) setBusy(false);
    }
  };
  const look = variant == null && size == null && block == null && className != null ? className : buttonClass({ variant, size, block, className });
  return (
    <button
      type={type}
      className={look}
      disabled={disabled}
      aria-disabled={busy || undefined}
      aria-busy={busy}
      aria-label={label}
      style={busy ? { opacity: 0.5, cursor: "default" } : undefined}
      onClick={(e) => {
        // Not a second run, and not the form's submit either.
        if (busy) e.preventDefault();
        else void run();
      }}
    >
      {busy ? <Spinner label="Working" /> : null}
      {children}
    </button>
  );
}

// Fields. A control inside a Field takes its label, its hint or error and its invalid state from it.

interface FieldLink {
  id: string;
  noteId: string | undefined;
  invalid: boolean;
}

const FieldContext = createContext<FieldLink | null>(null);

/** For a control of your own inside a Field: its id, what describes it and whether it is invalid. */
export function useField<P extends { id?: string | undefined; "aria-describedby"?: string | undefined; "aria-invalid"?: ComponentProps<"input">["aria-invalid"] }>(props: P): P {
  const field = useContext(FieldContext);
  if (!field) return props;
  return { ...props, id: props.id ?? field.id, "aria-describedby": props["aria-describedby"] ?? field.noteId, "aria-invalid": props["aria-invalid"] ?? (field.invalid || undefined) };
}

/** A labelled control with a hint under it; an `error` takes the hint's place and marks the control invalid. */
export function Field({ label, hint, error, className, children }: { label: ReactNode; hint?: ReactNode; error?: ReactNode; className?: string; children: ReactNode }) {
  const id = useId();
  const note = error || hint;
  const link: FieldLink = { id, noteId: note ? `${id}-note` : undefined, invalid: !!error };
  return (
    <div data-slot="field" className={cn("flex flex-col gap-1.5", className)}>
      <Label htmlFor={id} className="text-sm leading-5">
        {label}
      </Label>
      <FieldContext.Provider value={link}>{children}</FieldContext.Provider>
      {note ? (
        <p id={link.noteId} data-slot={error ? "field-error" : "field-hint"} className={cn("text-[13px] leading-5", error ? "text-destructive" : "text-muted-foreground")}>
          {note}
        </p>
      ) : null}
    </div>
  );
}

/** The app's size for a control: as high as a button, and 16 px text under 768 px, which keeps iOS from zooming in. */
const CONTROL_SIZE = "h-11 rounded-xl px-3.5 sm:h-10";

export function Input({ className, ...props }: ComponentProps<"input">) {
  return <BaseInput className={cn(CONTROL_SIZE, className)} {...useField(props)} />;
}

export function Textarea({ className, ...props }: ComponentProps<"textarea">) {
  return <BaseTextarea className={cn("min-h-24 rounded-xl px-3.5 py-2.5", className)} {...useField(props)} />;
}

/** The browser's own select, which a phone shows as its picker. */
export function Select({ className, ...props }: Omit<ComponentProps<"select">, "size">) {
  return (
    <div data-slot="select-field" className="[&>[data-slot=native-select-wrapper]]:w-full">
      <NativeSelect className={cn(CONTROL_SIZE, "py-0 text-base md:text-sm", className)} {...useField(props)} />
    </div>
  );
}

export function Checkbox({ className, children, ...props }: Omit<ComponentProps<"input">, "type"> & { children: ReactNode }) {
  return (
    <label data-slot="checkbox-field" className={cn("flex min-h-11 items-center gap-3 text-[15px] leading-5 sm:min-h-10 sm:text-sm", className)}>
      <input type="checkbox" className="size-5 shrink-0 rounded-sm accent-primary outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50" {...props} />
      <span className="min-w-0">{children}</span>
    </label>
  );
}

export interface AsyncState<T> {
  data: T | undefined;
  error: unknown;
  loading: boolean;
  reload(): void;
  setData(d: T): void;
}

/** Loads data on mount and when `deps` change; `reload()` fetches again. */
export function useAsync<T>(fn: () => Promise<T>, deps: unknown[]): AsyncState<T> {
  const [state, setState] = useState<{ data: T | undefined; error: unknown; loading: boolean }>({ data: undefined, error: null, loading: true });
  const [tick, setTick] = useState(0);
  const fnRef = useRef(fn);
  fnRef.current = fn;
  useEffect(() => {
    let live = true;
    setState((s) => ({ ...s, loading: true, error: null }));
    fnRef.current().then(
      (data) => live && setState({ data, error: null, loading: false }),
      (error: unknown) => live && setState((s) => ({ data: s.data, error, loading: false })),
    );
    return () => void (live = false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, tick]);
  const reload = useCallback(() => setTick((t) => t + 1), []);
  const setData = useCallback((data: T) => setState({ data, error: null, loading: false }), []);
  return { ...state, reload, setData };
}

// Sheets and dialogs, on shadcn/ui's Dialog and AlertDialog. One frame for both: a sheet from the bottom of a phone,
// a dialog in the middle of a wider window. The two looks are the same element under different class names, so a
// phone turned on its side keeps what was typed.

const FRAME = cn(
  "fixed inset-x-0 bottom-0 z-50 flex max-h-[88dvh] flex-col rounded-t-3xl border-t bg-popover text-popover-foreground shadow-2xl outline-none",
  "data-[state=open]:animate-in data-[state=open]:duration-300 max-md:data-[state=open]:slide-in-from-bottom",
  "md:top-1/2 md:right-auto md:bottom-auto md:left-1/2 md:max-h-[min(88dvh,46rem)] md:w-[calc(100%-2rem)] md:max-w-lg md:-translate-x-1/2 md:-translate-y-1/2 md:rounded-2xl md:border",
  "md:data-[state=open]:duration-200 md:data-[state=open]:fade-in-0 md:data-[state=open]:zoom-in-95",
);
const TITLE = "text-[17px] leading-6 font-semibold tracking-tight";

/** The phone sheet's handle. It is a mark only: the sheet closes with its button, Escape or a tap beside it. */
function Grabber() {
  return <div aria-hidden="true" className="mx-auto mt-2.5 h-1.5 w-10 shrink-0 rounded-full bg-foreground/15 md:hidden" />;
}

/** What had the focus when each dialog opened, by the dialog's element, which stays readable once it is gone. */
const openers = new WeakMap<Element, Element | null>();
const DIALOG = '[role="dialog"], [role="alertdialog"]';
/**
 * The dialog that went last: its opener, and when. A dialog that its answer opens at once (a confirm, then the passkey
 * sheet) finds the focus on nothing, because the button that was answered went with the confirm. It takes the
 * confirm's opener as its own.
 */
let lastGone: { opener: Element | null; at: number } | null = null;
const HANDOFF_MS = 500;

/**
 * Radix gives the focus back only to a trigger of its own, and these dialogs have none: a screen shows them. So a
 * dialog keeps what had the focus when it was first drawn (`opener`), and `frame`, the ref of its element, notes it
 * there for a dialog opened from inside this one, and notes when the dialog goes.
 */
export function useOpener(): { opener: Element | null; frame: (el: HTMLElement | null) => void } {
  const [opener] = useState<Element | null>(() => {
    const at = document.activeElement;
    const nothing = at === null || at === document.body;
    return nothing && lastGone !== null && performance.now() - lastGone.at < HANDOFF_MS ? lastGone.opener : at;
  });
  const frame = useCallback(
    (el: HTMLElement | null) => {
      if (el) openers.set(el, opener);
      else lastGone = { opener, at: performance.now() };
    },
    [opener],
  );
  return { opener, frame };
}

/**
 * Gives the focus back to `opener`. When the opener went with a dialog of its own (the answer of a confirm that opened
 * the passkey sheet), the focus goes where that dialog would have given it back; when it was an item of a menu, which
 * closed with the choice, to the button the menu is named by. False when nothing is left to take it.
 */
export function focusBack(opener: Element | null): boolean {
  let at = opener;
  for (let hops = 0; at && hops < 8; hops++) {
    if (at.isConnected) {
      if (!(at instanceof HTMLElement) || at === document.body) return false;
      at.focus({ preventScroll: true });
      return true;
    }
    const menu = at.closest('[role="menu"]')?.getAttribute("aria-labelledby");
    const dialog = at.closest(DIALOG);
    at = menu ? document.getElementById(menu) : dialog ? (openers.get(dialog) ?? null) : null;
  }
  return false;
}

function useGiveFocusBack(): { frame: (el: HTMLElement | null) => void; giveBack: (e: Event) => void } {
  const { opener, frame } = useOpener();
  const giveBack = useCallback(
    (e: Event) => {
      e.preventDefault();
      focusBack(opener);
    },
    [opener],
  );
  return { frame, giveBack };
}

/**
 * A sheet under 768 px, a dialog from there. `onClose` runs on Escape, on the Close button and on a click beside the
 * dialog; a dialog that must stay open ignores it. The dialog itself takes the focus as it opens, so a phone does
 * not raise its keyboard before the owner chose a field.
 */
export function Modal({
  title,
  description,
  onClose,
  label,
  className,
  children,
}: {
  title: ReactNode;
  /** A line under the title, read out with it. */
  description?: ReactNode;
  onClose: () => void;
  /** The dialog's name when the title is not plain text. */
  label?: string;
  className?: string;
  children: ReactNode;
}) {
  const content = useRef<HTMLDivElement | null>(null);
  const { frame, giveBack } = useGiveFocusBack();
  const setContent = useCallback(
    (el: HTMLDivElement | null) => {
      content.current = el;
      frame(el);
    },
    [frame],
  );
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogPortal>
        <DialogOverlay />
        <DialogPrimitive.Content
          ref={setContent}
          data-slot="modal"
          aria-label={label ?? (typeof title === "string" ? title : undefined)}
          className={cn(FRAME, className)}
          onOpenAutoFocus={(e) => {
            e.preventDefault();
            content.current?.focus({ preventScroll: true });
          }}
          onCloseAutoFocus={giveBack}
          onKeyDownCapture={optionTabInside}
        >
          <Grabber />
          <div data-slot="modal-header" className="shrink-0 px-5 pt-4 pr-14 pb-1 md:px-6 md:pt-5 md:pr-16">
            <DialogTitle className={TITLE}>{title}</DialogTitle>
            {description ? <DialogDescription className="mt-1.5 text-sm leading-5">{description}</DialogDescription> : null}
          </div>
          <div data-slot="modal-body" className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 pt-3 pb-[calc(env(safe-area-inset-bottom)+1.25rem)] text-[15px] leading-6 md:px-6 md:pb-6">
            {children}
          </div>
          <DialogClose asChild>
            <BaseButton variant="ghost" size="icon-lg" aria-label="Close" className="absolute top-3 right-3 rounded-xl text-muted-foreground md:top-3.5 md:right-3.5">
              <X className="size-5" />
            </BaseButton>
          </DialogClose>
        </DialogPrimitive.Content>
      </DialogPortal>
    </Dialog>
  );
}

/** The buttons at the foot of a Modal: a column on a phone, a row from 768 px with the first button at the right. */
export function ModalActions({ className, ...props }: ComponentProps<"div">) {
  return <div data-slot="modal-actions" className={cn("mt-4 flex flex-col gap-2 md:flex-row-reverse md:*:flex-1", className)} {...props} />;
}

export interface DialogChoice {
  id: string;
  label: string;
  kind?: "primary" | "danger";
}

/**
 * The question behind confirm() and choose() (dialogs.tsx): an alert dialog. It opens with the focus on Cancel, a
 * click beside it does nothing, and Escape or Cancel answer `null`.
 */
export function ChoiceDialog({ title, body, choices, onChoose }: { title: string; body: ReactNode; choices: DialogChoice[]; onChoose: (id: string | null) => void }) {
  const { frame, giveBack } = useGiveFocusBack();
  // One answer beside Cancel sits in a row on a wide window; several answers have long names and stay a column.
  const row = choices.length === 1;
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
          ref={frame}
          data-slot="alert-dialog-content"
          aria-label={title}
          className={cn(FRAME, "md:max-w-md")}
          onCloseAutoFocus={giveBack}
          onKeyDownCapture={optionTabInside}
        >
          <Grabber />
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 pt-4 md:px-6 md:pt-6">
            <AlertDialogTitle className={TITLE}>{title}</AlertDialogTitle>
            <AlertDialogDescription asChild>
              <div className="mt-2 text-sm leading-relaxed text-muted-foreground [&_li]:my-0.5 [&_p]:my-0 [&_p+p]:mt-2 [&_strong]:text-foreground [&_ul]:my-2 [&_ul]:list-disc [&_ul]:pl-5">{body}</div>
            </AlertDialogDescription>
          </div>
          <div data-slot="alert-dialog-footer" className={cn("flex shrink-0 flex-col gap-2 px-5 pt-5 pb-[calc(env(safe-area-inset-bottom)+1.25rem)] md:px-6 md:pb-6", row && "md:flex-row-reverse")}>
            {choices.map((c) => (
              <Button key={c.id} variant={c.kind === "danger" ? "destructive" : c.kind === "primary" ? "default" : "outline"} onClick={() => onChoose(c.id)}>
                {c.label}
              </Button>
            ))}
            <AlertDialogPrimitive.Cancel asChild>
              <Button variant="outline">Cancel</Button>
            </AlertDialogPrimitive.Cancel>
          </div>
        </AlertDialogPrimitive.Content>
      </AlertDialogPortal>
    </AlertDialog>
  );
}

// Toasts. toast() (state/app.ts) keeps the list and its timing. The list is drawn by sonner, which is loaded after the
// start so that it does not count against the start-up size; until it is there, and if it cannot load (offline),
// the same toasts show in a plain list.

/** One toast, the same in both lists: an alert when it is an error, otherwise a status. */
export function ToastLine({ kind, children }: { kind: Toast["kind"]; children: ReactNode }) {
  return (
    <div
      data-slot="toast"
      data-kind={kind}
      role={kind === "error" ? "alert" : "status"}
      className={cn(
        "flex w-[min(22.25rem,calc(100vw-2rem))] items-start gap-2.5 rounded-xl border bg-popover px-3.5 py-3 text-left text-sm leading-5 text-popover-foreground shadow-lg",
        kind === "error" && "border-destructive/50",
      )}
    >
      {kind === "error" ? <OctagonX aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-destructive" /> : null}
      {kind === "success" ? <CircleCheck aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-emerald-600 dark:text-emerald-400" /> : null}
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{children}</span>
    </div>
  );
}

/** Where both lists stand: over the tab bar and the prompt box. Toasts take no taps: what is under them stays usable. */
export const TOASTS_BOTTOM = "calc(env(safe-area-inset-bottom) + 4.75rem)";

function PlainToasts() {
  const toasts = useStore(app, (s) => s.toasts);
  return createPortal(
    <div data-slot="toasts" aria-live="polite" style={{ bottom: TOASTS_BOTTOM }} className="pointer-events-none fixed inset-x-0 z-[60] flex flex-col items-center gap-2">
      {toasts.map((t) => (
        <ToastLine key={t.id} kind={t.kind}>
          {t.text}
        </ToastLine>
      ))}
    </div>,
    document.body,
  );
}

const SonnerToasts = lazy(() => import("./kitToasts.tsx"));

/** If sonner cannot be loaded, the plain list stays instead of the page going blank. */
class ToastsBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  override state = { failed: false };

  static getDerivedStateFromError(): { failed: boolean } {
    return { failed: true };
  }

  override render(): ReactNode {
    return this.state.failed ? <PlainToasts /> : this.props.children;
  }
}

/** Shows the toasts of toast() (state/app.ts). Rendered once, by the app. */
export function Toasts() {
  return (
    <ToastsBoundary>
      <Suspense fallback={<PlainToasts />}>
        <SonnerToasts />
      </Suspense>
    </ToastsBoundary>
  );
}
