// Signed changes (state.md §18, trust.md §2.3): what the hub asks of one, and what it looks at itself. The hub keeps and
// gives out each signature as it came. It proves nothing to a machine: every machine checks for itself.
import { createPublicKey, verify } from "node:crypto";
import { changeBytes, DEFAULTS, SIGNED_FORMAT, type Change, type ChangeSigned, type Entry, type MachineList, type SignAgainChange, type SignedGone } from "../../../../contracts/ts/src/index.ts";
import { FilesError, type FilesPrincipal } from "../../../../contracts/ts/src/files-service.ts";
import { fromBase64url } from "../../lib/crypto.ts";
import { isRecord } from "../../lib/json.ts";

/** state.md §18.8: the entry, or the delete, that is there gets another signature and stays as it is. */
export type SignChange = SignAgainChange;
export type { SignedGone };

const DEVICE = /^dev_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const CHAIN = /^[0-9a-f]{16}$/;
const SIG = /^[A-Za-z0-9_-]{86}$/;
/**
 * A file of git's objects, those of a submodule too: its name says its content, so nobody keeps a stamp or a delete of one.
 * The program has the same rule (`isObject` in app/internal/sync).
 */
const OBJECT = /(^|\/)\.git\/((worktrees\/[^/]+\/)?modules\/.+\/)?objects\/([0-9a-f]{2}\/([0-9a-f]{38}|[0-9a-f]{62})|pack\/(?!multi-pack-index)\.?[^/.]*-([0-9a-f]{40}|[0-9a-f]{64})\.[^/]+)$/;
export const gitObject = (path: string): boolean => OBJECT.test(path);

const whole = (v: unknown): v is number => Number.isSafeInteger(v) && (v as number) >= 0;

/** `signed` of a change as it came. Another format or key number is for a newer hub. */
export function parseSigned(v: unknown, bad: (reason: string) => FilesError): ChangeSigned {
  if (!isRecord(v) || !whole(v["format"]) || !whole(v["key"])) throw bad("shape");
  if (v["format"] !== SIGNED_FORMAT || v["key"] !== 0) throw new FilesError("not_supported", "this hub does not know the format of the signature", { capability: "signed" });
  const { by, list, chain, before, stamp, sig } = v;
  if (typeof by !== "string" || !DEVICE.test(by) || !whole(list) || typeof chain !== "string" || !CHAIN.test(chain) || !whole(before) || !whole(stamp) || typeof sig !== "string" || !SIG.test(sig)) throw bad("shape");
  return { format: SIGNED_FORMAT, key: 0, by, list, chain, before, stamp, sig };
}

const forbidden = (message: string, reason: "unsigned" | "writer" | "rights") => new FilesError("forbidden", message, { reason });
export const unsigned = () => forbidden("only a machine of the list changes files, with its signature", "unsigned");

/** Whether a server of the list has the files (trust.md §3.1); a computer always has. */
const hasFiles = (m: MachineList["machines"][number]): boolean => m.kind === "computer" || m.files === "all";

/**
 * THE ONE SWITCH for changes without a signature. Only the hub of the end to end tests calls it (e2e/src/router.ts): no
 * setting and no variable does, so a hub that somebody sets up never takes one. What belongs to an agent sleeps in this
 * version (contracts/launch.md) and signs nothing: `agents` is for a test that wakes that alone, and the files of the
 * workspace are signed there as ever.
 */
export const takeUnsigned = (where: "everywhere" | "agents" = "everywhere"): void => void (unsignedIn = where);
let unsignedIn: "nowhere" | "agents" | "everywhere" = "nowhere";

/** state.md §18.2, steps 1 and 2. Without a list nobody can sign yet, and the hub does as it did before there was one. */
export function checkSigned(list: MachineList | null, p: FilesPrincipal, changes: readonly (Change | SignAgainChange)[], ofAgent: boolean): void {
  if (list === null) {
    if (changes.some((c) => c.op === "sign")) throw forbidden("there is no list of machines yet", "rights");
    return;
  }
  if (p.kind !== "device") throw unsigned();
  const signs = changes.map((c) => (c.op === "move" || c.op === "copy" ? undefined : c.signed));
  if (signs.some((s) => s !== undefined && s.by !== p.id)) throw forbidden("the signature names another machine", "writer");
  const me = list.machines.find((m) => m.id === p.id);
  if (me === undefined || !hasFiles(me)) throw forbidden("this machine may not change files", "rights");
  if (me.kind === "server" && changes.some((c) => c.op === "sign" || (c.op === "put" && c.neverSyncOverride === true))) throw forbidden("only a computer does this", "rights");
  if ((unsignedIn === "everywhere" || (unsignedIn === "agents" && ofAgent)) && signs.every((s) => s === undefined)) return;
  if (signs.includes(undefined) || changes.some((c) => c.op === "delete" && c.recursive === true)) {
    throw new FilesError("invalid_request", "each change names one path and is signed", { field: "changes", reason: "unsigned" });
  }
  // A server gives no number that nobody gets above.
  const most = me.kind === "server" ? 2 * DEFAULTS.stampClockMaxMs : Infinity;
  if (signs.some((s) => s!.stamp <= s!.before || s!.stamp > most)) throw new FilesError("invalid_request", "a stamp is above the one before it, and not too high", { field: "signed", reason: "stamp" });
}

/** files-api.md §8.10: a server gets files only when the list gives it them. A computer that no list names yet may read. */
export function checkReads(list: MachineList | null, p: (FilesPrincipal & { deviceKind?: string }) | null): void {
  if (list === null || p?.kind !== "device") return;
  const me = list.machines.find((m) => m.id === p.id);
  if (me === undefined ? p.deviceKind === "machine" : !hasFiles(me)) throw forbidden("this server does not have the files", "rights");
}

/**
 * Whether what is there checks out: a machine of the newest list signed it, and may write there. What no machine would
 * use locks no path (state.md §18.2). `e` null: a delete.
 */
export function checksOut(list: MachineList | null, workspace: string, namespace: string, path: string, e: Entry | null, s: ChangeSigned): boolean {
  const by = list?.machines.find((m) => m.id === s.by);
  if (by === undefined || !hasFiles(by) || (by.kind === "server" && e?.neverSyncOverride === true)) return false;
  try {
    const bytes = changeBytes(workspace, s, {
      namespace,
      path,
      kind: e?.kind ?? "gone",
      before: s.before,
      stamp: s.stamp,
      content: e?.contentId ?? "",
      exec: e?.exec ?? false,
      mtimeMs: e?.mtimeMs ?? 0,
      bytesFrom: e?.bytesFrom ?? "",
      override: e?.neverSyncOverride === true,
      result: e?.result === true,
      cut: e?.cut === true,
      wal: e?.wal === true,
    });
    return verify(null, bytes, createPublicKey({ key: { kty: "OKP", crv: "Ed25519", x: by.day }, format: "jwk" }), fromBase64url(s.sig));
  } catch {
    return false; // no key, or a number that nobody can sign
  }
}
