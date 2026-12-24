import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { SquareArrowOutUpRight } from "lucide-react";
import { D, type Entry } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { blobUrlFor, openBlobUrl } from "../../files/blobPolicy.ts";
import { decodeText } from "../../files/editorDoc.ts";
import { fileKind, isCode, maybeText, type ContentKind, type FileKind } from "../../files/fileTypes.ts";
import { baseName, parentOf } from "../../files/paths.ts";
import { readContents } from "../../files/readFile.ts";
import { columnName, isNumber, parseSheet, type SheetData } from "../../files/sheet.ts";
import { formatBytes } from "../../lib/format.ts";
import { CopyButton } from "../../render/CodeBlock.tsx";
import { Coloured, languageOfPath, useColours } from "../../render/colours.tsx";
import { LinkResolver, Markdown } from "../../render/Markdown.tsx";
import { Escaped } from "../../render/remoteText.tsx";
import { docRefOf, isMarkdownPath, type DocRef } from "../../state/docLinks.ts";
import { useSpaces } from "../hooks.ts";
import { ActionButton } from "../kit.tsx";
import { useAsync } from "../useAsync.ts";
import { QUIET } from "../projects/look.ts";
import { Arriving, SkeletonContent } from "../projects/skeletons.tsx";
import { Failed } from "../shared/Page.tsx";
import { Note } from "./parts.tsx";
import { useContents, type ContentsState } from "./useContents.ts";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";

// What a file holds (auth.md §9): text as text, Markdown as a document built from tokens (never from HTML), images (SVG
// included) only through <img> with typed blob URLs, PDFs in a frame of the hub's inline response plus "Open" through a
// PDF blob URL, media from the inline URL, spreadsheets as text cells parsed in a worker.
//
// A preview shows contents by their ETag: new ones are fetched and take the old ones' place, which stay on the page until
// then. The same goes for an earlier version, and for the one that another machine wrote (`entry` and `seq` say which).

const TEXT_PREVIEW_CHARS = 400_000;

export interface PreviewProps {
  ns: string;
  /** The file as it is, or as it was in the version `seq`. */
  entry: Entry;
  seq?: number;
  /** Where a link in a document leads. */
  linkTo: (ref: DocRef) => string;
}

/**
 * The contents once they are there; before that their shape, and a failure with the way to ask again. `ready` is false
 * while the page still has something to do with them, so that one shape stands for both waits.
 */
function Contents({ of, kind, ready = true, children }: { of: ContentsState; kind: ContentKind; ready?: boolean; children: (bytes: Uint8Array) => ReactNode }) {
  return (
    <Arriving waiting={!of.error && !(of.bytes && ready)} shape={<SkeletonContent kind={kind} />} onAgain={of.reload} className="gap-3">
      {of.error ? <Failed error={of.error} onRetry={of.reload} /> : null}
      {of.bytes && ready ? (
        <div data-slot="contents" aria-busy={of.waiting || undefined} className={cn("flex min-w-0 flex-col gap-3 transition-opacity duration-(--motion-base)", of.waiting && "opacity-60")}>
          {children(of.bytes)}
        </div>
      ) : null}
    </Arriving>
  );
}

const MONO = "type-code";

/** Text as it is written. Code has its line numbers and scrolls sideways; anything else wraps, to be read on a phone. */
function TextView({ text, path }: { text: string; path: string }) {
  const code = isCode(path);
  const cut = text.length > TEXT_PREVIEW_CHARS;
  const shown = cut ? text.slice(0, TEXT_PREVIEW_CHARS) : text;
  const colours = useColours(shown, code ? languageOfPath(path) : null);
  // One text for all numbers, beside one text for all lines: a file of many thousand lines stays light.
  const numbers = useMemo(() => {
    if (!code) return "";
    const lines = shown.split("\n").length - (shown.endsWith("\n") ? 1 : 0);
    return Array.from({ length: Math.max(1, lines) }, (_, i) => i + 1).join("\n");
  }, [shown, code]);
  return (
    <>
      <div data-slot="text-frame" className="relative flex min-w-0 overflow-hidden rounded-2xl bg-(--code-bg)">
        {code ? (
          <pre aria-hidden="true" data-slot="line-numbers" className={cn(MONO, "shrink-0 py-3.5 pr-3 pl-4 text-right text-muted-foreground select-none")}>
            {numbers}
          </pre>
        ) : null}
        {/* A tab stop, so that the keyboard can scroll a line wider than the screen. */}
        <pre
          data-slot="text-view"
          tabIndex={0}
          role="region"
          aria-label="File text"
          className={cn(MONO, "min-w-0 flex-1 rounded-2xl py-3.5 pr-4 outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:ring-inset", code ? "overflow-x-auto pl-1 whitespace-pre" : "pl-4 whitespace-pre-wrap [overflow-wrap:anywhere]")}
        >
          <Coloured text={shown} colours={colours} />
        </pre>
        {text.trim() ? (
          // On the code's own ground, over the end of a long first line, which fades out before it.
          <div className="absolute top-2 right-2 rounded-[10px] bg-(--code-bg) before:pointer-events-none before:absolute before:inset-y-0 before:right-full before:w-6 before:bg-linear-to-l before:from-(--code-bg) before:to-transparent">
            <CopyButton text={text} label="Copy the file" />
          </div>
        ) : null}
      </div>
      {cut ? <p className={QUIET}>This is the start of the file. Download it to see all of it.</p> : null}
    </>
  );
}

const TOO_LARGE = "This file is too large to show here. Download it instead.";
const NO_TEXT = "This file is not text, so it cannot show here.";

function TextPreview({ ns, entry, seq }: PreviewProps) {
  const large = entry.size > D.editorMaxBytes;
  const of = useContents({ ns, entry, seq }, large);
  const decoded = useMemo(() => (of.bytes ? decodeText(of.bytes) : null), [of.bytes]);
  if (large) return <Note>{TOO_LARGE}</Note>;
  return (
    <Contents of={of} kind={isCode(entry.path) ? "code" : "text"}>
      {() => (decoded ? decoded.text === "" ? <Note>This file is empty.</Note> : <TextView text={decoded.text} path={entry.path} /> : <Note>{NO_TEXT}</Note>)}
    </Contents>
  );
}

/**
 * A Markdown file as a page, the same wherever it opens: beside a screen, over it, as a phone's whole page from a link in
 * a session, and on the file's own page. A link to another file leads where `linkTo` says; a relative one starts at this
 * file's folder.
 */
function DocumentPreview({ ns, entry, seq, linkTo }: PreviewProps) {
  const spaces = useSpaces();
  const large = entry.size > D.editorMaxBytes;
  const of = useContents({ ns, entry, seq }, large);
  const decoded = useMemo(() => (of.bytes ? decodeText(of.bytes) : null), [of.bytes]);
  const openFile = useMemo(() => {
    const base = { spaceId: ns, dir: parentOf(entry.path) };
    return (target: string) => {
      const ref = docRefOf(target, base, spaces);
      return ref ? linkTo(ref) : null;
    };
  }, [ns, entry.path, spaces, linkTo]);
  if (large) return <Note>{TOO_LARGE}</Note>;
  return (
    <div data-slot="doc-page" className="min-w-0">
      <Contents of={of} kind="document">
        {() =>
          !decoded ? (
            <Note>{NO_TEXT}</Note>
          ) : decoded.text.trim() === "" ? (
            <Note>This file is empty.</Note>
          ) : (
            <article data-slot="doc-body" className="lf-prose lf-doc min-w-0">
              <LinkResolver.Provider value={openFile}>
                <Markdown source={decoded.text} />
              </LinkResolver.Provider>
            </article>
          )
        }
      </Contents>
    </div>
  );
}

/** Behind an image, so that the see-through parts of a PNG or an SVG show as such in the light and the dark theme. */
const CHECKER = { backgroundImage: "repeating-conic-gradient(var(--muted) 0% 25%, transparent 0% 50%)", backgroundSize: "16px 16px" } as const;

/** A picture, whole in the window; a tap shows it at its own size, to look at a detail. */
function ImagePreview({ ns, entry, seq, kind }: PreviewProps & { kind: FileKind }) {
  const of = useContents({ ns, entry, seq });
  const [url, setUrl] = useState<{ bytes: Uint8Array; href: string } | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [whole, setWhole] = useState(true);
  const [larger, setLarger] = useState(false);
  const made = useRef<string | null>(null);
  const { bytes } = of;
  useEffect(() => {
    if (!bytes) return;
    try {
      const href = blobUrlFor(bytes as BlobPart, kind.mime);
      // The picture on the page stays until the next one can take its place.
      if (made.current) URL.revokeObjectURL(made.current);
      made.current = href;
      setUrl({ bytes, href });
      setError(null);
    } catch (e) {
      setError(e);
    }
  }, [bytes, kind.mime]);
  useEffect(() => () => void (made.current && URL.revokeObjectURL(made.current)), []);
  if (error) return <Failed error={error} />;
  const picture = (href: string) => (
    <img
      data-slot="image-view"
      className={cn("block h-auto rounded-xl", whole ? "max-h-[72dvh] max-w-full" : "max-w-none")}
      style={CHECKER}
      src={href}
      alt={baseName(entry.path)}
      onLoad={(e) => setLarger(e.currentTarget.naturalWidth > e.currentTarget.clientWidth)}
    />
  );
  return (
    <Contents of={of} kind="picture" ready={url !== null}>
      {() =>
        !url ? null : larger || !whole ? (
          <button
            type="button"
            aria-label={whole ? "Show the picture at its own size" : "Show the whole picture"}
            onClick={() => setWhole((v) => !v)}
            className={cn("flex max-w-full rounded-2xl outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50", whole ? "cursor-zoom-in justify-center" : "max-h-[80dvh] cursor-zoom-out overflow-auto")}
          >
            {picture(url.href)}
          </button>
        ) : (
          <div className="flex justify-center">{picture(url.href)}</div>
        )
      }
    </Contents>
  );
}

function PdfPreview({ ns, entry, seq }: PreviewProps) {
  const open = async () => {
    const bytes = await readContents({ ns, entry, seq });
    const u = blobUrlFor(bytes as BlobPart, "application/pdf");
    openBlobUrl(u, "application/pdf");
    setTimeout(() => URL.revokeObjectURL(u), 60_000);
  };
  return (
    <div className="flex min-w-0 flex-col items-start gap-3">
      {/* A new version is another frame: the browser has no other way to read the file again. */}
      <iframe key={entry.etag ?? ""} data-slot="pdf-view" className="h-[72dvh] w-full rounded-2xl border bg-white" src={filesApi.fileUrl(ns, entry.path, { inline: true, atSeq: seq })} title="PDF preview" referrerPolicy="no-referrer" />
      <ActionButton variant="outline" onClick={open}>
        <SquareArrowOutUpRight aria-hidden="true" className="size-[18px]" />
        Open full PDF
      </ActionButton>
    </div>
  );
}

function MediaPreview({ ns, entry, seq, kind }: PreviewProps & { kind: FileKind }) {
  const src = filesApi.fileUrl(ns, entry.path, { inline: true, atSeq: seq });
  return kind.preview === "audio" ? (
    <audio key={entry.etag ?? ""} controls preload="metadata" src={src} className="block w-full" />
  ) : (
    <video key={entry.etag ?? ""} controls playsInline preload="metadata" src={src} className="block max-h-[75dvh] w-full rounded-2xl bg-black" />
  );
}

// The cells take their look from the table, so that a sheet of 2,000 rows carries no class name on each of them: numbers
// stand at the right, under each other, and the frame around the table has the line of its last column and row.
const SHEET_CELLS = cn(
  "border-separate border-spacing-0 text-[13px] leading-5",
  "[&_td]:max-w-80 [&_td]:truncate [&_td]:border-r [&_td]:border-b [&_td]:px-2.5 [&_td]:py-1 [&_td]:whitespace-pre",
  "[&_td[data-number]]:text-right [&_td[data-number]]:tabular-nums",
  "[&_th]:border-r [&_th]:border-b [&_th]:bg-muted [&_th]:px-2.5 [&_th]:py-1 [&_th]:text-xs [&_th]:font-medium [&_th]:text-muted-foreground [&_th]:tabular-nums",
  "[&_tr>*:last-child]:border-r-0 [&_tbody_tr:last-child>*]:border-b-0",
  "[&_thead_th]:sticky [&_thead_th]:top-0 [&_thead_th]:z-10 [&_thead_th:first-child]:left-0 [&_thead_th:first-child]:z-20",
  "[&_tbody_th]:sticky [&_tbody_th]:left-0 [&_tbody_th]:text-right",
);

function SheetTables({ sheets }: { sheets: readonly SheetData[] }) {
  const [active, setActive] = useState("0");
  const sheet = sheets[Number(active)] ?? sheets[0];
  if (!sheet) return <Note>The spreadsheet is empty.</Note>;
  const cols = sheet.rows.reduce((n, r) => Math.max(n, r.length), 0);
  const table = (
    <>
      <div data-slot="sheet-table" tabIndex={0} role="region" aria-label="Cells" className="max-h-[70dvh] w-fit max-w-full overflow-auto rounded-2xl border bg-card outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50">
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
                {Array.from({ length: cols }, (_, j) => {
                  const cell = r[j] ?? "";
                  return (
                    <td key={j} data-number={isNumber(cell) || undefined}>
                      <Escaped text={cell} />
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {sheet.truncatedRows || sheet.truncatedCols ? (
        <p className={cn(QUIET, "pt-3")}>
          These are the first {D.sheetRowsMax.toLocaleString()} rows and {D.sheetColumnsMax.toLocaleString()} columns.
        </p>
      ) : null}
    </>
  );
  if (sheets.length < 2) return <div>{table}</div>;
  return (
    <Tabs value={active} onValueChange={setActive} className="min-w-0 gap-3">
      {/* 44 px to a finger, each of them. */}
      <TabsList aria-label="Sheets" className="max-w-full justify-start overflow-x-auto [scrollbar-width:none] max-md:group-data-[orientation=horizontal]/tabs:h-[53px]">
        {sheets.map((s, i) => (
          <TabsTrigger key={i} value={String(i)} className="flex-none">
            <Escaped text={s.name} />
          </TabsTrigger>
        ))}
      </TabsList>
      <TabsContent value={active} tabIndex={-1} className="min-w-0">
        {table}
      </TabsContent>
    </Tabs>
  );
}

function SheetPreview({ ns, entry, seq }: PreviewProps) {
  const large = entry.size > D.sheetInputMaxBytes;
  const of = useContents({ ns, entry, seq }, large);
  const { bytes } = of;
  const read = useAsync(async () => (bytes ? await parseSheet(bytes) : undefined), [bytes]);
  if (large) return <Note>This spreadsheet is larger than {formatBytes(D.sheetInputMaxBytes)}. Download it instead.</Note>;
  return (
    <Contents of={of} kind="sheet" ready={!!read.data || !!read.error}>
      {() => (read.data ? <SheetTables sheets={read.data} /> : <Failed error={read.error} />)}
    </Contents>
  );
}

/** The preview for a file's kind. */
export function Preview(props: PreviewProps) {
  const { entry } = props;
  if (entry.kind === "symlink") {
    return (
      <Note>
        This is a link to <Escaped text={entry.target ?? "another file"} />.
      </Note>
    );
  }
  if (isMarkdownPath(entry.path)) return <DocumentPreview {...props} />;
  const name = baseName(entry.path);
  const kind = fileKind(name);
  switch (kind.preview) {
    case "text":
      return <TextPreview {...props} />;
    case "image":
    case "svg":
      return <ImagePreview {...props} kind={kind} />;
    case "pdf":
      return <PdfPreview {...props} />;
    case "audio":
    case "video":
      return <MediaPreview {...props} kind={kind} />;
    case "sheet":
      return <SheetPreview {...props} />;
    default:
      return maybeText(name, entry.size) ? <TextPreview {...props} /> : <Note>There is no preview for this kind of file.</Note>;
  }
}
