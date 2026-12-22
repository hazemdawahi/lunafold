// A start key at Azure (power.md §8.3, §8.4): a token for the app, then Azure Resource Manager at the VM's own path.
import { DEFAULTS, POWER_TAG, type DeviceId, type PowerAction, type PowerError, type ServerState, type StartKeyRequest } from "../../../../contracts/ts/src/index.ts";
import { isRecord } from "../../lib/json.ts";
import { ask, OK, tooMany, worst, type Outcome, type Reply } from "./cloud.ts";

export type AzureKey = Extract<StartKeyRequest, { provider: "azure" }>;

const ARM = "https://management.azure.com";
/** What the key's role holds, and all it may hold (power.md §8.1): not the VM's own read, which shows its start scripts too. */
const RIGHTS = [
  "Microsoft.Compute/virtualMachines/instanceView/read",
  "Microsoft.Compute/virtualMachines/start/action",
  "Microsoft.Compute/virtualMachines/deallocate/action",
  "Microsoft.Resources/tags/read",
  "Microsoft.Authorization/permissions/read",
];
/** Only a deallocated VM costs no computing time: one that is merely stopped, or getting there, is still billed. */
const STATES = new Map<string, ServerState>([
  ["starting", "starting"],
  ["running", "running"],
  ["stopping", "stopping_billed"],
  ["stopped", "stopped_billed"],
  ["deallocating", "stopping"],
  ["deallocated", "stopped"],
]);

/** One check or one run: its token, in memory only, and one time limit for all its calls. */
interface Access {
  k: AzureKey;
  signal: AbortSignal;
  token: string;
  error: PowerError;
}

function json(text: string): Record<string, unknown> {
  try {
    const v = JSON.parse(text) as unknown;
    return isRecord(v) ? v : {};
  } catch {
    return {};
  }
}
const word = (v: unknown): string => (typeof v === "string" ? v : "");
const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);

/** An error of the API (`error.code`, `error.message`) or of the sign-in (`error`, `error_description`). */
function words(text: string): [string, string] {
  const { error, error_description } = json(text);
  return isRecord(error) ? [word(error["code"]), word(error["message"])] : [word(error), word(error_description)];
}

async function signIn(k: AzureKey): Promise<Access> {
  const signal = AbortSignal.timeout(DEFAULTS.startKeyCallTimeoutMs);
  const body = new URLSearchParams({ client_id: k.keyId, scope: `${ARM}/.default`, client_secret: k.secret, grant_type: "client_credentials" }).toString();
  const init = { method: "POST", headers: { "Content-Type": "application/x-www-form-urlencoded" }, body, signal };
  const r = await ask("azure", `https://login.microsoftonline.com/${k.tenant}/oauth2/v2.0/token`, init, words, [k.secret, k.keyId]);
  const token = word(json(r.text)["access_token"]);
  const usable = r.error.class !== "ok" || /^[\w.~+/=-]+$/.test(token);
  return { k, signal, token, error: usable ? r.error : { class: "failed", message: "Azure gave no token." } };
}

const arm = ({ k, signal, token }: Access, method: "GET" | "POST", url: string): Promise<Reply> =>
  ask("azure", url, { method, headers: { Authorization: `Bearer ${token}` }, signal }, words, [token, k.secret, k.keyId]);

/** The VM's power state; class `ok` only for a VM with this machine's tag. */
async function readVm(a: Access, deviceId: DeviceId): Promise<Outcome> {
  const [view, tagged] = await Promise.all([
    arm(a, "GET", `${ARM}${a.k.id}/instanceView?api-version=2026-04-01`),
    arm(a, "GET", `${ARM}${a.k.id}/providers/Microsoft.Resources/tags/default?api-version=2021-04-01`),
  ]);
  const failed = worst([view.error, tagged.error]);
  if (failed.class !== "ok") return { ...failed, state: "unknown" };
  const codes = list(json(view.text)["statuses"]).map((s) => (isRecord(s) ? word(s["code"]) : ""));
  const power = codes.find((c) => c.startsWith("PowerState/"))?.slice("PowerState/".length) ?? "";
  const { properties } = json(tagged.text);
  const tags = isRecord(properties) && isRecord(properties["tags"]) ? properties["tags"] : {};
  // Azure ignores the case of a tag's name, and that of its value counts.
  const own = Object.entries(tags).some(([name, value]) => name.toLowerCase() === POWER_TAG && value === deviceId);
  const error: PowerError = own ? OK : { class: "not_tagged", message: `The server does not carry the tag ${POWER_TAG} with the value ${deviceId}.` };
  return { ...error, state: STATES.get(power) ?? "unknown" };
}

/** The roles that the key has at `scope` (a path) or above it, or why Azure does not list them. */
async function rolesAt(a: Access, scope: string): Promise<Record<string, unknown>[] | PowerError> {
  const found: Record<string, unknown>[] = [];
  let url = `${ARM}${scope}/providers/Microsoft.Authorization/permissions?api-version=2022-04-01`;
  while (url !== "") {
    const r = await arm(a, "GET", url);
    if (r.error.class !== "ok") return r.error;
    const page = json(r.text);
    const roles = page["value"];
    // What cannot be read could be a right too many.
    if (!Array.isArray(roles) || !roles.every(isRecord)) return { class: "failed", message: "Azure's list of rights could not be read." };
    found.push(...roles);
    url = word(page["nextLink"]);
    if (url !== "" && !url.startsWith(`${ARM}/`)) return { class: "failed", message: "Azure's list of rights goes on at another address." };
  }
  return found;
}

const actionsOf = (role: Record<string, unknown>): string[] => list(role["actions"]).map(word);
const dataActionsOf = (role: Record<string, unknown>): string[] => list(role["dataActions"]).map(word);

/** Class `ok` when the key's rights at the VM are the five and no other. */
async function checkRights(a: Access): Promise<PowerError> {
  const roles = await rolesAt(a, a.k.id);
  if (!Array.isArray(roles)) return roles;
  const known = new Set(RIGHTS.map((r) => r.toLowerCase()));
  const held = new Set<string>();
  for (const role of roles) {
    const more = [...actionsOf(role).filter((x) => !known.has(x.toLowerCase())), ...dataActionsOf(role)];
    if (more.length > 0) return tooMany(more[0]!);
    // A role that takes some of its actions away again is not the one Lunafold made: what it leaves does not count.
    if (list(role["notActions"]).length === 0) for (const x of actionsOf(role)) held.add(x.toLowerCase());
  }
  const missing = RIGHTS.find((x) => !held.has(x.toLowerCase()));
  return missing === undefined ? OK : { class: "not_allowed", message: `This key has no right to ${missing}.` };
}

/** Class `ok` when the key has no right at the VM's whole resource group: it may not even ask there. */
async function checkGroup(a: Access): Promise<PowerError> {
  const roles = await rolesAt(a, a.k.id.slice(0, a.k.id.lastIndexOf("/providers/")));
  if (!Array.isArray(roles)) return roles.class === "not_allowed" ? OK : roles;
  const wide = roles.flatMap((role) => [...actionsOf(role), ...dataActionsOf(role)])[0];
  return wide === undefined ? OK : tooMany(`${wide} in the whole resource group`);
}

export async function azureCheck(k: AzureKey, deviceId: DeviceId): Promise<PowerError> {
  const a = await signIn(k);
  if (a.error.class !== "ok") return a.error;
  const [vm, rights, group] = await Promise.all([readVm(a, deviceId), checkRights(a), checkGroup(a)]);
  return worst([rights, group, { class: vm.class, message: vm.message }]);
}

/** Reads the VM first and goes on only when it carries the tag and is not already on its way there. */
export async function azureRun(k: AzureKey, deviceId: DeviceId, action: PowerAction): Promise<Outcome> {
  const a = await signIn(k);
  if (a.error.class !== "ok") return { ...a.error, state: "unknown" };
  const vm = await readVm(a, deviceId);
  if (vm.class !== "ok" || action === "read") return vm;
  const start = action === "start";
  if (start ? vm.state === "running" || vm.state === "starting" : vm.state === "stopping") return { ...vm, class: "already" };
  if (start && (vm.state === "stopping" || vm.state === "stopping_billed")) return { ...vm, class: "busy", message: "The server is still stopping." };
  const r = await arm(a, "POST", `${ARM}${k.id}/${start ? "start" : "deallocate"}?api-version=2026-04-01`);
  // Without an answer the order may have arrived.
  if (r.error.class !== "ok") return { ...r.error, state: r.error.class === "unreachable" ? "unknown" : vm.state };
  // A VM that is deallocated is deallocated all the same: the state can be older than a start that Azure just took.
  if (vm.state === "stopped" && !start) return { ...vm, class: "already" };
  return { ...OK, state: start ? "starting" : "stopping" };
}
