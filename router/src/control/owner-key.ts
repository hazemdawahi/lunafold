// The owner's keys (values.md §11; D-895, D-896): one for each passkey, whose private half only that passkey's `prf` opens,
// in the page. The hub keeps the public half with the statement that names it, and the private half wrapped. While `max`
// is 0 no key is made, named or asked for.
import { DEFAULTS, type OwnerYes } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { SEAL_KEY, type OwnerCopiesResponse, type OwnerCopy, type OwnerKey, type OwnerKeyAsk, type OpenedCopy, type ValuesFileRef } from "../../../contracts/ts/src/values.ts";
import { base64url, randomBytes } from "../lib/crypto.ts";
import { isRecord } from "../lib/json.ts";
import type { App } from "./app.ts";
import type { Db } from "./db.ts";
import type { StoredDevice } from "./devices.ts";
import { bodyOf, int, invalid, notFound, reply, route, str, type Req, type Route } from "./http.ts";
import { currentSession } from "./routes-auth.ts";
import { beforeTheList, SEALED, tellValuesChanged } from "./values.ts";

const WRAPPED = /^[A-Za-z0-9_-]{100,400}$/;

interface StoredOwnerKey extends OwnerKey {
  wrapped: string;
}

export class OwnerKeys {
  /** The switch (values.md §11.1). Nothing else reads the number; a test sets another one. */
  max: number = DEFAULTS.ownerKeysMax;

  constructor(private readonly db: Db) {}

  /** Of the oldest passkey first: an id starts with its time. */
  private all(): StoredOwnerKey[] {
    return this.max === 0 ? [] : this.db.all<{ data: string }>("SELECT data FROM value_owner_key ORDER BY passkey").map((r) => JSON.parse(r.data) as StoredOwnerKey);
  }

  of(passkeyId: string): StoredOwnerKey | null {
    return this.all().find((k) => k.passkeyId === passkeyId) ?? null;
  }

  /** The key that a step-up opens. */
  first(): StoredOwnerKey | null {
    return this.all()[0] ?? null;
  }

  /** `ValuesView.ownerKeys`. */
  list(): OwnerKey[] {
    return this.all().map(({ wrapped: _wrapped, ...k }) => k);
  }

  /** Whether this passkey can get a key now. */
  room(passkeyId: string): boolean {
    return this.of(passkeyId) === null && this.all().length < this.max;
  }

  /** The public key that a page offers with its request; one is ignored while the switch is off. */
  offered(b: Record<string, unknown>): string | undefined {
    return this.max === 0 || b["ownerKey"] === undefined ? undefined : str(b, "ownerKey", { pattern: SEAL_KEY });
  }

  /** The private half that comes with an assertion, wrapped. */
  wrapped(b: Record<string, unknown>): string | undefined {
    if (this.max === 0 || b["ownerKey"] === undefined) return undefined;
    if (!isRecord(b["ownerKey"])) throw invalid("ownerKey", "type");
    return str(b["ownerKey"], "wrapped", { pattern: WRAPPED });
  }

  /** values.md §11.2, §11.4: what the page does about the key of the passkey that it asks. `opens`: this Face ID can open it. */
  ask(passkeyId: string, offered: string | undefined, opens: boolean): OwnerKeyAsk | undefined {
    const k = this.of(passkeyId);
    if (k !== null) return opens ? { do: "open", mix: k.mix, sealKey: k.sealKey, wrapped: k.wrapped } : undefined;
    if (!this.room(passkeyId)) return undefined;
    return offered === undefined ? { do: "offer" } : { do: "keep", mix: base64url(randomBytes(32)) };
  }

  /** Keeps the key that the passkey signed; false when it has one by now, or there is no room. */
  keep(k: Omit<OwnerKey, keyof OwnerYes> & { wrapped: string }, signed: OwnerYes): boolean {
    if (!this.room(k.passkeyId)) return false;
    this.db.run("INSERT INTO value_owner_key (passkey, data) VALUES (?, ?)", k.passkeyId, JSON.stringify({ ...k, ...signed } satisfies StoredOwnerKey));
    return true;
  }

  /** The key of this passkey, or every key (null), with its copies (values.md §11.5), also while the switch is off. */
  drop(passkeyId: string | null): void {
    this.db.run("DELETE FROM value_copy WHERE device IN (SELECT passkey FROM value_owner_key WHERE passkey = coalesce(?, passkey))", passkeyId);
    this.db.run("DELETE FROM value_owner_key WHERE passkey = coalesce(?, passkey)", passkeyId);
  }

  /** The owner's copies of what this computer lacks; none while it may not take them. */
  copies(k: StoredOwnerKey, d: StoredDevice): OwnerCopy[] {
    return this.db.all<{ spaceId: string; root: string; name: string; version: number; sealed: string; replaces: number }>(
      `SELECT o.space AS spaceId, o.root, o.name, o.version, o.sealed, coalesce(c.version, 0) AS replaces
       FROM value_copy o JOIN value_file f ON f.space = o.space AND f.root = o.root AND f.name = o.name
       LEFT JOIN value_copy c ON c.device = ?1 AND c.space = o.space AND c.root = o.root AND c.name = o.name
       WHERE o.device = ?2 AND o.seal_key = ?3 AND f.names <> '[]' AND (f.writer <> ?1 OR f.at < ?4) AND c.seal_key IS NOT ?5
         AND NOT EXISTS (SELECT 1 FROM value_on n WHERE n.space = o.space AND n.root = o.root AND n.name = o.name AND n.device = ?1 AND n.ended = 0)
       ORDER BY o.space, o.root, o.name LIMIT ?6`,
      ...[d.deviceId, k.passkeyId, k.sealKey, d.valuesSince ?? 0, d.sealKey!, DEFAULTS.valueCopiesPerRequestMax],
    ).map((c) => ({ ...c, next: c.replaces + 1 }));
  }
}

// -- routes (values.md §11.4) ---------------------------------------------------------------------

/** The key that this web session opened with its last touch, and the computer that the copies are for. */
function opened(req: Req, computer: string, passkeyId: string): { k: StoredOwnerKey; d: StoredDevice } {
  const { app, at } = req;
  const last = currentSession(req).session.opened;
  if (last?.passkeyId !== passkeyId || at - last.at > DEFAULTS.stepUpMaxAgeMs) {
    throw new FilesError("step_up_required", "this action needs a fresh touch of the passkey that opens this key");
  }
  const k = app.ownerKeys.of(passkeyId) ?? notFound("no such owner's key");
  const d = app.computers.find(computer) ?? notFound("no such computer");
  if (d.sealKey === undefined) throw new FilesError("invalid_state", "the computer has no seal key", { state: "no_seal_key" });
  return { k, d };
}

function ownerCopies(req: Req) {
  const { app, at } = req;
  const { deviceId = "", passkeyId = "" } = req.query;
  const { k, d } = opened(req, deviceId, passkeyId);
  return reply(200, { sealKey: d.sealKey!, files: app.computers.takes(d, at) ? app.ownerKeys.copies(k, d) : [] } satisfies OwnerCopiesResponse);
}

/** What the page opened and sealed again for the computer. The hub sees neither. */
function putOwnerCopies(req: Req) {
  const { app, at } = req;
  const b = bodyOf(req);
  const sealKey = str(b, "sealKey");
  const list = b["copies"];
  if (!Array.isArray(list) || list.length < 1 || list.length > DEFAULTS.valueCopiesPerRequestMax) throw invalid("copies", "count");
  const copies = list.map((c: unknown): OpenedCopy => {
    if (!isRecord(c)) throw invalid("copies", "type");
    const f: ValuesFileRef = { spaceId: str(c, "spaceId"), root: str(c, "root", { min: 0 }), name: str(c, "name") };
    return { ...f, from: int(c, "from", { min: 1 }), version: int(c, "version", { min: 1 }), replaces: int(c, "replaces", { min: 0 }), sealed: str(c, "sealed", { pattern: SEALED }) };
  });
  const { k, d } = opened(req, str(b, "deviceId"), str(b, "passkeyId"));
  const key = app.computers.takes(d, at) ? d.sealKey : undefined;
  const { results, fresh } = app.run(() => app.values.putOpened(copies, d.deviceId, sealKey, key, k, at));
  if (fresh) tellValuesChanged(app, (o) => o.deviceId === d.deviceId);
  return reply(200, { copies: results });
}

export function ownerKeyRoutes(): Route[] {
  return [
    route("GET", "/v1/values/owner/copies", ["web"], beforeTheList(ownerCopies)),
    route("POST", "/v1/values/owner/copies", ["web"], beforeTheList(putOwnerCopies)),
  ];
}
