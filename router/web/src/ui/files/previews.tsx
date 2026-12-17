import { useEffect, useState } from "preact/hooks";
import { D, type Entry } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { blobUrlFor, openBlobUrl } from "../../files/blobPolicy.ts";
import { decodeText } from "../../files/editorDoc.ts";
import { formatBytes } from "../../lib/format.ts";
import type { FileKind } from "../../files/fileTypes.ts";
import { parseSheet, type SheetData } from "../../files/sheet.ts";
import { Escaped } from "../../render/remoteText.tsx";
import { ActionButton, ErrorBanner, Spinner, useAsync } from "../kit.tsx";

// File previews (auth.md §9): text as text, images (SVG included) only through <img> with typed blob URLs, PDFs in a
// frame of the router's inline response plus "Open" through a PDF blob URL, media from the inline URL, spreadsheets as
// text cells parsed in a worker.

const TEXT_PREVIEW_CHARS = 400_000;

export function TextPreview({ ns, path, entry }: { ns: string; path: string; entry: Entry }) {
  const res = useAsync(async () => {
    if (entry.size > D.editorMaxBytes) return { tooLarge: true as const };
    const { bytes } = await filesApi.readFile(ns, path);
    return { tooLarge: false as const, decoded: decodeText(bytes) };
  }, [ns, path, entry.etag]);
  if (res.loading && !res.data) return <Spinner />;
  if (res.error) return <ErrorBanner error={res.error} onRetry={res.reload} />;
  const d = res.data!;
  if (d.tooLarge) return <p class="muted">Too large to preview here. Download it instead.</p>;
  if (!d.decoded) return <p class="muted">This file is not text.</p>;
  const text = d.decoded.text;
  return (
    <>
      <div class="text-view">
        <Escaped text={text.length > TEXT_PREVIEW_CHARS ? text.slice(0, TEXT_PREVIEW_CHARS) : text} />
      </div>
      {text.length > TEXT_PREVIEW_CHARS ? <p class="muted small-text">Showing the start of the file.</p> : null}
    </>
  );
}

export function ImagePreview({ ns, path, kind, entry }: { ns: string; path: string; kind: FileKind; entry: Entry }) {
  const [url, setUrl] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => {
    let made: string | null = null;
    let live = true;
    filesApi.readFile(ns, path).then(
      ({ bytes }) => {
        if (!live) return;
        try {
          made = blobUrlFor(bytes as BlobPart, kind.mime);
          setUrl(made);
        } catch (e) {
          setError(e);
        }
      },
      (e: unknown) => live && setError(e),
    );
    return () => {
      live = false;
      if (made) URL.revokeObjectURL(made);
    };
  }, [ns, path, kind.mime, entry.etag]);
  if (error) return <ErrorBanner error={error} />;
  if (!url) return <Spinner />;
  return <img class="viewer-img" src={url} alt={path} />;
}

export function PdfPreview({ ns, path }: { ns: string; path: string }) {
  const open = async () => {
    const { bytes } = await filesApi.readFile(ns, path);
    const u = blobUrlFor(bytes as BlobPart, "application/pdf");
    openBlobUrl(u, "application/pdf");
    setTimeout(() => URL.revokeObjectURL(u), 60_000);
  };
  return (
    <>
      <iframe class="viewer-frame" src={filesApi.fileUrl(ns, path, { inline: true })} title="PDF preview" referrerpolicy="no-referrer" />
      <div class="row-actions">
        <ActionButton class="btn" onClick={open}>
          Open full PDF
        </ActionButton>
      </div>
    </>
  );
}

export function MediaPreview({ ns, path, kind }: { ns: string; path: string; kind: FileKind }) {
  const src = filesApi.fileUrl(ns, path, { inline: true });
  return kind.preview === "audio" ? (
    <audio controls preload="metadata" src={src} style={{ width: "100%" }} />
  ) : (
    <video controls playsInline preload="metadata" src={src} style={{ width: "100%", borderRadius: "12px" }} />
  );
}

export function SheetPreview({ ns, path, entry }: { ns: string; path: string; entry: Entry }) {
  const [active, setActive] = useState(0);
  const res = useAsync<SheetData[]>(async () => {
    if (entry.size > D.sheetInputMaxBytes) throw new Error(`The spreadsheet is larger than ${formatBytes(D.sheetInputMaxBytes)}; download it instead.`);
    const { bytes } = await filesApi.readFile(ns, path);
    return parseSheet(bytes);
  }, [ns, path, entry.etag]);
  if (res.loading && !res.data) return <Spinner label="Opening spreadsheet" />;
  if (res.error) return <div class="banner error">{describeError(res.error)}</div>;
  const sheets = res.data ?? [];
  const sheet = sheets[active];
  if (!sheet) return <p class="muted">The spreadsheet is empty.</p>;
  const cols = sheet.rows.reduce((n, r) => Math.max(n, r.length), 0);
  return (
    <>
      {sheets.length > 1 ? (
        <div class="row-actions" role="tablist">
          {sheets.map((s, i) => (
            <button key={i} role="tab" aria-selected={i === active} class={i === active ? "btn small primary" : "btn small"} onClick={() => setActive(i)}>
              <Escaped text={s.name} />
            </button>
          ))}
        </div>
      ) : null}
      <div class="sheet-table">
        <table>
          <tbody>
            {sheet.rows.map((r, i) => (
              <tr key={i}>
                <th>{i + 1}</th>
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
        <p class="muted small-text">
          Showing the first {D.sheetRowsMax} rows and {D.sheetColumnsMax} columns.
        </p>
      ) : null}
    </>
  );
}
