import type { ReactNode } from "react";
import { Folder } from "lucide-react";
import { loadFolder } from "../../files/listed.ts";
import { baseName, joinPath, parentOf } from "../../files/paths.ts";
import { useKept } from "../../state/kept.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { Field, Input } from "../kit.tsx";

// A folder of the linked folder, for a file that goes somewhere: typed, or picked from the ones that are there. A name
// that is not there yet makes a new folder.

/** So many folders are offered at once: with a letter more there are fewer. */
const OFFER_MAX = 6;

/** The path without the slashes that one types around it. */
export const cleanFolder = (typed: string) => typed.trim().replace(/^\/+|\/+$/g, "").normalize("NFC");

/**
 * The folders inside the last one that is written out, whose names begin with what is typed after it. A tool's own
 * (`.git`, `.claude`) are offered once their dot is typed.
 */
export function offered(typed: string, folders: readonly string[]): string[] {
  const start = typed.trim().replace(/^\/+/, "").normalize("NFC").toLowerCase();
  const dots = baseName(start).startsWith(".");
  return folders.filter((f) => f.toLowerCase().startsWith(start) && f.toLowerCase() !== start && (dots || !baseName(f).startsWith("."))).slice(0, OFFER_MAX);
}

export function FolderField({ ns, value, onChange, label = "Folder", hint, error }: { ns: string; value: string; onChange: (folder: string) => void; label?: string; hint?: ReactNode; error?: ReactNode }) {
  const path = value.trim().replace(/^\/+/, "").normalize("NFC");
  // "docs/dr" offers what is in docs; "docs/" too.
  const dir = path.includes("/") ? parentOf(path) : "";
  const res = useKept(`folder:${ns}:${dir}`, () => loadFolder(ns, dir));
  const folders = (res.data?.entries ?? []).filter((e) => e.kind === "dir").map((e) => e.path);
  const rows = offered(path === "" ? "" : joinPath(dir, baseName(path)), folders);
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <Field label={label} hint={hint} error={error}>
        <Input value={value} onChange={(e) => onChange(e.currentTarget.value)} autoCapitalize="off" autoCorrect="off" autoComplete="off" spellCheck={false} />
      </Field>
      {rows.length > 0 ? (
        <ul role="list" aria-label="Folders that are there" data-slot="folder-offers" className="flex flex-wrap gap-1.5">
          {rows.map((f) => (
            <li key={f} className="min-w-0">
              <button
                type="button"
                // With a slash after it the field offers what is inside at once.
                onClick={() => onChange(`${f}/`)}
                // The app's quiet ground with its thin edge: it shows on the page and on a sheet, in both themes.
                className="flex h-10 max-w-full items-center gap-2 rounded-full bg-(--bar) px-3.5 text-sm font-medium shadow-[inset_0_0_0_1px_var(--border)] outline-none press hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/50 md:h-9"
              >
                <Folder aria-hidden="true" strokeWidth={1.8} className="size-4 shrink-0 text-muted-foreground" />
                <span className="truncate">
                  <RemoteText text={baseName(f)} />
                </span>
              </button>
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}
