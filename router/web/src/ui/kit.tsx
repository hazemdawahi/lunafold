import { Component, createContext, lazy, Suspense, useContext, useEffect, useRef, useState, type ComponentProps, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { CircleCheck, OctagonX } from "lucide-react";
import { describeError } from "../api/errors.ts";
import { isCancelled } from "../auth/stepUp.ts";
import { app, dismissToast, toast, type Toast } from "../state/app.ts";
import { useStore } from "../state/store.ts";
import { part } from "./shell/part.tsx";
import { Button as BaseButton, buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// The shared parts of every screen (D-142). What to use for what:
// - A sheet or a dialog: Modal, with ModalActions for its buttons. Under 768 px it is a sheet from the bottom, from
//   there a dialog in the middle. It keeps the focus inside, closes on Escape, on its Close button, on a click beside
//   it and when a finger pulls it down by its handle, and gives the focus back. `busy` keeps it open while its action
//   runs; a child that is done closes it with useModalClose().
// - A question with a few answers: confirm() and choose() in dialogs.tsx. They show ChoiceDialog, an alert dialog:
//   it starts on Cancel and only an answer or Escape closes it.
// - A short message: toast() in state/app.ts, with "Undo" where there is something to undo. Toasts shows them and a
//   screen reader announces them.
// - A button: Button (shadcn/ui's, in the app's size; "danger" is for what cannot be taken back; `busy` while its action
//   runs). ActionButton runs an async action once at a time and reports its error.
//   buttonClass() dresses a link as a button. Never disable a button for the time it is busy: it would lose the focus.
// - A form field: Field (label, hint, error) around Input, Textarea or Select; Checkbox for a ticked option. A row or a
//   card that is one choice of several has a Tick in it.
// - A message inside a screen: Notice. Something loading: a skeleton (shared/Skeletons.tsx); Spinner is for a busy
//   button only.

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

/** What wants the owner's attention stands on the ground of what asks (shared/Ask.tsx). */
const NOTICE_TONES = {
  info: "bg-(--bar) shadow-[inset_0_0_0_1px_var(--border)]",
  warn: "bg-(--ask)",
  error: "bg-destructive/10",
};

/** A message inside a screen. Give it `role="alert"` for a failure or `role="status"` for news the owner waits for. */
export function Notice({ tone = "info", className, ...props }: ComponentProps<"div"> & { tone?: keyof typeof NOTICE_TONES }) {
  return <div data-slot="notice" data-tone={tone} className={cn("rounded-2xl px-4 py-3 type-quiet text-foreground", NOTICE_TONES[tone], className)} {...props} />;
}

/** Errors the owner caused on purpose (cancelled passkey prompt) are not reported. */
export function reportError(e: unknown): void {
  if (isCancelled(e)) return;
  if ((e as { name?: string })?.name === "AbortError") return;
  toast(describeError(e), "error");
}

// Buttons: pills. The app's size on shadcn/ui's Button: 48 px high on a phone, for a thumb, and 44 px from 768 px.

const BUTTON_SIZE = "h-auto min-h-12 px-5 py-2 type-row font-semibold has-[>svg]:px-5 md:min-h-11";
const BUTTON_DANGER = "text-destructive hover:bg-destructive/10 hover:text-destructive";
// A busy button is dimmed and takes no click, but it is not disabled: a disabled button loses the focus, and with it a
// keyboard user's place and the button a dialog gives the focus back to.
const BUTTON_BUSY = "aria-disabled:cursor-default aria-disabled:opacity-50";

type BaseButtonProps = ComponentProps<typeof BaseButton>;
export type ButtonVariant = NonNullable<BaseButtonProps["variant"]> | "danger";

export interface ButtonLook {
  /** "default" is the violet main button, "outline" and "secondary" are quiet, "danger" cannot be taken back: red words. */
  variant?: ButtonVariant;
  /** Unset is the app's size; shadcn/ui's sizes ("sm", "icon", ...) are for tight places. */
  size?: BaseButtonProps["size"];
  /** As wide as its parent. */
  block?: boolean;
  className?: string;
}

/** The class names of the app's button, for a link or another element that looks like one. */
export function buttonClass({ variant = "default", size, block = false, className }: ButtonLook = {}): string {
  return cn(buttonVariants({ variant: variant === "danger" ? "outline" : variant, size }), "press", size == null && BUTTON_SIZE, variant === "danger" && BUTTON_DANGER, block && "w-full", BUTTON_BUSY, className);
}

/** `busy` is for the time its action runs: the button keeps the focus and takes no second click. */
export function Button({ variant = "default", size, block = false, busy = false, className, onClick, ...props }: Omit<BaseButtonProps, "variant"> & ButtonLook & { busy?: boolean }) {
  return (
    <BaseButton
      variant={variant === "danger" ? "outline" : variant}
      size={size}
      aria-busy={busy || undefined}
      aria-disabled={busy || undefined}
      className={cn("press", size == null && BUTTON_SIZE, variant === "danger" && BUTTON_DANGER, block && "w-full", BUTTON_BUSY, className)}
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
  busy: goes = false,
}: ButtonLook & {
  onClick: () => Promise<unknown> | unknown;
  children: ReactNode;
  disabled?: boolean;
  /** Its action takes long, and its words say so: they stay, beside the ring. */
  busy?: boolean;
  label?: string;
  type?: "button" | "submit";
}) {
  const [runs, setRuns] = useState(false);
  const busy = runs || goes;
  const mounted = useRef(true);
  useEffect(() => () => void (mounted.current = false), []);
  const run = async () => {
    if (busy) return;
    setRuns(true);
    try {
      await onClick();
    } catch (e) {
      reportError(e);
    } finally {
      if (mounted.current) setRuns(false);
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
      data-ring={(busy && !goes) || undefined}
      style={busy ? { opacity: goes ? 1 : 0.7, cursor: "default" } : undefined}
      onClick={(e) => {
        // Not a second run, and not the form's submit either.
        if (busy) e.preventDefault();
        else void run();
      }}
    >
      {goes ? <span aria-hidden="true" className="spinner shrink-0" /> : busy ? <Spinner label="Working" /> : null}
      {children}
    </button>
  );
}

// Fields are in a file of their own (kitForms.tsx): the first screen has none.
export { Checkbox, Field, Input, Select, Textarea, Tick, useField } from "./kitForms.tsx";

// Sheets and dialogs: Modal and ChoiceDialog are in kitDialogs.tsx, with shadcn/ui's Dialog and what it needs, and their
// frame in dialogFrame.ts. That is a download of its own, which the shell starts as soon as the page is idle
// (shell/screens.tsx). No first screen has a dialog open.

/** What closes the Modal around it (kitDialogs.tsx gives it its value). */
export const ModalClose = createContext<() => void>(() => undefined);

/** For what is inside a Modal: closes it as its Close button does, with its way out. Not kept from it by `busy`. */
export function useModalClose(): () => void {
  return useContext(ModalClose);
}

/** The buttons at the foot of a Modal, the main one first: a column on a phone, a row from 768 px. */
export function ModalActions({ className, ...props }: ComponentProps<"div">) {
  return <div data-slot="modal-actions" className={cn("mt-5 flex flex-col gap-2.5 md:flex-row md:flex-wrap", className)} {...props} />;
}

export interface DialogChoice {
  id: string;
  label: string;
  kind?: "primary" | "danger";
}

const dialogs = () => import("./kitDialogs.tsx");
export const Modal = part(dialogs, (m) => m.Modal, () => null);
export const ChoiceDialog = part(dialogs, (m) => m.ChoiceDialog, () => null);

// Toasts. toast() (state/app.ts) keeps the list and its timing. The list is drawn by sonner, which is loaded after the
// start so that it does not count against the start-up size; until it is there, and if it cannot load (offline),
// the same toasts show in a plain list.

/**
 * One toast, the same in both lists: an alert when it is an error, otherwise a status. A toast takes no taps, so what is
 * under it stays usable; only its one button does.
 */
export function ToastLine({ toast: t, children = t.text }: { toast: Pick<Toast, "id" | "kind" | "text" | "action">; children?: ReactNode }) {
  const { kind, action } = t;
  return (
    <div
      data-slot="toast"
      data-kind={kind}
      role={kind === "error" ? "alert" : "status"}
      className={cn(
        // sonner's own styles set the system's font on its list: here it is the app's.
        "flex w-[min(22.25rem,calc(100vw-2rem))] items-start gap-2.5 rounded-[20px] bg-popover px-4 py-3 text-left font-sans type-quiet text-popover-foreground shadow-[var(--edge),var(--pop)]",
      )}
    >
      {kind === "error" ? <OctagonX aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-destructive" /> : null}
      {kind === "success" ? <CircleCheck aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" /> : null}
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{children}</span>
      {action ? (
        <button
          type="button"
          data-slot="toast-action"
          // 44 px to a finger, without making the line higher.
          className="pointer-events-auto relative -my-0.5 shrink-0 rounded-md px-1.5 py-0.5 font-semibold text-brand-text outline-none after:absolute after:-inset-x-2 after:-inset-y-2.5 hover:underline focus-visible:ring-[3px] focus-visible:ring-ring/50"
          onClick={() => {
            dismissToast(t.id);
            action.run();
          }}
        >
          {action.label}
        </button>
      ) : null}
    </div>
  );
}

/**
 * Where both lists stand: 12 px over the pill of the tabs (shell/BottomTabs.tsx), and at the same height without it. While
 * a phone has a sheet open they stand over that (`--sheet-room`, kitDialogs.tsx), and never past the top of the screen.
 */
export const TOASTS_BOTTOM = "min(max(12px, env(safe-area-inset-bottom, 0px)) + max(4.75rem, var(--sheet-room, 0px)), 100dvh - 9rem)";

function PlainToasts() {
  const toasts = useStore(app, (s) => s.toasts);
  return createPortal(
    <div data-slot="toasts" aria-live="polite" style={{ bottom: TOASTS_BOTTOM }} className="pointer-events-none fixed inset-x-0 z-[60] flex flex-col items-center gap-2">
      {toasts.map((t) => (
        <ToastLine key={t.id} toast={t} />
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
