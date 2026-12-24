import { randomBytes } from "node:crypto";
import { parseValuesYes, valuesYesText, type ValuesFile, type ValuesProject, type ValuesYes, type ValuesYesStatement } from "../../../../contracts/ts/src/values.ts";
import { ceremony, checkClientData, takeCeremony } from "./auth.ts";
import type { State, WebSessionRec } from "./state.ts";
import { b64url, fail, noContent, ok, ulid, type ApiReq, type Out } from "./util.ts";

// The values of projects in the mock router (values.md §4.3, §5): names and copies a test gives (setValues), and the
// owner's yeses, whose passkey answer is checked as the sign-in's is (auth.ts). There is no value anywhere here.

interface Values {
  files: ValuesFile[];
  yeses: ValuesYes[];
}
const byState = new WeakMap<State, Values>();
const valuesIn = (st: State): Values => {
  let v = byState.get(st);
  if (!v) byState.set(st, (v = { files: [], yeses: [] }));
  return v;
};

/** What the page says when it asks for a yes: the hub writes down what the passkey signs. */
function statementOf(st: State, project: ValuesProject | null, deviceId: string | null): ValuesYesStatement {
  const keys = st.devices.flatMap((d) => (d.kind === "machine" && d.sealKey && (deviceId === null || d.deviceId === deviceId) ? [{ deviceId: d.deviceId, sealKey: d.sealKey }] : []));
  return { lunafold: "values-yes", v: 1, deploymentId: st.status.deploymentId, passkeyId: st.passkeys[0]!.passkeyId, project, deviceId, keys, at: Date.now(), nonce: b64url(randomBytes(32)) };
}

const yesOf = (statement: string): ValuesYes => ({ yesId: `yes_${ulid()}`, statement, clientDataJSON: "e30", authenticatorData: "AA", signature: "AA" });

/** The files the hub knows from now on, and the yeses that were given before this test. */
export function setValues(st: State, given: { files?: ValuesFile[]; yeses?: Array<{ project: ValuesProject | null; deviceId: string | null }> }): void {
  byState.set(st, { files: given.files ?? [], yeses: (given.yeses ?? []).map((y) => yesOf(valuesYesText(statementOf(st, y.project, y.deviceId)))) });
}

export function valuesRoutes(st: State, r: ApiReq, ws: WebSessionRec | null): Out | null {
  const values = valuesIn(st);
  const body = (r.body ?? {}) as Record<string, unknown>;
  switch (`${r.method} ${r.path}`) {
    case "GET /v1/values":
      return ok(values);
    case "POST /v1/values/yes/options": {
      const project = body.project as ValuesProject | null;
      const deviceId = body.deviceId as string | null;
      if (deviceId !== null && !st.devices.some((d) => d.deviceId === deviceId)) fail(404, "not_found");
      if (deviceId !== null && !st.devices.some((d) => d.deviceId === deviceId && d.sealKey)) fail(409, "invalid_state", { state: "no_seal_key" });
      const statement = valuesYesText(statementOf(st, project, deviceId));
      const c = ceremony(st, { kind: "values", stepUp: true, statement, setup: false, webSessionId: ws!.webSessionId });
      const host = String(r.headers.host ?? "").replace(/:\d+$/, "");
      const allowCredentials = [{ id: st.passkeys[0]!.credentialId, type: "public-key", transports: ["internal", "hybrid"] }];
      return ok({ ceremonyId: c.id, optionsJSON: { challenge: c.challenge, timeout: 120000, rpId: host, allowCredentials, userVerification: "required" }, statement });
    }
    case "POST /v1/values/yes": {
      const c = takeCeremony(st, body.ceremonyId, "values");
      const response = (body.response ?? {}) as { id?: string; response?: { clientDataJSON?: string } };
      checkClientData(r, response.response?.clientDataJSON, "webauthn.get", c.challenge);
      const says = parseValuesYes(c.statement!)!;
      if (st.passkeys.find((p) => p.credentialId === response.id)?.passkeyId !== says.passkeyId) fail(401, "unauthorized", {}, "another passkey");
      const place = JSON.stringify([says.project, says.deviceId]);
      const yes = yesOf(c.statement!);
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
  const left = values.yeses.filter((y) => y.yesId !== decodeURIComponent(m[1]!));
  if (left.length === values.yeses.length) fail(404, "not_found");
  values.yeses = left;
  return noContent();
}
