// The software authenticator against the library and version the router verifies with (@simplewebauthn/server
// 14.2.1, auth.md §2): registration with the router's options, then two discoverable sign-ins.
import {
  generateAuthenticationOptions,
  generateRegistrationOptions,
  verifyAuthenticationResponse,
  verifyRegistrationResponse,
} from "@simplewebauthn/server";
import { describe, expect, it } from "vitest";
import { decode, encode, type CborMap } from "../../src/cbor.ts";
import { SoftAuthenticator } from "../../src/webauthn.ts";

const origin = "https://localhost:18900";
const rpID = "localhost";

describe("cbor", () => {
  it("round-trips the WebAuthn subset and uses the shortest heads", () => {
    const m: CborMap = new Map<number | string, never>();
    const v = new Map<number | string, unknown>([
      [1, 2],
      [3, -7],
      [-1, 1],
      ["fmt", "none"],
      ["big", 70000],
      ["bytes", new Uint8Array([1, 2, 3])],
      ["list", [true, false, null, m]],
    ]) as CborMap;
    const bytes = encode(v);
    expect(decode(bytes)).toEqual(v);
    expect([...encode(-7)]).toEqual([0x26]);
    expect([...encode(24)]).toEqual([0x18, 24]);
    expect([...encode(70000)]).toEqual([0x1a, 0x00, 0x01, 0x11, 0x70]);
  });
});

describe("SoftAuthenticator", () => {
  it("registers and signs in with user verification as @simplewebauthn/server 14.2.1 requires", async () => {
    const auth = new SoftAuthenticator();
    const reg = await generateRegistrationOptions({
      rpName: "Lunafold",
      rpID,
      userName: "owner",
      userDisplayName: "Lunafold owner",
      attestationType: "none",
      authenticatorSelection: { residentKey: "required", userVerification: "required" },
      supportedAlgorithmIDs: [-8, -7, -257],
    });
    const regResponse = auth.create(reg, origin);
    const verified = await verifyRegistrationResponse({
      response: regResponse as Parameters<typeof verifyRegistrationResponse>[0]["response"],
      expectedChallenge: reg.challenge,
      expectedOrigin: origin,
      expectedRPID: rpID,
      requireUserVerification: true,
    });
    expect(verified.verified).toBe(true);
    const info = verified.registrationInfo;
    if (info === undefined) throw new Error("no registrationInfo");
    expect(info.credential.id).toBe(regResponse.id);
    expect(info.credentialDeviceType).toBe("singleDevice");

    let counter = info.credential.counter;
    for (let i = 0; i < 2; i++) {
      const login = await generateAuthenticationOptions({ rpID, userVerification: "required" });
      const res = auth.get(login, origin);
      expect(res.response.userHandle).toBe(reg.user.id);
      const ok = await verifyAuthenticationResponse({
        response: res as Parameters<typeof verifyAuthenticationResponse>[0]["response"],
        expectedChallenge: login.challenge,
        expectedOrigin: origin,
        expectedRPID: rpID,
        credential: { id: info.credential.id, publicKey: info.credential.publicKey, counter },
        requireUserVerification: true,
      });
      expect(ok.verified).toBe(true);
      expect(ok.authenticationInfo.newCounter).toBe(counter + 1);
      counter = ok.authenticationInfo.newCounter;
    }
  });

  it("refuses an excluded credential, a foreign RP ID and an origin that is not secure", async () => {
    const auth = new SoftAuthenticator();
    const reg = await generateRegistrationOptions({ rpName: "Lunafold", rpID, userName: "owner" });
    const first = auth.create(reg, origin);
    const again = await generateRegistrationOptions({
      rpName: "Lunafold",
      rpID,
      userName: "owner",
      excludeCredentials: [{ id: first.id }],
    });
    expect(() => auth.create(again, origin)).toThrow(/InvalidStateError/);
    expect(() => auth.create(reg, "https://example.com")).toThrow(/SecurityError/);
    expect(() => auth.get({ challenge: "AAAA", rpId: "example.com" }, "http://example.com")).toThrow(/SecurityError/);
    expect(() => auth.get({ challenge: "AAAA", rpId: "other.test" }, "https://other.test")).toThrow(/NotAllowedError/);
  });
});
