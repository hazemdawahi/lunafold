import type { ComponentChildren, TargetedMouseEvent } from "preact";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { describeError } from "../api/errors.ts";
import { PasskeyCancelled } from "../auth/passkeys.ts";
import { StepUpCancelled } from "../auth/stepUp.ts";
import { toast } from "../state/app.ts";

// Small shared UI pieces.

const ICONS: Record<string, string[]> = {
  back: ["M15 5l-7 7 7 7"],
  send: ["M5 12h13", "M12 5l7 7-7 7"],
  stop: ["M7 7h10v10H7z"],
  more: ["M5 12h.01", "M12 12h.01", "M19 12h.01"],
  folder: ["M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"],
  file: ["M7 3h7l5 5v13H7z", "M14 3v5h5"],
  upload: ["M12 16V4", "M7 9l5-5 5 5", "M5 20h14"],
  download: ["M12 4v12", "M7 11l5 5 5-5", "M5 20h14"],
  refresh: ["M20 11a8 8 0 1 0-2.3 5.7", "M20 5v6h-6"],
  check: ["M5 13l4 4 10-10"],
  x: ["M6 6l12 12", "M18 6L6 18"],
  trash: ["M5 7h14", "M10 7V4h4v3", "M7 7l1 13h8l1-13"],
  edit: ["M4 20h4L19 9l-4-4L4 16z"],
  lock: ["M6 11h12v9H6z", "M8 11V8a4 4 0 0 1 8 0v3"],
  warn: ["M12 4l9 16H3z", "M12 10v4", "M12 17h.01"],
  plus: ["M12 5v14", "M5 12h14"],
  share: ["M12 4v11", "M8 8l4-4 4 4", "M5 13v7h14v-7"],
  history: ["M4 12a8 8 0 1 0 2.3-5.7", "M4 4v5h5", "M12 8v5l3 2"],
  key: ["M14 10a4 4 0 1 0-1 2.6L20 20", "M17 17l2-2"],
  laptop: ["M5 6h14v9H5z", "M3 18h18"],
  cloud: ["M7 18h10a4 4 0 0 0 .5-8 6 6 0 0 0-11.5 1.5A3.3 3.3 0 0 0 7 18z"],
  chat: ["M4 5h16v11H9l-5 4z"],
  status: ["M4 13h4l2-6 4 12 2-6h4"],
  menu: ["M4 7h16", "M4 12h16", "M4 17h16"],
  sliders: ["M4 7h9", "M17 7h3", "M4 17h3", "M11 17h9", "M15 5v4", "M9 15v4"],
  open: ["M14 4h6v6", "M20 4l-9 9", "M18 14v6H4V6h6"],
};

export function Icon({ name, size = 22, label }: { name: keyof typeof ICONS | string; size?: number; label?: string }) {
  const paths = ICONS[name] ?? ICONS.file!;
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden={label ? undefined : "true"}
      role={label ? "img" : undefined}
      aria-label={label}
    >
      {paths.map((d, i) => (
        <path key={i} d={d} />
      ))}
    </svg>
  );
}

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

export function TopBar({ title, sub, backHref, right }: { title: ComponentChildren; sub?: ComponentChildren; backHref?: string; right?: ComponentChildren }) {
  return (
    <header class="topbar">
      {backHref ? (
        <a class="icon-btn" href={backHref} aria-label="Back">
          <Icon name="back" />
        </a>
      ) : null}
      <h1>
        {title}
        {sub ? <span class="sub">{sub}</span> : null}
      </h1>
      {right}
    </header>
  );
}

export function Spinner({ label = "Loading" }: { label?: string }) {
  return <span class="spinner" role="status" aria-label={label} />;
}

export function Loading() {
  return (
    <div class="empty">
      <Spinner />
    </div>
  );
}

export function Empty({ children }: { children: ComponentChildren }) {
  return <div class="empty">{children}</div>;
}

export function ErrorBanner({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  if (!error) return null;
  return (
    <div class="banner error" role="alert">
      {typeof error === "string" ? error : describeError(error)}
      {onRetry ? (
        <div class="actions">
          <button class="btn small" onClick={onRetry}>
            Try again
          </button>
        </div>
      ) : null}
    </div>
  );
}

/** Errors the owner caused on purpose (cancelled passkey prompt) are not reported. */
export function reportError(e: unknown): void {
  if (e instanceof StepUpCancelled || e instanceof PasskeyCancelled) return;
  if ((e as { name?: string })?.name === "AbortError") return;
  toast(describeError(e), "error", 7000);
}

/** A button that runs an async action once at a time and reports failures. */
export function ActionButton({
  onClick,
  children,
  class: cls = "btn",
  disabled,
  label,
  type = "button",
}: {
  onClick: () => Promise<unknown> | unknown;
  children: ComponentChildren;
  class?: string;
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
  return (
    <button type={type} class={cls} disabled={disabled || busy} aria-busy={busy} aria-label={label} onClick={() => void run()}>
      {busy ? <Spinner label="Working" /> : null}
      {children}
    </button>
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

export function Sheet({ title, onClose, children, label }: { title: ComponentChildren; onClose: () => void; children: ComponentChildren; label?: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const close = useRef(onClose);
  close.current = onClose;
  // The sheet takes the focus once, as it opens: a layout effect runs before anything can be typed into its fields (an
  // effect runs a frame later and took the focus from a field already being typed in). Screens pass a new onClose on
  // every render, so the focus must not depend on it.
  useLayoutEffect(() => {
    ref.current?.focus();
  }, []);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && close.current();
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  const onBackdrop = (e: TargetedMouseEvent<HTMLDivElement>) => {
    if (e.target === e.currentTarget) onClose();
  };
  return (
    <div class="backdrop" onClick={onBackdrop}>
      <div class="sheet" role="dialog" aria-modal="true" aria-label={label ?? (typeof title === "string" ? title : undefined)} tabIndex={-1} ref={ref}>
        <div class="grabber" />
        <h2>{title}</h2>
        {children}
      </div>
    </div>
  );
}

export function Pill({ kind, children }: { kind?: string; children: ComponentChildren }) {
  return <span class={kind ? `pill ${kind}` : "pill"}>{children}</span>;
}
