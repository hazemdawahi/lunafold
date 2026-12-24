import { describe, expect, it } from "vitest";
import { chooseStorage, type StorageChoice, type StorageFacts } from "../../src/lib/storage-choice.ts";
import type { StorageKind } from "../../src/contract.ts";
import { storageParts } from "../../src/lib/storage-config.ts";

type Worker = StorageFacts["worker"];
type Hub = StorageFacts["hub"];
type Recorded = StorageFacts["recorded"];
type Answer = Exclude<StorageChoice, { refuse: unknown }>;

const isBucket = (kind: StorageKind | undefined) => kind === "r2" || kind === "s3";
const answer = (storage: StorageKind, bucket: Answer["bucket"], bucketName: string | null, ownStorage: boolean, move = false): Answer => ({
  storage,
  bucket,
  bucketName,
  ownStorage,
  move,
});
const OWN = answer("do", "none", null, true);

describe("where a hub keeps its files", () => {
  const first: Recorded = { storage: "r2", bucket: "R", own: false };
  const begun: Recorded = { storage: "do", bucket: "R", own: true };
  const moved: Recorded = { storage: "r2", bucket: "R", own: true };

  it.each<[string, Partial<StorageFacts>, StorageChoice]>([
    ["R2 is off", { r2: "off" }, OWN],
    ["R2 does not answer", { r2: "unknown" }, OWN],
    ["R2 is on", { r2: "on" }, answer("r2", "make", null, false)],
    ["R2 is off, and --storage r2", { r2: "off", asked: "r2" }, answer("r2", "make", null, false)],
    ["the run before stopped with its bucket made", { r2: "on", recorded: first }, answer("r2", "make", "R", false)],
    ["an older setup wrote r2 down before it asked", { r2: "off", recorded: { ...first, bucket: null } }, OWN],
  ])("a new hub: %s", (_name, facts, choice) => {
    expect(chooseStorage({ exists: false, worker: null, hub: null, recorded: null, r2: "on", ...facts })).toEqual(choice);
  });

  const onR2: Worker = { kind: "r2", bucket: "X", own: false };
  const onDo: Worker = { kind: "do", bucket: null, own: true };
  const inOwn: Hub = { kind: "do", moving: false };
  const moving: Hub = { kind: "do", moving: true };
  it.each<[string, Partial<StorageFacts>, StorageChoice]>([
    ["its record is lost, and R2 does not answer", { worker: onR2, r2: "unknown" }, answer("r2", "keep", "X", false)],
    ["another computer made it after a first run here stopped", { worker: onR2, recorded: first }, answer("r2", "keep", "X", false)],
    ["--storage do over a bucket", { worker: onR2, asked: "do" }, { refuse: "no_way_back" }],
    ["--storage s3 over r2", { worker: onR2, asked: "s3" }, { refuse: "other_bucket_kind" }],
    ["nobody knows it", { asked: "r2" }, { refuse: "unknown_store" }],
    ["only an old record knows it, and it says do", { recorded: { ...begun, bucket: null } }, { refuse: "unknown_store" }],
    ["R2 was turned on since", { worker: onDo, r2: "on" }, OWN],
    ["--storage r2", { worker: onDo, hub: inOwn, asked: "r2" }, answer("r2", "make", null, true, true)],
    ["the same, and the hub is silent: it can be a rollback", { worker: onDo, asked: "r2" }, { refuse: "unknown_store" }],
    ["that run stopped before its deploy", { worker: onDo, hub: inOwn, asked: "r2", recorded: begun }, answer("r2", "make", "R", true, true)],
    ["the same, but a plain init", { worker: onDo, recorded: begun }, OWN],
    ["it stopped after its deploy", { worker: { ...onR2, bucket: "R", own: true }, recorded: begun }, answer("r2", "keep", "R", true)],
    ["it moves, and Cloudflare says do", { worker: onDo, hub: moving, recorded: moved }, answer("r2", "keep", "R", true, true)],
    ["the same, stopped after its deploy", { worker: onDo, hub: moving, recorded: begun, asked: "r2" }, answer("r2", "keep", "R", true, true)],
    ["it moved, then a rollback in the dashboard", { worker: onDo, recorded: moved }, answer("r2", "keep", "R", true, true)],
    ["its deploy is done, the hub does not know yet, and Cloudflare is silent", { hub: inOwn, recorded: moved }, answer("r2", "keep", "R", true, true)],
    ["the same, --storage r2 again", { hub: inOwn, recorded: moved, asked: "r2" }, answer("r2", "keep", "R", true, true)],
    ["deleted, then made again without a bucket", { worker: onDo, hub: inOwn, recorded: moved }, OWN],
    ["the same, --storage r2: not the old bucket", { worker: onDo, hub: inOwn, recorded: moved, asked: "r2" }, answer("r2", "make", null, true, true)],
  ])("a hub that is there: %s", (_name, facts, choice) => {
    expect(chooseStorage({ exists: true, worker: null, hub: null, recorded: null, r2: "on", ...facts })).toEqual(choice);
  });
});

// -- every combination of the facts -----------------------------------------------------------------------------------

const KINDS: StorageKind[] = ["do", "r2", "s3"];
const NO_YES = [false, true];
const WORKERS: Worker[] = [
  null,
  ...KINDS.flatMap((kind) => [null, "X"].flatMap((bucket) => NO_YES.map((own) => ({ kind, bucket, own })))),
];
const HUBS: Hub[] = [null, ...KINDS.flatMap((kind) => NO_YES.map((moving) => ({ kind, moving })))];
const RECORDS: Recorded[] = [
  null,
  ...KINDS.flatMap((storage) => [null, "R"].flatMap((bucket) => NO_YES.map((own) => ({ storage, bucket, own })))),
];

const ALL: StorageFacts[] = [undefined, ...KINDS].flatMap((asked) =>
  NO_YES.flatMap((exists) =>
    WORKERS.flatMap((worker) =>
      HUBS.flatMap((hub) =>
        RECORDS.flatMap((recorded) => (["on", "off", "unknown"] as const).map((r2) => ({ asked, exists, worker, hub, recorded, r2 }))),
      ),
    ),
  ),
);

const isThere = (f: StorageFacts) => f.exists || f.worker !== null || f.hub !== null;

/**
 * The rules once more, as a table: where the files of a hub are that is there. A row is what Cloudflare says, then what
 * the hub says; a column is this computer's record: nothing (also r2 or s3 without a name), do, do with a bucket's name
 * (a move was begun), a bucket, a bucket of a hub that had its own storage.
 *
 *   own  in the hub's own storage, it says so    X  in the bucket that Cloudflare names
 *   ?    in a bucket, and nobody says which      R  in the bucket that the record names
 *   -    nobody knows                            do the deploy has no bucket, and the hub does not say where they are
 */
const WHERE: Record<string, string> = {
  //                    nothing  do   do,R  R    R,own
  "silent, silent":       "-    -    -     R    R",
  "silent, own":          "own  own  own   own  R",
  "silent, moving":       "?    ?    R     R    R",
  "silent, bucket":       "?    ?    R     R    R",
  "do, silent":           "do   do   do    do   R",
  "do, own":              "own  own  own   own  own",
  "do, moving":           "?    ?    R     R    R",
  "do, bucket":           "?    ?    R     R    R",
  "do and X, silent":     "do   do   do    do   X",
  "do and X, own":        "own  own  own   own  own",
  "do and X, moving":     "X    X    X     X    X",
  "do and X, bucket":     "X    X    X     X    X",
  "no name, silent":      "?    ?    R     R    R",
  "no name, own":         "?    ?    R     R    R",
  "no name, moving":      "?    ?    R     R    R",
  "no name, bucket":      "?    ?    R     R    R",
  "X, silent":            "X    X    X     X    X",
  "X, own":               "X    X    X     X    X",
  "X, moving":            "X    X    X     X    X",
  "X, bucket":            "X    X    X     X    X",
};

function where({ worker, hub, recorded }: StorageFacts): string {
  let cloudflare = "silent";
  if (worker?.kind === "do") cloudflare = worker.bucket === null ? "do" : "do and X";
  else if (worker !== null) cloudflare = worker.bucket ?? "no name";
  const itself = hub === null ? "silent" : isBucket(hub.kind) ? "bucket" : hub.moving ? "moving" : "own";
  let column = 0;
  if (recorded?.storage === "do") column = recorded.bucket === null ? 1 : 2;
  else if (recorded !== null && recorded.bucket !== null) column = recorded.own ? 4 : 3;
  return WHERE[`${cloudflare}, ${itself}`]?.split(/ +/)[column] ?? "not in the table";
}

/** The rule that a combination falls under, and its answer. */
function byTable(f: StorageFacts): [string, StorageChoice] {
  const { asked, worker, hub, recorded, r2 } = f;
  if (!isThere(f)) {
    const storage = asked ?? { on: "r2" as const, off: "do" as const, unknown: "do" as const }[r2];
    if (storage === "do") return ["1 new, own storage", OWN];
    return ["1 new, a bucket", answer(storage, "make", recorded === null ? null : recorded.bucket, false)];
  }
  const place = where(f);
  if (place === "-") return ["4 nobody knows", { refuse: "unknown_store" }];
  if (place === "own" || place === "do") {
    if (asked === undefined || asked === "do") return ["3 own storage stays", OWN];
    if (place === "do") return ["3 the hub has to say it", { refuse: "unknown_store" }];
    return ["3 the storage is added", answer(asked, "make", recorded?.storage === "do" ? recorded.bucket : null, true, true)];
  }
  if (asked === "do") return ["2 no way back", { refuse: "no_way_back" }];
  const named = [hub?.kind, worker?.kind, recorded?.bucket === null ? undefined : recorded?.storage].filter(isBucket);
  const storage = named[0] ?? asked;
  if (asked !== undefined && asked !== storage) return ["2 the other kind of bucket", { refuse: "other_bucket_kind" }];
  if (storage === undefined || place === "?") return ["2 which bucket?", { refuse: "unknown_bucket" }];
  const had = worker?.own || worker?.kind === "do" || hub?.kind === "do" || hub?.moving || recorded?.own || recorded?.storage === "do";
  const move = worker === null ? had === true : worker.kind === "do"; // a silent Cloudflare hides a rollback
  return [move ? "2 the move again" : "2 the bucket stays", answer(storage, "keep", place, had === true, move)];
}

/** `check` finds nothing wrong with the answer to any combination; it shows the first few that fail. */
function holds(check: (f: StorageFacts, choice: StorageChoice) => string | null | undefined | false): void {
  const bad: string[] = [];
  for (const f of ALL) {
    const why = check(f, chooseStorage(f));
    if (why) bad.push(`${why}: ${JSON.stringify(f)} -> ${JSON.stringify(chooseStorage(f))}`);
  }
  expect(bad.slice(0, 5)).toEqual([]);
}

describe("every combination of the facts", () => {
  it("gets the answer of the table", () => {
    const count: Record<string, number> = {};
    holds((f, choice) => {
      const [rule, expected] = byTable(f);
      count[rule] = (count[rule] ?? 0) + 1;
      return JSON.stringify(choice) !== JSON.stringify(expected) && `rule ${rule} says ${JSON.stringify(expected)}`;
    });
    expect(ALL.length).toBe(4 * 2 * 13 * 7 * 13 * 3);
    expect(count).toEqual({
      "1 new, own storage": 65,
      "1 new, a bucket": 91,
      "2 no way back": 6390,
      "2 the other kind of bucket": 6120,
      "2 which bucket?": 3882,
      "2 the bucket stays": 6444,
      "2 the move again": 2724,
      "3 own storage stays": 1284,
      "3 the hub has to say it": 528,
      "3 the storage is added": 756,
      "4 nobody knows": 108,
    });
  });

  it("keeps what a hub has, and never puts the own storage over a bucket", () => {
    holds((f, choice) => {
      if ("refuse" in choice) return isThere(f) ? null : "a new hub is refused";
      const { worker, hub, recorded, asked, r2 } = f;
      const moved = (hub === null || worker === null) && recorded?.own && recorded.bucket !== null && isBucket(recorded.storage);
      const inBucket = isBucket(worker?.kind) || isBucket(hub?.kind) || hub?.moving || moved;
      if (isThere(f) && inBucket && (choice.storage === "do" || choice.bucket !== "keep")) return "the files are in a bucket";
      const had = worker?.own || worker?.kind === "do" || hub?.kind === "do" || hub?.moving || recorded?.own || recorded?.storage === "do";
      if (isThere(f) && had && !choice.ownStorage) return "the class is lost";
      if (isThere(f) && choice.bucket === "make" && !choice.move) return "a new bucket without a move";
      if (choice.move && !inBucket && asked === undefined) return "a move that nobody asked for";
      if (choice.move && choice.bucket === "make" && hub?.kind !== "do") return "a move, and the hub does not say where the files are";
      if (isThere(f) && worker === null && hub === null && choice.storage === "do") return "an old record alone says do";
      if (choice.bucket === "keep" && choice.bucketName === null) return "a bucket without a name";
      if (!isThere(f) && asked === undefined && choice.storage !== (r2 === "on" ? "r2" : "do")) return "R2 without its yes";
      storageParts({ ...choice, accountId: "a", bucketName: choice.bucketName ?? "drawn" }); // throws when it does not take it
      return null;
    });
  });
});

// -- a run that was cut, and the next one -----------------------------------------------------------------------------

/** What the next run has to answer when `same` is what the hub has by now. */
function nextAnswer(f: StorageFacts, same: Answer): StorageChoice {
  const { asked, worker, hub, recorded } = f;
  const begun = isThere(f) && recorded?.storage === "do" && recorded.bucket !== null;
  // Nobody tells whether a move that was begun ever got to Cloudflare, here or from another computer.
  if (isThere(f) && recorded?.storage === "do" && worker === null && hub === null) return { refuse: "unknown_store" };
  // The hub moves, and only the command that began it says whether to r2 or to s3.
  if (begun && hub?.kind === "do" && hub.moving && !isBucket(worker?.kind) && asked === undefined) return { refuse: "unknown_bucket" };
  return same;
}

describe("a run that was cut", () => {
  it("is taken up by the next one, with the same storage and the same bucket", () => {
    holds((f, choice) => {
      if ("refuse" in choice) return null;
      const { storage, ownStorage, move } = choice;
      const bucketName = choice.bucketName ?? (storage === "do" ? null : "drawn");
      // What setup records before the deploy, and once it worked (StorageFacts.recorded).
      const after: Recorded = { storage, bucket: bucketName, own: ownStorage };
      const before: Recorded =
        storage === "do"
          ? { ...after, bucket: f.recorded?.storage === "do" ? f.recorded.bucket : null }
          : { ...after, storage: choice.bucket === "make" && move ? "do" : storage };

      const runs: [string, StorageFacts, Answer][] = [["before its deploy", { ...f, recorded: before }, { ...choice, bucketName }]];
      const kept = answer(storage, storage === "do" ? "none" : "keep", bucketName, ownStorage);
      const deployed: Worker = { kind: storage, bucket: bucketName, own: ownStorage };
      const back: Worker = { kind: "do", bucket: null, own: true };
      const hubs: Hub[] = [null, { kind: storage, moving: false }];
      if (move) hubs.push({ kind: storage, moving: true }, { kind: "do", moving: true });
      for (const recorded of [before, after]) {
        for (const asked of [f.asked, undefined]) {
          for (const hub of hubs) {
            const next = { ...f, exists: true, asked, hub, recorded };
            runs.push(["after its deploy", { ...next, worker: deployed }, kept]);
            // Nobody says whether that deploy is still the one that runs.
            const again = storage !== "do" && ownStorage;
            runs.push(["after its deploy, Cloudflare silent", { ...next, worker: null }, { ...kept, move: again }]);
            // Somebody takes the Worker back to its version from before the bucket.
            if (move && hub !== null) runs.push(["after its deploy, then a rollback", { ...next, worker: back }, { ...kept, move: true }]);
          }
        }
      }
      for (const [when, next, same] of runs) {
        const got = JSON.stringify(chooseStorage(next));
        const expected = JSON.stringify(nextAnswer(next, same));
        if (got !== expected) return `cut ${when}, ${JSON.stringify(next)} gets ${got} and not ${expected}`;
      }
      return null;
    });
  });
});
