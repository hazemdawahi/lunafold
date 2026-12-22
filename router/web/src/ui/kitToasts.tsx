import { useEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { toast as sonner } from "sonner";
import { app } from "../state/app.ts";
import { useStore } from "../state/store.ts";
import { ToastLine, TOASTS_BOTTOM } from "./kit.tsx";
import { Toaster } from "@/components/ui/sonner";

// The toasts drawn by sonner (shadcn/ui's Toaster). kit.tsx loads this file after the start: sonner is about 10 KB
// gzip that the first screen does not need. toast() in state/app.ts stays the owner of the list and of its timing,
// so sonner only shows what is in the store and lets go of what left it.

export default function SonnerToasts() {
  const toasts = useStore(app, (s) => s.toasts);
  const shown = useRef(new Set<number>());
  useEffect(() => {
    const now = new Set(toasts.map((t) => t.id));
    for (const t of toasts) {
      if (!shown.current.has(t.id)) sonner.custom(() => <ToastLine kind={t.kind}>{t.text}</ToastLine>, { id: t.id, duration: Infinity });
    }
    for (const id of shown.current) if (!now.has(id)) sonner.dismiss(id);
    shown.current = now;
  }, [toasts]);
  // The toasts take no taps (pointer-events), as before: a toast over a button must not swallow the tap.
  return createPortal(
    <Toaster
      containerAriaLabel="Alerts"
      position="bottom-center"
      expand
      visibleToasts={3}
      gap={8}
      offset={{ bottom: TOASTS_BOTTOM }}
      mobileOffset={{ bottom: TOASTS_BOTTOM }}
      className="toaster group pointer-events-none"
      toastOptions={{ unstyled: true, className: "pointer-events-none" }}
    />,
    document.body,
  );
}
