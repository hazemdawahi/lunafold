import { useCallback, useEffect, useRef, useState } from "react";
import { keptContents, readContents, type Contents } from "../../files/readFile.ts";

export interface ContentsState {
  /** What is read of the file; while other contents are on their way, the ones before. */
  bytes: Uint8Array | null;
  /** Other contents than `bytes` are on their way. */
  waiting: boolean;
  error: unknown;
  reload: () => void;
}

/**
 * The bytes of a file as it is, or of an earlier version. New contents (another ETag) take the old ones' place once they
 * are there; what was read before on this page is there at once. `off` reads nothing: a file too large to show.
 */
export function useContents(c: Contents, off = false): ContentsState {
  // Which file and which version it is, and with the ETag which contents.
  const what = `${c.ns}\n${c.entry.path}\n${c.seq ?? ""}`;
  const key = `${what}\n${c.entry.etag ?? ""}`;
  const [state, setState] = useState<{ what: string; key: string; bytes: Uint8Array | null; error: unknown }>(() => ({ what, key, bytes: keptContents(c) ?? null, error: null }));
  const [tick, setTick] = useState(0);
  const asked = useRef(c);
  asked.current = c;
  // On the shelf already: shown in this very render, not after it.
  const here = state.key === key ? null : (keptContents(c) ?? null);
  useEffect(() => {
    if (off) return;
    let live = true;
    readContents(asked.current).then(
      (bytes) => live && setState({ what, key, bytes, error: null }),
      // The file as it was stays when its next contents fail to come; another version never shows under this one's name.
      (error: unknown) => live && setState((s) => ({ what, key, bytes: s.what === what ? s.bytes : null, error })),
    );
    return () => void (live = false);
  }, [what, key, tick, off]);
  const reload = useCallback(() => {
    setState((s) => ({ ...s, error: null }));
    setTick((n) => n + 1);
  }, []);
  return { bytes: here ?? state.bytes, waiting: state.key !== key && !here, error: state.key === key ? state.error : null, reload };
}
