import { useEffect, useState } from "preact/hooks";
import type { Space } from "../contract.ts";
import { app } from "../state/app.ts";
import { useStore } from "../state/store.ts";

const NO_SPACES: Space[] = [];

export function useSpaces(): Space[] {
  return useStore(app, (s) => s.status?.spaces ?? NO_SPACES);
}

/** Re-renders every `ms` for relative times and countdowns. */
export function useNow(ms = 30_000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = window.setInterval(() => setNow(Date.now()), ms);
    return () => window.clearInterval(t);
  }, [ms]);
  return now;
}

/** Object URL for a blob, revoked when the component unmounts or the blob changes. */
export function useObjectUrl(make: (() => string) | null, deps: unknown[]): string | null {
  const [url, setUrl] = useState<string | null>(null);
  useEffect(() => {
    if (!make) return setUrl(null);
    let u: string | null = null;
    try {
      u = make();
    } catch {
      u = null;
    }
    setUrl(u);
    return () => {
      if (u) URL.revokeObjectURL(u);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);
  return url;
}
