import { useEffect, useRef, type ReactNode } from "react";
import { AlertDialog as AlertDialogPrimitive } from "radix-ui";
import { StepUpCancelled } from "../../auth/stepUp.ts";
import { focusIsLost, optionTabInside } from "../focus.ts";
import { Button } from "../kit.tsx";
import { focusBack, FRAME, useOpener } from "../dialogFrame.ts";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { AlertDialog, AlertDialogDescription, AlertDialogOverlay, AlertDialogPortal, AlertDialogTitle } from "@/components/ui/alert-dialog";

/**
 * A question whose yes is a button of its own (`action`), in the look of confirm() (ui/kitDialogs.tsx ChoiceDialog). It
 * opens on the answer that keeps everything as it is; that answer and Escape close it, a click beside it does nothing.
 * The focus goes back to what opened it, or to `keepFocus()` where that gives an element.
 */
export function Question({
  title,
  action,
  keep = "Cancel",
  keepFocus,
  onClose,
  children,
}: {
  title: string;
  action: ReactNode;
  /** The answer that changes nothing. */
  keep?: string;
  keepFocus?: () => HTMLElement | null;
  onClose: () => void;
  children: ReactNode;
}) {
  const { opener, frame } = useOpener();
  return (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <AlertDialogPortal>
        <AlertDialogOverlay />
        <AlertDialogPrimitive.Content
          ref={frame}
          data-slot="alert-dialog-content"
          aria-label={title}
          className={FRAME}
          onCloseAutoFocus={(e) => {
            e.preventDefault();
            const field = keepFocus?.();
            if (field?.isConnected) field.focus();
            else if (focusIsLost()) focusBack(opener);
          }}
          onKeyDownCapture={optionTabInside}
        >
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-6 pt-6 md:px-7 md:pt-7">
            <AlertDialogTitle className="type-big font-semibold tracking-[-0.008em] text-balance [overflow-wrap:anywhere]">{title}</AlertDialogTitle>
            <AlertDialogDescription asChild>
              <div className="mt-1.5 type-read text-pretty text-muted-foreground [overflow-wrap:anywhere] [&_p+p]:mt-2 [&_strong]:font-semibold [&_strong]:text-foreground">{children}</div>
            </AlertDialogDescription>
          </div>
          <div data-slot="alert-dialog-footer" className="flex shrink-0 flex-col gap-2.5 px-4 pt-5 pb-[max(1rem,env(safe-area-inset-bottom))] md:flex-row md:flex-wrap md:px-5 md:pb-5">
            {action}
            <AlertDialogPrimitive.Cancel asChild>
              <Button variant="ghost" className="text-muted-foreground md:px-3.5">
                {keep}
              </Button>
            </AlertDialogPrimitive.Cancel>
          </div>
        </AlertDialogPrimitive.Content>
      </AlertDialogPortal>
    </AlertDialog>
  );
}

/**
 * A question that the owner answers with his device's own unlock: "Remove with Face ID" is the yes and the proof in one
 * tap. What it does cannot be undone, so it runs after the hub has the proof, and never when the question was closed
 * before that.
 */
export function UnlockQuestion({ verb, reason, run, onError, ...question }: Omit<Parameters<typeof Question>[0], "action"> & { /** "Remove" gives "Remove with Face ID". */ verb: string; /** For the sheet that asks when the browser shows no prompt from here. */ reason: string; run: () => Promise<unknown>; onError?: (e: unknown) => void }) {
  const open = useRef(true);
  useEffect(() => {
    open.current = true;
    return () => void (open.current = false);
  }, []);
  return <Question {...question} action={<UnlockButton variant="danger" verb={verb} reason={reason} onError={onError} run={() => (open.current ? run() : Promise.reject(new StepUpCancelled()))} />} />;
}
