// Where a hub keeps the contents of files, decided from what setup finds out by itself, without a question
// (steps/storage.ts).
import type { StorageKind } from "../contract.ts";

export interface StorageFacts {
  /** `--storage`. */
  asked?: StorageKind;
  /** A Worker of this name is there. */
  exists: boolean;
  /**
   * What Cloudflare says about that Worker; `own`: it has the class `Blobs`. Null: Cloudflare does not tell. Ask whenever
   * the Worker is there: another computer may have made the hub, or given it a bucket, since this one last ran setup.
   */
  worker: { kind: StorageKind; bucket: string | null; own: boolean } | null;
  /**
   * Where the files are, as the hub itself says, and whether they are on their way to a bucket. Not what its deploy
   * names: after a rollback in Cloudflare's dashboard the two differ. Null: no answer, or a hub that does not tell; then
   * no move begins.
   */
  hub: { kind: StorageKind; moving: boolean } | null;
  /**
   * What setup on this computer recorded about this very Worker, else null. The rules below need it to be the whole last
   * answer, written before a bucket is made and before the deploy, with two exceptions. A move that begins (`make` with
   * `move`) stays `do` with the bucket's name until its deploy worked. An answer `do` keeps a name only when the record
   * said `do` before. For a bucket that somebody picked after `unknown_bucket` or `unknown_store`, `own` is true when no
   * record says otherwise: a class too many costs nothing, and without a class that is there Cloudflare refuses the deploy.
   */
  recorded: { storage: StorageKind; bucket: string | null; own: boolean } | null;
  /** Whether the account has R2; "unknown": it did not answer. */
  r2: "on" | "off" | "unknown";
}

/**
 * `unknown_store`: nobody tells where the files are, or a move was asked for and the hub itself does not tell.
 * `unknown_bucket`: they are in a bucket, and nobody tells which. `no_way_back`: `do` was asked for, but files are in a
 * bucket. `other_bucket_kind`: r2 was asked for over s3, or s3 over r2.
 */
export type StorageRefusal = "unknown_store" | "unknown_bucket" | "no_way_back" | "other_bucket_kind";

/**
 * `keep` always has a name; `make` without one: draw it. `ownStorage` is the one of `storageParts`. `move`: with this
 * deploy the hub begins to move its files to the bucket, or takes it up again, so it is made even when nothing else
 * changed.
 */
export interface StoragePick {
  storage: StorageKind;
  bucket: "make" | "keep" | "none";
  bucketName: string | null;
  ownStorage: boolean;
  move: boolean;
}
export type StorageChoice = StoragePick | { refuse: StorageRefusal };

const isBucket = (kind: StorageKind | undefined): kind is "r2" | "s3" => kind === "r2" || kind === "s3";

/**
 * The first rule that fits:
 *
 * 1. No hub yet: what was asked for, else r2 when R2 is on, else `do`. A recorded name is that of a run that was cut.
 * 2. The files are in a bucket, or on their way, when the hub or Cloudflare says so: keep that bucket. There is no way
 *    back to `do`, and none from one kind of bucket to the other. A record of a hub that had its own storage and got a
 *    bucket beats a `do` that only one of the two says: Cloudflare's is a rollback, and the files did not go back with
 *    it, and the hub's can be from right before that deploy.
 * 3. The files are in the hub's own storage: it stays, and asking for a bucket is the move. A move begins only when the
 *    hub itself says where its files are: after a rollback Cloudflare says `do` too, and a second, empty bucket would take
 *    the place of the first. A recorded name counts only from a move that was cut, else the bucket is that of an earlier hub.
 * 4. Only the record is left: a bucket decides (rule 2), and `do` does not. Another computer can have moved the files since.
 *
 * When nobody knows, it refuses and never falls back to a default: with the wrong storage a hub does not find its files.
 */
export function chooseStorage({ asked, exists, worker, hub, recorded, r2 }: StorageFacts): StorageChoice {
  if (!exists && worker === null && hub === null) {
    const storage = asked ?? (r2 === "on" ? "r2" : "do");
    if (storage === "do") return { storage, bucket: "none", bucketName: null, ownStorage: true, move: false };
    return { storage, bucket: "make", bucketName: recorded?.bucket ?? null, ownStorage: false, move: false };
  }

  const deployed = worker?.kind ?? hub?.kind;
  // Without a name a record of r2 or s3 says nothing: setup wrote r2 down before it knew anything about the hub.
  const bucketHub = recorded !== null && isBucket(recorded.storage) && recorded.bucket !== null ? recorded : null;

  if (
    hub?.moving ||
    isBucket(hub?.kind) ||
    isBucket(worker?.kind) ||
    (bucketHub !== null && (deployed === undefined || (bucketHub.own && (hub === null || worker === null))))
  ) {
    if (asked === "do") return { refuse: "no_way_back" };
    // A move that was cut has no kind in the record: the same command, run again, names it.
    const storage = [hub?.kind, worker?.kind, bucketHub?.storage, asked].find(isBucket);
    if (asked !== undefined && asked !== storage) return { refuse: "other_bucket_kind" };
    const bucketName = worker?.bucket ?? recorded?.bucket ?? null;
    if (storage === undefined || bucketName === null) return { refuse: "unknown_bucket" };
    // One word for the class is enough: a class too many costs nothing, and without a class that is there no deploy works.
    const ownStorage = [worker?.own, recorded?.own, hub?.moving].includes(true) || [worker?.kind, hub?.kind, recorded?.storage].includes("do");
    // While Cloudflare is silent nobody sees a rollback to a version without the bucket, so that deploy goes again.
    return { storage, bucket: "keep", bucketName, ownStorage, move: worker === null ? ownStorage : worker.kind === "do" };
  }

  if (deployed === "do" && !isBucket(asked)) return { storage: "do", bucket: "none", bucketName: null, ownStorage: true, move: false };
  if (hub !== null && isBucket(asked)) {
    const cutMove = recorded?.storage === "do" ? recorded.bucket : null;
    return { storage: asked, bucket: "make", bucketName: cutMove, ownStorage: true, move: true };
  }
  return { refuse: "unknown_store" };
}
