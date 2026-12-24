// The start key of a machine's server at AWS or Azure (power.md §8.2 to §8.5): sealed in the DO, checked every day, able
// to start and stop that one server.
import {
  DEFAULTS,
  type DeviceId,
  type PowerAction,
  type PowerError,
  type PowerPlan,
  type PowerResult,
  type StartKeyRequest,
  type StartKeyState,
  type StartKeyStatus,
} from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { now } from "../../lib/clock.ts";
import type { App } from "../app.ts";
import { int, invalid, notFound, optStr, str } from "../http.ts";
import { awsCheck, awsRun, type AwsKey } from "./aws.ts";
import { azureCheck, azureRun, type AzureKey } from "./azure.ts";
import type { Outcome } from "./cloud.ts";
import { seal, unseal } from "./seal.ts";

interface StoredKey {
  /** The request without its secret. */
  target: Omit<AwsKey, "secret"> | Omit<AzureKey, "secret">;
  /** The secret (seal.ts); absent once a check found the key unfit. */
  sealed?: string;
  state: Exclude<StartKeyState, "none">;
  addedAt: number;
  checkedAt: number;
  /** The next check. */
  nextAt: number;
  /** The last check failed; one more makes the key `failed`. */
  doubt?: true;
  /** The last failed check. */
  error?: PowerError;
  /** Of the KeyOrder that brought it (power.md §8.6). */
  orderId?: string;
}

/** The last start or stop sent for a machine; `until` is Infinity while it is on its way. */
interface Order {
  action: PowerAction;
  result: Promise<PowerResult>;
  until: number;
}

const PREFIX = "start_key:";
const warningKey = (deviceId: DeviceId) => `start_key_failed:${deviceId}`;
const LOST: PowerError = { class: "not_signed_in", message: "The router can no longer open this key. Add it again." };

/** The patterns of contracts/schema/power.json: what fits them goes into an address or a body as it is. */
export const KEY_PATTERNS = {
  AwsInstanceId: /^i-([0-9a-f]{8}|[0-9a-f]{17})$/,
  AwsStartKeyRegion: /^(af|ap|ca|eu|il|me|mx|sa|us)-[a-z]+-[0-9]{1,2}$/,
  AwsAccount: /^[0-9]{12}$/,
  AzureVmId: /^\/subscriptions\/[0-9a-f-]{36}\/resourceGroups\/[\p{L}\p{N}_.()-]{1,90}\/providers\/Microsoft\.Compute\/virtualMachines\/[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/u,
  Guid: /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/,
  awsKeyId: /^AKIA[A-Z0-9]{12,124}$/,
  awsSecret: /^[A-Za-z0-9/+=]{40}$/,
  azureSecret: /^[!-~]{16,256}$/,
};

function parseKey(b: Record<string, unknown>): StartKeyRequest {
  const p = KEY_PATTERNS;
  const field = (name: string, pattern: RegExp) => str(b, name, { pattern });
  if (field("provider", /^(aws|azure)$/) === "aws") {
    return {
      provider: "aws",
      id: field("id", p.AwsInstanceId),
      region: field("region", p.AwsStartKeyRegion),
      account: field("account", p.AwsAccount),
      keyId: field("keyId", p.awsKeyId),
      secret: field("secret", p.awsSecret),
    };
  }
  const id = field("id", p.AzureVmId);
  // Azure has no resource group of this name, and in an address it stands for another folder.
  if (/\/\.\.?\//.test(id)) throw invalid("id", "format");
  return { provider: "azure", id, tenant: field("tenant", p.Guid), keyId: field("keyId", p.Guid), secret: field("secret", p.azureSecret), endsAt: int(b, "endsAt", { min: 0 }) };
}

/** Class `ok` when the key can start and stop its server and, as far as a check can tell, do nothing else. */
const check = (k: StartKeyRequest, deviceId: DeviceId): Promise<PowerError> => (k.provider === "aws" ? awsCheck(k) : azureCheck(k, deviceId));

/** A key that is not kept: it may do too much, or its server is not there, and then nothing shows what it may do. */
const unfit = (found: PowerError): boolean => found.class === "too_many_rights" || found.class === "not_found";

/** power.md §8.4: what a check makes of a key. A provider that did not answer changes nothing. */
function settle(k: StoredKey, found: PowerError, at: number): void {
  if (found.class !== "unreachable") {
    const again = k.doubt === true || k.state === "failed";
    delete k.doubt;
    if (k.sealed !== undefined) k.checkedAt = at;
    k.error = found;
    if (found.class === "ok") {
      k.state = "ready";
      delete k.error;
    } else if (again || found.class === "too_many_rights") {
      k.state = "failed";
      if (unfit(found)) delete k.sealed;
    }
    // Until then a new key may still need its time at the provider.
    else if (at >= k.addedAt + DEFAULTS.startKeySettleMs) k.doubt = true;
  }
  k.nextAt = at + (k.state === "checking" || (k.state === "ready" && k.error !== undefined) ? DEFAULTS.startKeyRetryMs : DEFAULTS.startKeyCheckMs);
}

/** Why the key does not carry out an order for the server of `plan` (power.md §8.3); null when it does. */
function refusal(k: StoredKey, plan: PowerPlan, action: PowerAction, eraseOK: boolean): PowerError | null {
  const own: Partial<PowerPlan> = k.target;
  if ((["provider", "id", "region", "account"] as const).some((f) => own[f] !== plan[f])) {
    return { class: "not_adopted", message: "The start key belongs to another server." };
  }
  return action === "stop" && plan.localDisks !== "no" && !eraseOK ? { class: "would_erase", message: "" } : null;
}

export class StartKeys {
  /** No check begins before this: Infinity while some run, then a moment more, also when a result was not stored. */
  private notBefore = 0;
  private readonly orders = new Map<DeviceId, Order>();
  /** Counts the adds and removals of a machine's key, so that an add that is still at the provider sees the later ones. */
  private readonly changes = new Map<DeviceId, number>();

  constructor(private readonly app: App) {}

  private load(deviceId: DeviceId): StoredKey | null {
    return this.app.db.getMeta<StoredKey>(PREFIX + deviceId);
  }

  private all(): [DeviceId, StoredKey][] {
    // ";" is the character after ":".
    const rows = this.app.db.all<{ k: string; v: string }>("SELECT k, v FROM meta WHERE k >= ? AND k < 'start_key;'", PREFIX);
    return rows.map((r) => [r.k.slice(PREFIX.length), JSON.parse(r.v) as StoredKey]);
  }

  /** Stores the key; the warning follows its state, and a failing key renews it every day. */
  private save(deviceId: DeviceId, k: StoredKey, at: number): void {
    const { db, devices, warnings } = this.app;
    db.setMeta(PREFIX + deviceId, k);
    if (k.state === "ready") warnings.clear("start_key_failed", warningKey(deviceId));
    if (k.state !== "failed" || k.error === undefined) return;
    // The server itself reads warnings too: the provider's words, with the account in them, stay in `view`.
    const text = `The key that starts ${devices.get(deviceId)?.name} with every computer off does not work.`;
    warnings.raise("start_key_failed", text, { deviceId, class: k.error.class }, at, { key: warningKey(deviceId) });
  }

  private changed(deviceId: DeviceId): number {
    const n = (this.changes.get(deviceId) ?? 0) + 1;
    this.changes.set(deviceId, n);
    return n;
  }

  /** Null while the Worker has no usable secret. */
  private workerSecret(): string | null {
    const s = this.app.env.LUNAFOLD_START_KEY_SECRET;
    return s !== undefined && /^[A-Za-z0-9_-]{43}$/.test(s) ? s : null;
  }

  /** This router can keep a start key. */
  usable(): boolean {
    return this.workerSecret() !== null;
  }

  /** The whole key, or why the router has none. */
  private async open(deviceId: DeviceId, k: StoredKey): Promise<StartKeyRequest | PowerError> {
    if (k.sealed === undefined) return k.error ?? LOST;
    const workerSecret = this.workerSecret();
    const secret = workerSecret === null ? null : await unseal(workerSecret, k.sealed, { ...k.target, deviceId });
    return secret === null ? LOST : ({ ...k.target, secret } as StartKeyRequest);
  }

  /** `404 not_found` unless the id names a machine. */
  requireMachine(deviceId: DeviceId): void {
    const d = this.app.devices.get(deviceId);
    if (d === null || d.revokedAt !== null || d.kind !== "machine") notFound("no such machine");
  }

  view(deviceId: DeviceId): StartKeyStatus {
    const k = this.load(deviceId);
    if (k === null) return { state: "none" };
    const { target, state, addedAt, checkedAt, error, orderId } = k;
    const status: StartKeyStatus = { state, provider: target.provider, id: target.id, addedAt, checkedAt };
    if (target.provider === "azure") status.endsAt = target.endsAt;
    if (error !== undefined) status.error = error;
    if (orderId !== undefined) status.orderId = orderId;
    return status;
  }

  /**
   * Checks the key, then stores it sealed in the place of an older one. One that is unfit is not stored. `stillValid` says
   * whether the caller's token is.
   */
  async put(deviceId: DeviceId, body: Record<string, unknown>, at: number, stillValid: () => boolean): Promise<StartKeyStatus> {
    this.requireMachine(deviceId);
    const workerSecret = this.workerSecret();
    if (workerSecret === null) throw new FilesError("start_key_unavailable", "this router cannot keep a start key: LUNAFOLD_START_KEY_SECRET is not set");
    const key = parseKey(body);
    const orderId = optStr(body, "orderId", { pattern: /^pwr_[0-7][0-9a-hjkmnp-tv-z]{25}$/ });
    const change = this.changed(deviceId);
    const found = await check(key, deviceId);
    if (unfit(found)) throw new FilesError("start_key_refused", "the start key may do more than start and stop its server, or there is no such server", { ...found });
    const { secret, ...target } = key;
    const sealed = await seal(workerSecret, secret, { ...target, deviceId });
    // Other requests ran meanwhile, and what the owner did in them counts: the machine, the caller's token or the key gone.
    this.requireMachine(deviceId);
    if (!stillValid()) throw new FilesError("unauthorized", "this credential was revoked meanwhile", { reason: "revoked" });
    if (this.changes.get(deviceId) !== change) throw new FilesError("invalid_state", "the start key was removed or replaced meanwhile", { state: "start_key_changed" });
    const done = now();
    const k: StoredKey = { target, sealed, state: "checking", addedAt: at, checkedAt: done, nextAt: done, error: found, ...(orderId !== undefined && { orderId }) };
    settle(k, found, done);
    this.save(deviceId, k, done);
    this.app.warnings.security("start_key_added", { deviceId }, done);
    return this.view(deviceId);
  }

  /** Forgets a key here; at the provider a laptop deletes it (power.md §8.2). */
  remove(deviceId: DeviceId, at: number): void {
    this.changed(deviceId);
    if (this.load(deviceId) === null) return;
    this.app.db.deleteMeta(PREFIX + deviceId);
    this.orders.delete(deviceId);
    this.app.warnings.clear("start_key_failed", warningKey(deviceId));
    this.app.warnings.security("start_key_removed", { deviceId }, at);
  }

  /** A recovery: whoever had the router may have the keys (auth.md §6). */
  removeAll(at: number): void {
    for (const [deviceId] of this.all()) this.remove(deviceId, at);
  }

  /** The checks that are due, one key at a time. The alarm does not wait for them, so a provider may hang. */
  async tick(at: number): Promise<void> {
    const due = at < this.notBefore ? [] : this.all().filter(([, k]) => at >= k.nextAt);
    if (due.length === 0) return;
    this.notBefore = Infinity;
    try {
      for (const [deviceId, k] of due) {
        const key = await this.open(deviceId, k);
        const found = "class" in key ? key : await check(key, deviceId);
        const current = this.load(deviceId);
        // Replaced or removed meanwhile: the answer is about a key that is gone.
        if (current === null || current.sealed !== k.sealed) continue;
        const done = now();
        settle(current, found, done);
        this.save(deviceId, current, done);
      }
    } finally {
      this.notBefore = now() + DEFAULTS.startKeyRetryMs;
      this.app.changed();
    }
  }

  nextDeadline(): number | null {
    const next = Math.max(Math.min(...this.all().map(([, k]) => k.nextAt)), this.notBefore);
    return Number.isFinite(next) ? next : null;
  }

  /**
   * Starts, stops or reads the server of `plan`, the plan that its machine reports now: the key may be for a server that it
   * was on before. `eraseOK` is the owner's yes to a stop that erases local disks. One order at a time, and the same order
   * within startKeyRetryMs after the provider took it gets that answer again: two taps, or two ways at once, start a server
   * once.
   */
  run(plan: PowerPlan, action: PowerAction, at: number, eraseOK = false): Promise<PowerResult> {
    const deviceId = plan.machineId;
    const k = this.load(deviceId);
    const refused = k === null ? null : refusal(k, plan, action, eraseOK);
    if (refused !== null) return Promise.resolve({ machineId: deviceId, action, ...refused, state: "unknown", at });
    if (action === "read") return this.send(deviceId, action);
    const last = this.orders.get(deviceId);
    if (last !== undefined && at < last.until) {
      if (last.action === action) return last.result;
      if (last.until === Infinity) return Promise.resolve({ machineId: deviceId, action, class: "busy", state: "unknown", message: "The last order for this server is still on its way.", at });
    }
    const order: Order = { action, until: Infinity, result: this.send(deviceId, action) };
    this.orders.set(deviceId, order);
    const taken = (r: PowerResult) => (r.class === "ok" || r.class === "already" ? r.at + DEFAULTS.startKeyRetryMs : 0);
    order.result.then(
      (r) => (order.until = taken(r)),
      () => (order.until = 0),
    );
    return order.result;
  }

  /** The provider refused `k`: its next check is now, and not tomorrow (power.md §8.4). */
  private refused(deviceId: DeviceId, k: StoredKey | null): void {
    const current = this.load(deviceId);
    if (current?.state !== "ready" || current.doubt === true || current.sealed !== k?.sealed) return;
    this.app.db.setMeta(PREFIX + deviceId, { ...current, nextAt: Math.min(current.nextAt, now()) });
  }

  private async send(deviceId: DeviceId, action: PowerAction): Promise<PowerResult> {
    const k = this.load(deviceId);
    const key: StartKeyRequest | PowerError = k === null ? { class: "no_way", message: "This server has no start key." } : await this.open(deviceId, k);
    let out: Outcome;
    if ("class" in key) out = { ...key, state: "unknown" };
    else out = key.provider === "aws" ? await awsRun(key, action) : await azureRun(key, deviceId, action);
    if (out.class === "not_signed_in" || out.class === "not_allowed") this.refused(deviceId, k);
    return { machineId: deviceId, action, class: out.class, state: out.state, message: out.message, at: now() };
  }
}
