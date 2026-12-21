// Ids the mock router seeds and the tests use (no imports, so the Playwright test process stays light).

/** Credential id the e2e authenticators hold for the seeded passkey (base64url). */
export const TEST_CREDENTIAL_ID = Buffer.from("lunafold-e2e-credential-0001").toString("base64url");
export const TEST_USER_HANDLE = Buffer.from("dep_01m1kd33y8hkhye7qrcdejqwks").toString("base64url");
/** An obviously fake setup code in the `lfs_` + 43 characters shape. */
export const SETUP_CODE = `lfs_${"Q".repeat(20)}${"7".repeat(23)}`;

/** When the mock's demo files were made, in milliseconds (2026-12-16 14:23 UTC). Tests that read an age set the page's clock from it. */
export const MOCK_T0 = 1_797_431_000_000;

export const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
export const NS2 = "spc_01m5aksdy83s8z8vrksxg7ecky";

/** contracts/examples/stream/SessionDetail.json: cloud, awaiting permission. */
export const S_MAIN = "5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73";
export const S_ELICIT = "3f2a1b0c-9d8e-4f7a-b6c5-d4e3f2a1b0c9";
/** contracts/examples/stream/SessionSummary.paused.json. */
export const S_PAUSED = "0b9d6c1e-2f3a-4b5c-8d7e-6f5a4b3c2d1e";
export const S_ERROR = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d";
export const S_LONG = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d";
export const S_LAPTOP = "6c5b4a39-2817-4f6e-9d5c-4b3a29180716";
/** The session `POST /__mock/demo` adds (mock/demo.ts): several messages, tool calls and an open permission. */
export const S_DEMO = "7d1f3a52-0c4e-4b8a-9e6d-2f5a1c3b7e90";
export const DEMO_DOC = "shop/docs/rate-limits.md";

/** contracts/examples/files-api/AdminTokenRequest.json. */
export const ADMIN_REQUEST_ID = "atr_01mb2k7q4r8s9t0v1w2x3y4z5c";
export const ADMIN_USER_CODE = "KQ7M-X4TP";
