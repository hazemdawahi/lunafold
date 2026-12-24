// What a server and a laptop say of its power, field by field by the patterns of contracts/schema/power.json (stream.md
// §7.6). A wrong field drops the whole of it and nothing is cut: half an id is the id of another server. A field that
// this router does not know is left out.
import {
  DEFAULTS,
  OFF_STATES,
  POWER_CLASSES,
  type HostCard,
  type KeyOrderResult,
  type OffState,
  type PowerAdopted,
  type PowerLeft,
  type PowerOrderResult,
  type PowerPlan,
  type PowerProgram,
  type PowerReport,
  type PowerResult,
} from "../../../../contracts/ts/src/index.ts";
import { isRecord } from "../../lib/json.ts";
import { KEY_PATTERNS } from "../startkey/startkeys.ts";

/** The value to keep, or undefined for a wrong one. */
type Take = (v: unknown) => unknown;

const match = (re: RegExp): Take => (v) => (typeof v === "string" && re.test(v) ? v : undefined);
const among = (...known: readonly unknown[]): Take => (v) => (known.includes(v) ? v : undefined);
const yes = among(true);
const whole: Take = (v) => (Number.isSafeInteger(v) && (v as number) >= 0 ? v : undefined);

/** `must` and `may` name the fields that count; null when one is wrong or missing. */
function fields<T>(v: unknown, must: Record<string, Take>, may: Record<string, Take> = {}): T | null {
  if (!isRecord(v)) return null;
  const out: Record<string, unknown> = {};
  for (const [name, take] of Object.entries({ ...must, ...may })) {
    if (v[name] === undefined && !(name in must)) continue;
    const kept = take(v[name]);
    if (kept === undefined || kept === null) return null;
    out[name] = kept;
  }
  return out as T;
}

const list = (take: Take, min: number, max: number): Take => (v) => {
  if (!Array.isArray(v) || v.length < min || v.length > max) return undefined;
  const kept = v.map(take);
  return kept.some((x) => x === undefined || x === null) ? undefined : kept;
};

const SHA256 = match(/^[0-9a-f]{64}$/);
const DEVICE_ID = match(/^dev_[0-7][0-9a-hjkmnp-tv-z]{25}$/);
export const ORDER_ID = /^pwr_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const MAC = match(/^([0-9a-f]{2}:){5}[0-9a-f]{2}$/);
const DISKS = among("yes", "no", "unknown");
const SIZE = match(/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/);
const NUMBER_ID = match(/^[0-9]{1,19}$/);

const card: Take = (v) =>
  fields<HostCard>(
    v,
    {
      name: match(/^[A-Za-z0-9][A-Za-z0-9._-]{0,14}$/),
      mac: MAC,
      ip: match(/^([0-9]{1,3}\.){3}[0-9]{1,3}\/[0-9]{1,2}$/),
      wired: among(true, false),
      wake: among("on", "off", "no", "unknown"),
    },
    { gatewayMac: MAC },
  );

/** What names a server at each provider. */
const PLANS: Record<PowerPlan["provider"], Record<string, Take>> = {
  aws: { id: match(KEY_PATTERNS.AwsInstanceId), region: match(/^[a-z]{2,4}(-[a-z]+){1,3}-[0-9]{1,2}$/), account: match(KEY_PATTERNS.AwsAccount) },
  gcp: {
    id: match(/^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$/),
    zone: match(/^[a-z]+-[a-z]+[0-9]+-[a-z0-9]+$/),
    project: match(/^([a-z0-9][a-z0-9.-]{0,99}:)?[a-z][-a-z0-9]{4,28}[a-z0-9]$/),
  },
  azure: { id: match(KEY_PATTERNS.AzureVmId) },
  hetzner: { id: NUMBER_ID },
  digitalocean: { id: NUMBER_ID },
  home: { card },
};

const plan: Take = (v) => {
  const provider = isRecord(v) ? v["provider"] : undefined;
  if (typeof provider !== "string" || !Object.hasOwn(PLANS, provider)) return undefined;
  return fields<PowerPlan>(v, { machineId: DEVICE_ID, provider: among(provider), localDisks: DISKS, ...PLANS[provider as PowerPlan["provider"]] }, { size: SIZE });
};

const program: Take = (v) => fields<PowerProgram>(v, { name: match(/^[ -~]{1,64}$/), since: whole });
const programs = list(program, 1, DEFAULTS.powerProgramsMax);

/** `power` of a server's `device.status`: either a plan with its hash, or why there is none. */
export function takePower(v: unknown): PowerReport | undefined {
  const r = fields<PowerReport>(
    v,
    { provider: among(...Object.keys(PLANS), "other") },
    {
      plan,
      planHash: SHA256,
      noPlan: among("provider", "grouped", "system_disk", "no_return", "ids", "wifi", "wake", "not_seen"),
      off: yes,
      restart: yes,
      programs,
    },
  );
  if (r === null) return undefined;
  const right = r.plan === undefined ? r.noPlan !== undefined && r.planHash === undefined && !r.off : r.noPlan === undefined && r.planHash !== undefined && r.plan.provider === r.provider;
  return right ? r : undefined;
}

/** `powers` of a laptop's `device.status`; a wrong entry is left out alone. */
export function takePowers(v: unknown): PowerAdopted[] | undefined {
  if (!Array.isArray(v)) return undefined;
  return v
    .slice(0, DEFAULTS.powerPlansMax)
    .map((p) => fields<PowerAdopted>(p, { machineId: DEVICE_ID, planHash: SHA256 }))
    .filter((p) => p !== null);
}

const CLASS: Take = (v) => (typeof v !== "string" ? undefined : ((POWER_CLASSES as readonly string[]).includes(v) ? v : "failed")); // a newer one
const MESSAGE: Take = (v) => (typeof v === "string" ? Array.from(v).slice(0, DEFAULTS.powerMessageMaxChars).join("") : undefined);
const STATES = ["running", "starting", "stopping", "stopped", "stopping_billed", "stopped_billed", "gone"];

/** `machine.power_result`; null when it breaks its pattern. */
export const takeResult = (v: unknown): PowerOrderResult | null =>
  fields(v, {
    orderId: match(ORDER_ID),
    result: (r) =>
      fields<PowerResult>(r, {
        machineId: DEVICE_ID,
        action: among("read", "start", "stop"),
        class: CLASS,
        state: (s) => (typeof s !== "string" ? undefined : STATES.includes(s) ? s : "unknown"),
        message: MESSAGE,
        at: whole,
      }),
  });

/** `machine.key_result`. */
export const takeKeyResult = (v: unknown): KeyOrderResult | null =>
  fields(v, { orderId: match(ORDER_ID), machineId: DEVICE_ID, action: among("make", "remove"), class: CLASS, message: MESSAGE });

const NAME = match(/^[^\u0000-\u001f\u007f]{1,300}$/u);
const left: Take = (v) => {
  const l = fields<PowerLeft>(v, { files: whole, bytes: whole }, { names: list(NAME, 1, DEFAULTS.powerLeftNamesMax), digest: SHA256 });
  return l === null || (l.names === undefined) !== (l.digest === undefined) ? undefined : l;
};

/** `device.poweroff_state`. */
export function takeOffState(v: unknown): OffState | null {
  const s = fields<OffState>(
    v,
    { orderId: match(ORDER_ID), step: among("save", "off", "restart", "back"), state: among(...OFF_STATES) },
    { left, programs, reasons: list(match(/^[a-z_]{1,32}$/), 0, 16) },
  );
  if (s === null) return null;
  const lacks = s.state === "saving" || s.state === "stalled" ? s.left === undefined : s.state === "busy" && s.step === "save" && s.programs === undefined;
  return lacks ? null : s;
}
