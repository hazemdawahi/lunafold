import { env } from "cloudflare:workers";
import { SoftAuthenticator } from "./authenticator.ts";
import { call, cookieOf, ok, ORIGIN, stepUp, type Web } from "./client.ts";

/** Another passkey of the owner, signed in on a device of its own. */
export async function addPasskey(web: Web, name: string): Promise<Web & { passkeyId: string }> {
  await stepUp(web);
  const o = await ok(call("POST", "/v1/auth/register/options", { cookie: web.cookie }, {}));
  const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
  const { passkey } = await ok(call("POST", "/v1/auth/register/verify", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response: await auth.register(o.optionsJSON), name }), 201);
  const l = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: l.ceremonyId, response: await auth.assert(l.optionsJSON) });
  return { cookie: cookieOf(res)!, auth, passkeyId: passkey.passkeyId };
}
