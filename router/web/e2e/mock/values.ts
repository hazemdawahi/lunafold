import { D } from "../../src/contract.ts";
import { parseValuesYes, valuesYesText, type OpenedCopy, type OwnerCopy, type OwnerKey, type ValuesComputer, type ValuesFile, type ValuesProject, type ValuesYes, type ValuesYesStatement } from "../../../../contracts/ts/src/values.ts";
import { aboutKey, ceremony, checkClientData, keepKey, requireStepUp, takeCeremony } from "./auth.ts";
import type { State, WebSessionRec } from "./state.ts";
import { fail, noContent, ok, ulid, type ApiReq, type Out } from "./util.ts";

// The values of projects in the mock router (values.md §4.3, §5): names and copies a test gives (setValues), and the
// owner's yeses, whose passkey answer is checked as the sign-in's is (auth.ts). There is no value anywhere here.

interface Values {
  files: ValuesFile[];
  yeses: ValuesYes[];
  /** The owner's computers (values.md §10); a hub from before them has none. */
  computers?: ValuesComputer[];
  /** What `computers` says of the next one that joins. */
  joins?: Partial<ValuesComputer>;
  /** The owner's copies that a computer lacks, and what the page sealed for it from them (§11.4). */
  copies: OwnerCopy[];
  sent: Array<OpenedCopy & { deviceId: string }>;
}
const byState = new WeakMap<State, Values>();
const valuesIn = (st: State): Values => {
  let v = byState.get(st);
  if (!v) byState.set(st, (v = { files: [], yeses: [], copies: [], sent: [] }));
  return v;
};

/** What the page says when it asks for a yes: the hub writes down what the passkey signs. */
function statementOf(st: State, project: ValuesProject | null, deviceId: string | null, nonce = aboutKey(st, st.passkeys[0]!, null).nonce): ValuesYesStatement {
  const keys = st.devices.flatMap((d) => ((d.kind === "machine" || d.deviceId === deviceId) && d.sealKey && (deviceId === null || d.deviceId === deviceId) ? [{ deviceId: d.deviceId, sealKey: d.sealKey }] : []));
  return { lunafold: "values-yes", v: 1, deploymentId: st.status.deploymentId, passkeyId: st.passkeys[0]!.passkeyId, project, deviceId, keys, at: Date.now(), nonce };
}

const same = (a: ValuesProject, b: ValuesProject) => a.spaceId === b.spaceId && a.root === b.root;
const yesOf = (statement: string): ValuesYes => ({ yesId: `yes_${ulid()}`, statement, clientDataJSON: "e30", authenticatorData: "AA", signature: "AA" });

/** A computer of a test: `yes` is that the owner's yes for it was given before. */
type GivenComputer = Omit<ValuesComputer, "yes"> & { yes?: boolean };
export interface GivenValues extends Partial<Pick<Values, "files" | "copies" | "joins">> {
  yeses?: Array<{ project: ValuesProject | null; deviceId: string | null }>;
  computers?: GivenComputer[];
  /** Owner's keys are switched on, or off again. */
  ownerKeys?: boolean;
}

/** What the hub knows from now on, and the yeses that were given before this test. */
export function setValues(st: State, given: GivenValues): void {
  if (given.ownerKeys !== undefined) st.ownerKeys = given.ownerKeys;
  for (const c of given.computers ?? []) Object.assign(st.devices.find((d) => d.deviceId === c.deviceId) ?? {}, c.sealKey ? { sealKey: c.sealKey } : {});
  const yes = (project: ValuesProject | null, deviceId: string | null) => yesOf(valuesYesText(statementOf(st, project, deviceId)));
  byState.set(st, {
    files: given.files ?? [],
    yeses: (given.yeses ?? []).map((y) => yes(y.project, y.deviceId)),
    computers: given.computers?.map(({ yes: has, ...c }) => ({ ...c, ...(has ? { yes: yes(null, c.deviceId) } : {}) })),
    joins: given.joins,
    copies: given.copies ?? [],
    sent: valuesIn(st).sent,
  });
}

/** A computer that came in says its first hello. Its yes is the statement of its join, with the claim. */
export function computerIn(st: State, deviceId: string, sealKey: string, statement: string, claim: string): void {
  const v = valuesIn(st);
  v.computers?.push({ deviceId, sealKey, yes: { ...yesOf(statement), claim }, projects: 0, here: 0, waits: [], ...v.joins });
}

const ownerKeysOf = (st: State): OwnerKey[] | undefined =>
  st.ownerKeys ? st.passkeys.flatMap(({ passkeyId, ownerKey }) => (ownerKey ? [{ passkeyId, ...ownerKey }] : [])) : undefined;
/** For a test: the owner's keys with their wrapped halves, and what the page sealed. */
export const valuesSaid = (st: State) => ({ keys: ownerKeysOf(st) ?? [], sent: valuesIn(st).sent });

export function valuesRoutes(st: State, r: ApiReq, ws: WebSessionRec | null): Out | null {
  const values = valuesIn(st);
  const body = (r.body ?? {}) as Record<string, unknown>;
  switch (`${r.method} ${r.path}`) {
    case "GET /v1/values": {
      const { files, yeses, computers } = values;
      if (st.status.list !== undefined) return ok({ files, yeses: [], computers }); // values.md §12
      return ok({ files, yeses, computers, ownerKeys: ownerKeysOf(st) });
    }
    case "GET /v1/values/owner/copies": {
      requireStepUp(ws);
      const c = values.computers?.find((x) => x.deviceId === r.query.get("deviceId"));
      if (!c?.sealKey || !st.passkeys.some((p) => p.passkeyId === r.query.get("passkeyId") && p.ownerKey)) fail(404, "not_found");
      return ok({ sealKey: c!.sealKey, files: values.copies.slice(0, D.valueCopiesPerRequestMax) });
    }
    case "POST /v1/values/owner/copies": {
      requireStepUp(ws);
      const c = values.computers?.find((x) => x.deviceId === body.deviceId);
      if (!c || c.sealKey !== body.sealKey) fail(409, "invalid_state", { state: "no_seal_key" });
      const copies = body.copies as OpenedCopy[];
      values.sent.push(...copies.map((x) => ({ ...x, deviceId: c!.deviceId })));
      values.copies = values.copies.filter((f) => !copies.some((x) => same(x, f) && x.name === f.name));
      // The computer writes them at once: nothing waits there any more.
      if (values.copies.length === 0) Object.assign(c!, { here: c!.projects, waits: [], openable: undefined });
      return ok({ copies: copies.map((x) => ({ to: c!.deviceId, status: "stored", version: x.version })) });
    }
    case "POST /v1/values/yes/options": {
      const project = body.project as ValuesProject | null;
      const deviceId = body.deviceId as string | null;
      if (deviceId !== null && !st.devices.some((d) => d.deviceId === deviceId)) fail(404, "not_found");
      if (deviceId !== null && !st.devices.some((d) => d.deviceId === deviceId && d.sealKey)) fail(409, "invalid_state", { state: "no_seal_key" });
      const computer = st.devices.some((d) => d.deviceId === deviceId && d.kind === "laptop");
      if (computer && project !== null) fail(422, "invalid_request", { field: "project" });
      const { nonce, ownerKey, keep } = aboutKey(st, st.passkeys[0]!, body.ownerKey, computer);
      const statement = valuesYesText(statementOf(st, project, deviceId, nonce));
      const c = ceremony(st, { kind: "values", stepUp: true, statement, keep, setup: false, webSessionId: ws!.webSessionId });
      const host = String(r.headers.host ?? "").replace(/:\d+$/, "");
      const allowCredentials = [{ id: st.passkeys[0]!.credentialId, type: "public-key", transports: ["internal", "hybrid"] }];
      return ok({ ceremonyId: c.id, optionsJSON: { challenge: c.challenge, timeout: 120000, rpId: host, allowCredentials, userVerification: "required" }, statement, ownerKey });
    }
    case "POST /v1/values/yes": {
      const c = takeCeremony(st, body.ceremonyId, "values");
      const response = (body.response ?? {}) as { id?: string; response?: { clientDataJSON?: string } };
      checkClientData(r, response.response?.clientDataJSON, "webauthn.get", c.challenge);
      const says = parseValuesYes(c.statement!)!;
      if (st.passkeys.find((p) => p.credentialId === response.id)?.passkeyId !== says.passkeyId) fail(401, "unauthorized", {}, "another passkey");
      keepKey(st, c, body);
      const place = JSON.stringify([says.project, says.deviceId]);
      const yes = yesOf(c.statement!);
      const computer = values.computers?.find((x) => x.deviceId === says.deviceId);
      if (computer) {
        Object.assign(computer, { yes, refusedBy: undefined });
        ws!.stepUpAt = Date.now();
        return ok(yes, 201);
      }
      values.yeses = [...values.yeses.filter((y) => JSON.stringify([parseValuesYes(y.statement)!.project, parseValuesYes(y.statement)!.deviceId]) !== place), yes];
      ws!.stepUpAt = Date.now();
      return ok(yes, 201);
    }
    case "POST /v1/values/again":
      if (!st.devices.some((d) => d.deviceId === body.deviceId)) fail(404, "not_found");
      return noContent();
    default:
      break;
  }
  const m = /^\/v1\/values\/yes\/([^/]+)$/.exec(r.path);
  if (!m || r.method !== "DELETE") return null;
  const stopped = values.computers?.find((c) => c.yes?.yesId === decodeURIComponent(m[1]!));
  if (stopped) {
    delete stopped.yes;
    delete stopped.heldUntil;
    return noContent();
  }
  const left = values.yeses.filter((y) => y.yesId !== decodeURIComponent(m[1]!));
  if (left.length === values.yeses.length) fail(404, "not_found");
  values.yeses = left;
  return noContent();
}
