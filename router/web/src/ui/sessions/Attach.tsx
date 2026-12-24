import { useEffect, useRef, useState, type ClipboardEvent, type RefObject } from "react";
import { Camera, FileText, Image, Plus, RotateCw, X, type LucideIcon } from "lucide-react";
import { formatBytes } from "../../lib/format.ts";
import { Attachments, type Attachment } from "../../state/attach.ts";
import { useStore } from "../../state/store.ts";
import { hasMouse } from "../device.ts";
import { Modal, useModalClose } from "../kit.tsx";
import { Making } from "../shared/Making.tsx";
import "./attach.css";

// Photos and files for a prompt: a round +, what was chosen as small pictures over the words, and the ways to bring
// them (the button, a paste, a drop). None of it knows a session: New session uses the same parts.
//
//   <AttachChips to={attachments} /> … <AttachButton to={attachments} />
//   <textarea onPaste={(e) => pasteFiles(attachments, e)} />
//   const over = useDropTarget(attachments, ref);

/** A phone or a tablet of Apple's asks "Photo library, Take photo, Choose files" itself. */
const asksItself = (): boolean => /iP(?:hone|ad|od)/.test(navigator.userAgent) || (navigator.maxTouchPoints > 1 && /Mac/.test(navigator.userAgent));

type Way = "camera" | "photos" | "files";
const WAYS: Array<{ way: Way; icon: LucideIcon; label: string }> = [
  { way: "camera", icon: Camera, label: "Camera" },
  { way: "photos", icon: Image, label: "Photos" },
  { way: "files", icon: FileText, label: "Files" },
];

function Ways({ onPick }: { onPick: (way: Way) => void }) {
  const close = useModalClose();
  return (
    <div className="-mx-2 flex flex-col">
      {WAYS.map(({ way, icon: Icon, label }) => (
        <button
          key={way}
          type="button"
          data-slot="attach-way"
          className="flex min-h-[56px] items-center gap-3.5 rounded-2xl px-3 text-left type-row font-semibold outline-none press hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60"
          onClick={() => {
            // The picker opens from this very tap: the sheet goes behind it.
            onPick(way);
            close();
          }}
        >
          <Icon aria-hidden="true" className="size-[22px] text-muted-foreground" strokeWidth={1.8} />
          {label}
        </button>
      ))}
    </div>
  );
}

export function AttachButton({ to, disabled }: { to: Attachments; disabled?: boolean }) {
  const input = useRef<HTMLInputElement>(null);
  const [asking, setAsking] = useState(false);
  const open = (way: Way | null) => {
    const el = input.current!;
    el.accept = way === "camera" || way === "photos" ? "image/*" : "";
    if (way === "camera") el.setAttribute("capture", "environment");
    else el.removeAttribute("capture");
    el.multiple = way !== "camera";
    el.click();
  };
  return (
    <>
      <button type="button" data-slot="attach" aria-label="Add a photo or a file" className="foot-button" disabled={disabled} onClick={() => (hasMouse() || asksItself() ? open(null) : setAsking(true))}>
        <Plus aria-hidden="true" className="size-[22px]" strokeWidth={1.8} />
      </button>
      <input
        ref={input}
        type="file"
        multiple
        hidden
        data-slot="attach-input"
        onChange={(e) => {
          to.add([...(e.currentTarget.files ?? [])]);
          // The same file can be chosen again after it was taken out.
          e.currentTarget.value = "";
        }}
      />
      {asking ? (
        <Modal title="Add to your message" slot="attach-ways" onClose={() => setAsking(false)}>
          <Ways onPick={open} />
        </Modal>
      ) : null}
    </>
  );
}

function Chip({ a, to }: { a: Attachment; to: Attachments }) {
  const failed = a.state === "failed";
  const says = failed ? a.problem : a.state === "working" ? "On its way" : null;
  return (
    <li data-slot="attached" data-state={a.state} title={says ? `${a.name}: ${says}` : a.name}>
      {a.kind === "photo" ? (
        <span className="attached-photo">
          {a.preview ? <img src={a.preview} alt={a.name} /> : <Image aria-hidden="true" className="size-5" />}
          {failed ? <span className="absolute inset-0 bg-black/45" /> : null}
        </span>
      ) : (
        <span className="attached-file">
          <FileText aria-hidden="true" className="row-span-2 size-5 text-muted-foreground" strokeWidth={1.8} />
          <span>
            <b>{a.name}</b>
          </span>
          <span className={failed ? "text-destructive" : "text-muted-foreground"}>{failed ? "Not sent" : formatBytes(a.size)}</span>
        </span>
      )}
      {a.state === "working" ? <Making {...(a.done === null || a.done === 0 ? {} : { done: a.done })} /> : null}
      {failed ? (
        <button type="button" aria-label={`Try again: ${a.name}`} className="absolute top-1/2 left-9 grid size-9 -translate-1/2 place-items-center rounded-full bg-black/60 text-white outline-none focus-visible:ring-[3px] focus-visible:ring-ring/60" onClick={() => to.again(a.id)}>
          <RotateCw className="size-4" />
        </button>
      ) : null}
      <button type="button" aria-label={`Take out ${a.name}`} className="attached-away" onClick={() => to.remove(a.id)}>
        <X aria-hidden="true" className="size-3.5" strokeWidth={2.6} />
      </button>
    </li>
  );
}

/** What goes with the prompt, over its words. */
export function AttachChips({ to }: { to: Attachments }) {
  const list = useStore(to.store, (s) => s.list);
  if (list.length === 0) return null;
  const lost = list.find((a) => a.state === "failed");
  return (
    <>
      <ul aria-label="Goes with your words" className="attached">
        {list.map((a) => (
          <Chip key={a.id} a={a} to={to} />
        ))}
      </ul>
      {lost ? (
        <p role="alert" className="px-[18px] pt-2.5 type-label text-destructive">
          {lost.name}: {lost.problem}
        </p>
      ) : null}
    </>
  );
}

/** A picture in the clipboard goes with the prompt. Words stay words, also where a program puts a picture of them along. */
export function pasteFiles(to: Attachments, e: ClipboardEvent): void {
  const files = [...e.clipboardData.files];
  if (files.length === 0 || e.clipboardData.getData("text/plain").trim() !== "") return;
  e.preventDefault();
  to.add(files);
}

const carriesFiles = (e: { dataTransfer: DataTransfer | null }): boolean => e.dataTransfer?.types.includes("Files") ?? false;

/** Takes files that are dropped on an element. True while some are held over it. */
export function useDropTarget(to: Attachments, target: RefObject<HTMLElement | null>): boolean {
  const [over, setOver] = useState(false);
  useEffect(() => {
    const el = target.current;
    if (!el) return;
    // Going from one part of the page to the next leaves one and enters the other.
    let depth = 0;
    const enter = (e: globalThis.DragEvent) => {
      if (!carriesFiles(e)) return;
      depth++;
      setOver(true);
    };
    const leave = (e: globalThis.DragEvent) => {
      if (!carriesFiles(e)) return;
      depth = Math.max(0, depth - 1);
      if (depth === 0) setOver(false);
    };
    const hold = (e: globalThis.DragEvent) => {
      if (!carriesFiles(e)) return;
      e.preventDefault();
      e.dataTransfer!.dropEffect = "copy";
    };
    const drop = (e: globalThis.DragEvent) => {
      if (!carriesFiles(e)) return;
      e.preventDefault();
      depth = 0;
      setOver(false);
      to.add([...e.dataTransfer!.files]);
    };
    el.addEventListener("dragenter", enter);
    el.addEventListener("dragleave", leave);
    el.addEventListener("dragover", hold);
    el.addEventListener("drop", drop);
    return () => {
      el.removeEventListener("dragenter", enter);
      el.removeEventListener("dragleave", leave);
      el.removeEventListener("dragover", hold);
      el.removeEventListener("drop", drop);
    };
  }, [to, target]);
  return over;
}
