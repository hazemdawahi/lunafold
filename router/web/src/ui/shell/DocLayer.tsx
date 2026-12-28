import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { baseName } from "../../files/paths.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import type { DocRef } from "../../state/docLinks.ts";
import { atHand, focusIsLost, isTab, nextStop, tabStops } from "../focus.ts";
import { slideFrom } from "../motion.ts";
import { navigate } from "../router.ts";
import type { DocMode } from "./layout.ts";
import { ScreenBoundary } from "./ScreenBoundary.tsx";
import { DocView } from "./screenParts.tsx";
import { Button, buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// The open file or document, as one element for every width: only its place changes (layout.ts, DocMode).
// - beside (from 1280 px): a column right of the screen; both can be used.
// - over (768 to 1279 px): a layer on the right over the dimmed page. Nothing behind it can be used; Escape or a tap
//   outside closes it; the focus stays inside and goes back to where it was.
// - cover (under 768 px): the whole page, with a back arrow; the screen stays under it, hidden, as it was.
// Because the element stays, a width that changes neither fetches the file again nor loses the place in it.

/** An open file: what it is, where closing it leads, and the link that opens another file in its place. */
export interface OpenDoc {
  doc: DocRef;
  closeHref: string;
  linkTo: (ref: DocRef) => string;
}

/** The columns of the screen that a file opens beside: each stands in the middle of its room, which the file makes narrower. */
const COLUMNS = '[data-slot="app-main"] :is([data-slot="screen-header"] > *, [data-slot="page-column"], .session-head, .chat-column, .dock)';

/** Sees where they are now. The answer, called once their room has its new width, shows them on the way from there. */
function columnsNow(): () => void {
  const were = [...document.querySelectorAll(COLUMNS)].map((el) => [el, el.getBoundingClientRect().left] as const);
  return () => {
    for (const [el, left] of were) if (el.isConnected) slideFrom(el, 0, left - el.getBoundingClientRect().left);
  };
}

const PLACE: Record<DocMode, string> = {
  beside: "h-dvh w-[42%] max-w-[46rem] shrink-0 border-l animate-in ease-out-soft duration-(--motion-doc) slide-in-from-right",
  over: "fixed inset-y-0 right-0 z-40 w-[min(38rem,92vw)] overflow-hidden rounded-l-(--radius-panel) shadow-[var(--edge),var(--pop)] animate-in ease-out-soft duration-(--motion-doc) slide-in-from-right",
  cover: "fixed inset-0 z-40",
};

export function DocLayer({ open, mode, banner }: { open: OpenDoc; mode: DocMode; banner?: ReactNode }) {
  const layer = useRef<HTMLDivElement>(null);
  const modal = mode !== "beside";
  const { closeHref } = open;
  // What the owner was at when the file opened (the link to it). Read while rendering: once the layer is in the page
  // the screen behind may be inert, and the browser has taken the focus off it.
  const opener = useRef<Element | null>(atHand());

  // Beside the screen: its columns go to their new places while the file comes in, and back when it has gone.
  const place = useRef(mode);
  place.current = mode;
  const [cameBeside] = useState(() => (mode === "beside" ? columnsNow() : null));
  useLayoutEffect(() => {
    cameBeside?.();
    return () => {
      // The file still stands there now; the browser draws the page after this turn, without it.
      if (place.current === "beside") queueMicrotask(columnsNow());
    };
  }, [cameBeside]);

  // Over the page: the focus comes into the layer, so the keyboard and a screen reader go on inside it.
  useEffect(() => {
    const el = layer.current;
    if (modal && el && !el.contains(document.activeElement)) el.focus({ preventScroll: true });
  }, [modal]);

  // Closed: the focus goes back to the link that opened the file, unless it has gone somewhere of its own since.
  useEffect(
    () => () => {
      const el = opener.current;
      if (focusIsLost() && el instanceof HTMLElement && el !== document.body && el.isConnected) el.focus({ preventScroll: true });
    },
    [],
  );

  // Escape closes the file; over the page, Tab goes round inside the layer, and so does Option+Tab, Safari's Tab to
  // links and buttons. Heard on the document, after the page's own handlers: a key something inside has used
  // (preventDefault) is left alone, and so is every key pressed while the focus is in a dialog or a menu above it.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = layer.current;
      if (!el || e.defaultPrevented) return;
      const at = document.activeElement;
      const inside = !!at && el.contains(at);
      // A tap on plain text or a control that went away leaves the focus on nothing: over the page that is still here.
      const nowhere = at === null || at === document.body;
      if (!inside && !(modal && nowhere)) return;
      if (e.key === "Escape") {
        navigate(closeHref);
        return;
      }
      if (!isTab(e) || !modal) return;
      e.preventDefault();
      const to = nextStop(tabStops(el), inside ? at : null, e.shiftKey) ?? el;
      // Moved by the keyboard: it shows its ring, in Safari too after the file was opened with a tap.
      to.focus({ focusVisible: true });
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [modal, closeHref]);

  return (
    <>
      {mode === "over" ? <div data-slot="doc-backdrop" aria-hidden="true" className="fixed inset-0 z-30 bg-(--scrim) animate-in duration-(--motion-doc) fade-in-0" onClick={() => navigate(closeHref)} /> : null}
      <div
        ref={layer}
        data-slot="doc-panel"
        data-mode={mode}
        role={modal ? "dialog" : "complementary"}
        aria-modal={modal ? "true" : undefined}
        aria-label={escapeRemote(baseName(open.doc.path))}
        tabIndex={-1}
        className={cn("flex min-w-0 flex-col bg-background text-foreground outline-none", PLACE[mode])}
      >
        {mode === "cover" ? banner : null}
        <ScreenBoundary
          resetKey={`${open.doc.ns}:${open.doc.path}`}
          fallback={
            <div data-slot="screen-error" role="alert" className="m-auto flex max-w-sm flex-col items-center gap-3 p-6 text-center type-row text-pretty">
              <p className="type-title">This file failed to show.</p>
              <p className="text-muted-foreground">The rest of the app still works. A reload usually brings the file back.</p>
              <div className="flex flex-wrap justify-center gap-2">
                <a href={closeHref} className={buttonVariants()}>
                  Close
                </a>
                <Button variant="outline" onClick={() => location.reload()}>
                  Reload
                </Button>
              </div>
            </div>
          }
        >
          <DocView doc={open.doc} closeHref={closeHref} linkTo={open.linkTo} variant={mode === "cover" ? "screen" : "panel"} />
        </ScreenBoundary>
      </div>
    </>
  );
}
