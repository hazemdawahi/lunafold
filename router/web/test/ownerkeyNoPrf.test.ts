import { expect, it, vi } from "vitest";
import { ownerKeyStatement } from "../../../contracts/ts/src/values.ts";
import { setFetch } from "../src/api/http.ts";
import { createSignIn } from "../src/auth/passkeys.ts";
import { hashOf, nonceOf } from "../src/lib/ownerkey.ts";
import { app } from "../src/state/app.ts";
import { json } from "./helpers/fakeRouter.ts";
import { status } from "./helpers/hub.ts";

// A passkey without `prf` (contracts/values.md §11.2). In a file of its own: the page remembers it for as long as it is open.

vi.mock("@simplewebauthn/browser", async (real) => ({ ...(await real<object>()), startAuthentication: () => Promise.resolve({ id: "cred", clientExtensionResults: {} }) }));

it("the yes counts, no key goes along, and the page makes none again", async () => {
  const mix = Buffer.alloc(32, 7).toString("base64url");
  const sent: Array<Record<string, unknown>> = [];
  setFetch(async (input, init) => {
    const body = JSON.parse(String(init!.body)) as { ownerKey?: string };
    sent.push(body);
    if (input.endsWith("/verify")) return json(200, { webSession: { stepUpAt: 5 } });
    if (!body.ownerKey) return json(200, { ceremonyId: "cer_1", optionsJSON: { challenge: "x" }, ownerKey: { do: "offer" } });
    const statement = ownerKeyStatement({ deploymentId: "dep_1", passkeyId: "psk_1", at: 1, nonce: await nonceOf(body.ownerKey, mix) });
    return json(200, { ceremonyId: "cer_2", optionsJSON: { challenge: await hashOf(statement) }, statement, ownerKey: { do: "keep", mix } });
  });
  app.set({ auth: "signed_in", status: status() });
  const answer = { id: "cred", clientExtensionResults: {} };
  expect(await createSignIn(true).run()).toEqual({ stepUpAt: 5 });
  expect(sent).toEqual([{ stepUp: true }, { stepUp: true, ownerKey: expect.any(String) as string }, { ceremonyId: "cer_2", response: answer }]);
  sent.length = 0;
  expect(await createSignIn(true).run()).toEqual({ stepUpAt: 5 });
  expect(sent).toEqual([{ stepUp: true }, { ceremonyId: "cer_1", response: answer }]);
});
