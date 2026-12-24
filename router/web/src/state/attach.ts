import type { PromptContentBlock } from "../contract.ts";
import { describeError } from "../api/errors.ts";
import { blobUrlFor } from "../files/blobPolicy.ts";
import type { Ready } from "./attachWork.ts";
import { isRemembered, rememberPicture } from "./pictures.ts";
import { promptContent } from "./prompt.ts";
import { createStore, type Store } from "./store.ts";

// The photos and files that go with a prompt, before it is sent. They are on their way to the hub from the moment they
// are chosen, so that Send does not wait for them. Nothing here knows a session: a photo is part of the prompt itself,
// and a file gets its folder when the prompt leaves (finish). The work itself is loaded with the first one
// (attachWork.ts).

export interface Attachment {
  id: string;
  kind: "photo" | "file";
  name: string;
  size: number;
  /** An address of its picture in this page; null for a file. */
  preview: string | null;
  state: "working" | "ready" | "failed";
  /** How much is with the hub, from 0 to 1; null while nobody can say. */
  done: number | null;
  problem: string | null;
}

/** Where the files of a prompt go: a folder of a linked folder. */
export interface AttachPlace {
  spaceId: string;
  dir: string;
}

const PHOTO = /^image\/(?!svg)/;
const PHOTO_NAME = /\.(?:avif|gif|heic|heif|jpe?g|png|webp)$/i;

/** A picture no browser shows as it is (HEIC) gets its address once it has been made into one that they show. */
function previewOf(picture: Blob): string | null {
  try {
    return blobUrlFor(picture, picture.type);
  } catch {
    return null;
  }
}

interface Work {
  /** Null for a picture that the hub had already. */
  file: File | null;
  stop: AbortController;
  ready: Promise<Ready | null>;
}

let nextId = 0;
/** Who holds each one now: a prompt that leaves takes them along while they are still on their way. */
const holders = new Map<string, Attachments>();

export class Attachments {
  readonly store: Store<{ list: Attachment[] }> = createStore<{ list: Attachment[] }>({ list: [] });
  private readonly work = new Map<string, Work>();

  get list(): Attachment[] {
    return this.store.get().list;
  }

  private change(id: string, patch: Partial<Attachment>): void {
    this.store.set((s) => ({ list: s.list.map((a) => (a.id === id ? { ...a, ...patch } : a)) }));
  }

  add(files: Iterable<File>): void {
    for (const file of files) {
      const photo = PHOTO.test(file.type) || (file.type === "" && PHOTO_NAME.test(file.name));
      const id = `a${++nextId}`;
      const one: Attachment = {
        id,
        kind: photo ? "photo" : "file",
        name: file.name || (photo ? "Photo" : "File"),
        size: file.size,
        preview: photo ? previewOf(file) : null,
        state: "working",
        done: null,
        problem: null,
      };
      holders.set(id, this);
      this.store.set((s) => ({ list: [...s.list, one] }));
      this.start(id, file, one.kind);
    }
  }

  private start(id: string, file: File, kind: Attachment["kind"]): void {
    const stop = new AbortController();
    const tell = (patch: Partial<Attachment>) => holders.get(id)?.change(id, patch);
    const onDone = (done: number) => tell({ done });
    const ready = import("./attachWork.ts")
      .then((w) => (kind === "photo" ? w.readyPhoto(file, stop.signal, onDone) : w.readyFile(file, stop.signal, onDone)))
      .then(
        (r) => {
          const mine = holders.get(id)?.list.find((a) => a.id === id);
          const preview = r.kind === "photo" && mine ? (mine.preview ?? (r.blob ? previewOf(r.blob) : null)) : null;
          // The message shows the picture that was chosen, not one it has to load again.
          if (r.kind === "photo" && preview) rememberPicture(r.sha256, preview);
          tell({ state: "ready", done: 1, preview });
          return r;
        },
        (e: unknown) => {
          if (!stop.signal.aborted) tell({ state: "failed", problem: describeError(e) });
          return null;
        },
      );
    this.work.set(id, { file, stop, ready });
  }

  /** Pictures that the hub has already, from a prompt that is taken back. `address` finds them for the eye. */
  addStored(pictures: ReadonlyArray<{ sha256: string; mimeType: string }>, address: (sha256: string, mimeType: string) => Promise<string>): void {
    for (const { sha256, mimeType } of pictures) {
      const id = `a${++nextId}`;
      holders.set(id, this);
      this.work.set(id, { file: null, stop: new AbortController(), ready: Promise.resolve({ kind: "photo", sha256, mimeType }) });
      this.store.set((s) => ({ list: [...s.list, { id, kind: "photo", name: "Photo", size: 0, preview: null, state: "ready", done: 1, problem: null }] }));
      address(sha256, mimeType).then(
        (preview) => holders.get(id)?.change(id, { preview }),
        () => undefined,
      );
    }
  }

  /** Tries again after a failure. */
  again(id: string): void {
    const w = this.work.get(id);
    const a = this.list.find((x) => x.id === id);
    if (!w?.file || !a) return;
    this.change(id, { state: "working", done: null, problem: null });
    this.start(id, w.file, a.kind);
  }

  remove(id: string): void {
    const a = this.list.find((x) => x.id === id);
    this.work.get(id)?.stop.abort();
    this.work.delete(id);
    holders.delete(id);
    if (a?.preview && !isRemembered(a.preview)) URL.revokeObjectURL(a.preview);
    this.store.set((s) => ({ list: s.list.filter((x) => x.id !== id) }));
  }

  clear(): void {
    for (const { id } of this.list) this.remove(id);
  }

  /** Gives everything to `other`, behind what it holds; what is on its way goes on there. */
  moveTo(other: Attachments): Attachments {
    const { list } = this;
    for (const [id, w] of this.work) {
      other.work.set(id, w);
      holders.set(id, other);
    }
    this.work.clear();
    if (list.length > 0) {
      this.store.set({ list: [] });
      other.store.set((s) => ({ list: [...s.list, ...list] }));
    }
    return other;
  }

  /** The blocks of the prompt, once everything is with the hub. The files are then in their folder, under a free name. */
  async finish(text: string, place: AttachPlace | null): Promise<PromptContentBlock[]> {
    const { list } = this;
    const ready = await Promise.all(list.map((a) => this.work.get(a.id)?.ready ?? null));
    const lost = list.find((_, i) => ready[i] === null);
    if (lost) throw new Error(`${lost.name} did not arrive. Try again, or send without it.`);
    const pictures = ready.flatMap((r) => (r?.kind === "photo" ? [{ sha256: r.sha256, mimeType: r.mimeType }] : []));
    const files = ready.flatMap((r) => (r?.kind === "file" ? [r.file] : []));
    if (files.length === 0) return promptContent(text, pictures, []);
    if (!place) throw new Error("There is no folder for the files.");
    const { putInto } = await import("./attachWork.ts");
    return promptContent(text, pictures, await putInto(place, files));
  }
}
