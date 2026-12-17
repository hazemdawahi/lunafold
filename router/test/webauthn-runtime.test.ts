// auth.md §2: "B1's first test runs the four SimpleWebAuthn functions inside workerd".
import {
  generateAuthenticationOptions,
  generateRegistrationOptions,
  verifyAuthenticationResponse,
  verifyRegistrationResponse,
} from "@simplewebauthn/server";
import { describe, expect, it } from "vitest";
import { SoftAuthenticator } from "./helpers/authenticator.ts";

describe("@simplewebauthn/server 14.2.1 inside workerd", () => {
  it("registers and signs in with a software authenticator", async () => {
    const origin = "https://lunafold.example.workers.dev";
    const rpID = "lunafold.example.workers.dev";
    const auth = new SoftAuthenticator(origin, rpID);
    const reg = await generateRegistrationOptions({
      rpName: "Lunafold",
      rpID,
      userName: "owner",
      userDisplayName: "Lunafold owner",
      userID: crypto.getRandomValues(new Uint8Array(32)),
      attestationType: "none",
      authenticatorSelection: { residentKey: "required", userVerification: "required" },
      supportedAlgorithmIDs: [-8, -7, -257],
      timeout: 120000,
    });
    const regResp = await auth.register(reg);
    const verified = await verifyRegistrationResponse({
      response: regResp as never,
      expectedChallenge: reg.challenge,
      expectedOrigin: origin,
      expectedRPID: rpID,
      requireUserVerification: true,
      supportedAlgorithmIDs: [-8, -7, -257],
    });
    expect(verified.verified).toBe(true);
    const cred = verified.registrationInfo!.credential;

    const login = await generateAuthenticationOptions({ rpID, userVerification: "required" });
    const assertion = await auth.assert(login);
    const ok = await verifyAuthenticationResponse({
      response: assertion as never,
      expectedChallenge: login.challenge,
      expectedOrigin: origin,
      expectedRPID: rpID,
      credential: { id: cred.id, publicKey: cred.publicKey, counter: cred.counter },
      requireUserVerification: true,
    });
    expect(ok.verified).toBe(true);
    expect(ok.authenticationInfo.newCounter).toBe(1);

    const noUv = await auth.assert(login, { userVerified: false });
    await expect(
      verifyAuthenticationResponse({
        response: noUv as never,
        expectedChallenge: login.challenge,
        expectedOrigin: origin,
        expectedRPID: rpID,
        credential: { id: cred.id, publicKey: cred.publicKey, counter: 1 },
        requireUserVerification: true,
      }),
    ).rejects.toThrow();
  });
});
