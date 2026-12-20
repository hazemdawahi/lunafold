import { useEffect, useMemo, useRef, useState } from "react";
import { SquareArrowOutUpRight } from "lucide-react";
import { D, type Entry } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { blobUrlFor, openBlobUrl } from "../../files/blobPolicy.ts";
import { decodeText } from "../../files/editorDoc.ts";
import { fileKind, maybeText, type FileKind } from "../../files/fileTypes.ts";
import { baseName, parentOf } from "../../files/paths.ts";
import { parseSheet, type SheetData } from "../../files/sheet.ts";
import { formatBytes } from "../../lib/format.ts";
import { LinkResolver, Markdown } from "../../render/Markdown.tsx";
import { Escaped } from "../../render/remoteText.tsx";
import { docRefOf, isMarkdownPath, type DocRef } from "../../state/docLinks.ts";
import { useSpaces } from "../hooks.ts";
import { ActionButton, Spinner, useAsync } from "../kit.tsx";
import { FOCUS, Note, Problem } from "./parts.tsx";
import { cn } from "@/lib/utils";

// File previews (auth.md §9): text as text, Markdown as a document built from tokens (never from HTML), images (SVG
// included) only through <img> with typed blob URLs, PDFs in a frame of the router's inline response plus "Open"
// through a PDF blob URL, media from the inline URL, spreadsheets as text cells parsed in a worker.
//
// Every preview is keyed by the entry's ETag: a new version of the file is fetched and shown in place of the old one,
// which stays on the page until the new one is there (ui/files/useEntry.ts follows the file).

const TEXT_PREVIEW_CHARS = 400_000;

function Waiting({ label }: { label?: string }) {
  return (
    <div className="py-10 text-center">
      <Spinner label={label} />
    </div>
  );
}

export function TextPreview({ ns, path, entry }: { ns: string; path: string; entry: Entry }) {
  const res = useAsync(async () => {
    if (entry.size > D.editorMaxBytes) return { tooLarge: true as const };
    const { bytes } = await filesApi.readFile(ns, path);
    return { tooLarge: false as const, decoded: decodeText(bytes) };
  }, [ns, path, entry.etag]);
  const d = res.data;
  if (!d) return res.error ? <Problem error={res.error} onRetry={res.reload} /> : <Waiting />;
  if (d.tooLarge) return <Note>Too large to preview here. Download it instead.</Note>;
  if (!d.decoded) return <Note>This file is not text.</Note>;
  const text = d.decoded.text;
  const cut = text.length > TEXT_PREVIEW_CHARS;
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <Problem error={res.error} onRetry={res.reload} />
      {/* A tab stop, so that the keyboard can scroll a line wider than the screen. */}
      <pre data-slot="text-view" tabIndex={0} role="region" aria-label="File text" className={cn("overflow-x-auto rounded-2xl border bg-card px-4 py-3.5 font-mono text-[13px] leading-[1.6] whitespace-pre", FOCUS)}>
        <Escaped text={cut ? text.slice(0, TEXT_PREVIEW_CHARS) : text} />
      </pre>
      {cut ? <p className="px-1 text-[13px] leading-5 text-muted-foreground">Showing the start of the file.</p> : null}
    </div>
  );
}

/**
 * A Markdown file as a document, the way a link in the chat shows it. A link to another file of the space leads where
 * `linkTo` says; a relative one starts at this file's folder.
 */
export function MarkdownPreview({ ns, path, entry, linkTo }: { ns: string; path: string; entry: Entry; linkTo: (ref: DocRef) => string }) {
  const spaces = useSpaces();
  const res = useAsync(async () => {
    if (entry.size > D.editorMaxBytes) return { tooLarge: true as const };
    const { bytes } = await filesApi.readFile(ns, path);
    return { tooLarge: false as const, decoded: decodeText(bytes) };
  }, [ns, path, entry.etag]);
  const openFile = useMemo(() => {
    const base = { spaceId: ns, dir: parentOf(path) };
    return (target: string) => {
      const ref = docRefOf(target, base, spaces);
      return ref ? linkTo(ref) : null;
    };
  }, [ns, path, spaces, linkTo]);
  const d = res.data;
  if (!d) return res.error ? <Problem error={res.error} onRetry={res.reload} /> : <Waiting />;
  if (d.tooLarge) return <Note>Too large to show here. Download it instead.</Note>;
  if (!d.decoded) return <Note>This file is not text.</Note>;
  return (
    <>
      <Problem error={res.error} onRetry={res.reload} className="mb-4" />
      <article data-slot="doc-body" className="lf-prose lf-doc min-w-0">
        <LinkResolver.Provider value={openFile}>
          <Markdown source={d.decoded.text} />
        </LinkResolver.Provider>
      </article>
    </>
  );
}

/** Behind an image, so that the see-through parts of a PNG or an SVG show as such in the light and the dark theme. */
const CHECKER = { backgroundImage: "repeating-conic-gradient(var(--muted) 0% 25%, transparent 0% 50%)", backgroundSize: "16px 16px" } as const;

export function ImagePreview({ ns, path, kind, entry }: { ns: string; path: string; kind: FileKind; entry: Entry }) {
  const [url, setUrl] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  const shown = useRef<string | null>(null);
  useEffect(() => {
    let live = true;
    filesApi.readFile(ns, path).then(
      ({ bytes }) => {
        if (!live) return;
        try {
          const next = blobUrlFor(bytes as BlobPart, kind.mime);
          // The picture on the page stays until the next one can take its place.
          if (shown.current) URL.revokeObjectURL(shown.current);
          shown.current = next;
          setUrl(next);
          setError(null);
        } catch (e) {
          setError(e);
        }
      },
      (e: unknown) => live && setError(e),
    );
    return () => {
      live = false;
    };
  }, [ns, path, kind.mime, entry.etag]);
  useEffect(
    () => () => {
      if (shown.current) URL.revokeObjectURL(shown.current);
    },
    [],
  );
  if (!url) return error ? <Problem error={error} /> : <Waiting />;
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <Problem error={error} />
      <div data-slot="image-frame" className="grid place-items-center overflow-hidden rounded-2xl border bg-card p-3">
        <img data-slot="image-view" className="block h-auto max-h-[75dvh] max-w-full rounded-md" style={CHECKER} src={url} alt={path} />
      </div>
    </div>
  );
}

export function PdfPreview({ ns, path, entry }: { ns: string; path: string; entry: Entry }) {
  const open = async () => {
    const { bytes } = await filesApi.readFile(ns, path);
    const u = blobUrlFor(bytes as BlobPart, "application/pdf");
    openBlobUrl(u, "application/pdf");
    setTimeout(() => URL.revokeObjectURL(u), 60_000);
  };
  return (
    <div className="flex min-w-0 flex-col gap-3">
      {/* A new version is another frame: the browser has no other way to read the file again. */}
      <iframe key={entry.etag ?? ""} data-slot="pdf-view" className="h-[70dvh] w-full rounded-2xl border bg-white" src={filesApi.fileUrl(ns, path, { inline: true })} title="PDF preview" referrerPolicy="no-referrer" />
      <div>
        <ActionButton variant="outline" onClick={open}>
          <SquareArrowOutUpRight aria-hidden="true" className="size-[18px]" />
          Open full PDF
        </ActionButton>
      </div>
    </div>
  );
}

export function MediaPreview({ ns, path, kind, entry }: { ns: string; path: string; kind: FileKind; entry: Entry }) {
  const src = filesApi.fileUrl(ns, path, { inline: true });
  return kind.preview === "audio" ? (
    <div className="rounded-2xl border bg-card p-3">
      <audio key={entry.etag ?? ""} controls preload="metadata" src={src} className="block w-full" />
    </div>
  ) : (
    <video key={entry.etag ?? ""} controls playsInline preload="metadata" src={src} className="block max-h-[75dvh] w-full rounded-2xl border bg-black" />
  );
}

/** A spreadsheet's name for its column `i`, counted from 0: A to Z, then AA, AB and so on. */
export function columnName(i: number): string {
  let name = "";
  for (let n = i + 1; n > 0; n = Math.floor((n - 1) / 26)) name = String.fromCharCode(65 + ((n - 1) % 26)) + name;
  return name;
}

const SHEET_TAB = "min-h-9 rounded-full border px-3.5 text-sm font-medium transition-colors aria-selected:border-transparent aria-selected:bg-primary aria-selected:text-primary-foreground";
// The cells take their look from the table, so that a sheet of 2,000 rows carries no class name on each of them.
const SHEET_CELLS = cn(
  "border-separate border-spacing-0 text-[13px] leading-5",
  "[&_td]:max-w-80 [&_td]:truncate [&_td]:border-r [&_td]:border-b [&_td]:px-2.5 [&_td]:py-1 [&_td]:whitespace-pre",
  "[&_th]:border-r [&_th]:border-b [&_th]:bg-muted [&_th]:px-2.5 [&_th]:py-1 [&_th]:text-xs [&_th]:font-medium [&_th]:text-muted-foreground [&_th]:tabular-nums",
  "[&_thead_th]:sticky [&_thead_th]:top-0 [&_thead_th]:z-10 [&_thead_th:first-child]:left-0 [&_thead_th:first-child]:z-20",
  "[&_tbody_th]:sticky [&_tbody_th]:left-0 [&_tbody_th]:text-right",
);

export function SheetPreview({ ns, path, entry }: { ns: string; path: string; entry: Entry }) {
  const [active, setActive] = useState(0);
  const res = useAsync<SheetData[]>(async () => {
    if (entry.size > D.sheetInputMaxBytes) throw new Error(`The spreadsheet is larger than ${formatBytes(D.sheetInputMaxBytes)}; download it instead.`);
    const { bytes } = await filesApi.readFile(ns, path);
    return parseSheet(bytes);
  }, [ns, path, entry.etag]);
  if (!res.data) return res.error ? <Problem error={res.error} /> : <Waiting label="Opening spreadsheet" />;
  const sheets = res.data;
  const sheet = sheets[active] ?? sheets[0];
  if (!sheet) return <Note>The spreadsheet is empty.</Note>;
  const cols = sheet.rows.reduce((n, r) => Math.max(n, r.length), 0);
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <Problem error={res.error} />
      {sheets.length > 1 ? (
        <div role="tablist" aria-label="Sheets" className="flex flex-wrap gap-2">
          {sheets.map((s, i) => (
            <button key={i} type="button" role="tab" aria-selected={s === sheet} className={cn(SHEET_TAB, FOCUS)} onClick={() => setActive(i)}>
              <Escaped text={s.name} />
            </button>
          ))}
        </div>
      ) : null}
      <div data-slot="sheet-table" tabIndex={0} role="region" aria-label="Cells" className={cn("max-h-[70dvh] overflow-auto rounded-2xl border bg-card", FOCUS)}>
        <table className={SHEET_CELLS}>
          <thead>
            <tr>
              <th aria-hidden="true" />
              {Array.from({ length: cols }, (_, j) => (
                <th key={j} scope="col">
                  {columnName(j)}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {sheet.rows.map((r, i) => (
              <tr key={i}>
                <th scope="row">{i + 1}</th>
                {Array.from({ length: cols }, (_, j) => (
                  <td key={j}>
                    <Escaped text={r[j] ?? ""} />
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {sheet.truncatedRows || sheet.truncatedCols ? (
        <p className="px-1 text-[13px] leading-5 text-muted-foreground">
          Showing the first {D.sheetRowsMax} rows and {D.sheetColumnsMax} columns.
        </p>
      ) : null}
    </div>
  );
}

/**
 * A Markdown file as a page, the same wherever it opens: beside a screen, over it, as a phone's whole page from a
 * link in the chat, and on the file screen. `className` gives the room around it.
 */
export function DocPage({ ns, entry, linkTo, className }: { ns: string; entry: Entry; linkTo: (ref: DocRef) => string; className?: string }) {
  return (
    <div data-slot="doc-page" className={cn("mx-auto w-full max-w-[46rem]", className)}>
      <MarkdownPreview ns={ns} path={entry.path} entry={entry} linkTo={linkTo} />
    </div>
  );
}

/**
 * The preview for a file's type. A Markdown file shows as a document (DocPage); `linkTo` says where its links to
 * other files of the space lead.
 */
export function Preview({ ns, entry, linkTo }: { ns: string; entry: Entry; linkTo: (ref: DocRef) => string }) {
  const name = baseName(entry.path);
  if (isMarkdownPath(entry.path)) return <DocPage ns={ns} entry={entry} linkTo={linkTo} />;
  const kind = fileKind(name);
  switch (kind.preview) {
    case "text":
      return <TextPreview ns={ns} path={entry.path} entry={entry} />;
    case "image":
    case "svg":
      return <ImagePreview ns={ns} path={entry.path} kind={kind} entry={entry} />;
    case "pdf":
      return <PdfPreview ns={ns} path={entry.path} entry={entry} />;
    case "audio":
    case "video":
      return <MediaPreview ns={ns} path={entry.path} kind={kind} entry={entry} />;
    case "sheet":
      return <SheetPreview ns={ns} path={entry.path} entry={entry} />;
    default:
      return maybeText(name, entry.size) ? <TextPreview ns={ns} path={entry.path} entry={entry} /> : <Note>No preview for this type.</Note>;
  }
}
