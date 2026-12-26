// The harness's own half of the owner's key (src/owner-key.ts), against a hub of a few lines: what one Face ID wraps, the
// same passkey opens, and another one does not.
import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { ownerKeyStatement, ownerKeyText, type OwnerKeyAsk } from "../../../contracts/ts/src/values.ts";
import { open, seal } from "../../../router/web/src/lib/seal.ts";
import { faceId, type FaceIdOptions } from "../../src/owner-key.ts";
import { Phone } from "../../src/phone.ts";

const ORIGIN = "https://localhost";
const MIX = Buffer.alloc(32, 7).toString("base64url");
const CONTEXT = { kind: "env" as const, deploymentId: "dep_1", to: "psk_1", spaceId: "spc_1", root: "shop", name: ".env", version: 3 };

function phoneWithPasskey(): Phone {
  const phone = new Phone(ORIGIN, ORIGIN);
  phone.authenticator.create({ rp: { name: "x", id: "localhost" }, user: { id: "dQ", name: "o", displayName: "o" }, challenge: "Yw", pubKeyCredParams: [{ alg: -7, type: "public-key" }] }, ORIGIN);
  return phone;
}
const options = (ownerKey?: OwnerKeyAsk, statement?: string): FaceIdOptions => ({
  ceremonyId: "cer_1",
  optionsJSON: { challenge: statement === undefined ? "Yw" : createHash("sha256").update(statement).digest("base64url"), rpId: "localhost" },
  ...(statement === undefined ? {} : { statement }),
  ...(ownerKey === undefined ? {} : { ownerKey }),
});
const stated = (nonce: string) => ownerKeyStatement({ deploymentId: "dep_1", passkeyId: "psk_1", at: 1, nonce });
const nonceOf = (sealKey: string) => createHash("sha256").update(ownerKeyText(sealKey, MIX)).digest("base64url");

describe("an owner's key in the harness", () => {
  it("is made at one Face ID and opened at the next, by that passkey alone", async () => {
    const phone = phoneWithPasskey();
    const first = await faceId(phone, async (key) => (key === undefined ? options({ do: "offer" }) : options({ do: "keep", mix: MIX }, stated(nonceOf(key)))));
    const kept = { do: "open" as const, mix: MIX, sealKey: first.made!, wrapped: first.verify.ownerKey!.wrapped };
    const { opened } = await faceId(phone, async () => options(kept));
    const text = new TextEncoder().encode("A=1\n");
    expect(await open(opened!.keys, CONTEXT, await seal(kept.sealKey, CONTEXT, text))).toEqual(text);
    await expect(faceId(phoneWithPasskey(), async () => options(kept))).rejects.toThrow();
  });

  it("is not made when the statement names another key", async () => {
    const other = Buffer.alloc(65, 4).toString("base64url");
    await expect(faceId(phoneWithPasskey(), async (key) => (key === undefined ? options({ do: "offer" }) : options({ do: "keep", mix: MIX }, stated(nonceOf(other)))))).rejects.toThrow("does not name the key");
  });

  it("a hub that offers none gets a plain answer", async () => {
    const { verify, opened, made } = await faceId(phoneWithPasskey(), async () => options());
    expect([Object.keys(verify), opened, made]).toEqual([["ceremonyId", "response"], null, null]);
  });
});
