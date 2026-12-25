import { TEST_USER_HANDLE } from "../e2e/mock/ids.ts";
import { setFetch } from "../src/api/http.ts";
import { answer, PageSocket, state } from "./hub.ts";
import { Buffer } from "./node.ts";
import { HOST } from "./policy.mjs";
import { again, lid, onChange, start } from "./world.ts";

// Runs before the app, in the app's page: from here on its hub is in the page, and what it keeps ends with the page. The
// demo has the website's address, so nothing of the website is read, written or asked for either.

/** Alone, or in the frame of another website, it goes to the page that says what it is. */
if (!window.frameElement) location.replace("/demo/");

const put = (on: object, name: string, value: unknown) => Object.defineProperty(on, name, { value, configurable: true });

// Only the app's own pictures, and those it has in memory: the address of a file of the hub would be asked of the website.
const more = document.createElement("meta");
more.httpEquiv = "Content-Security-Policy";
more.content = `img-src ${new URL("./", document.baseURI).href} blob: data:; media-src blob:; frame-src 'none'`;
document.head.append(more);

const kept = new Map<string, string>();
put(window, "localStorage", {
  getItem: (k: string) => kept.get(k) ?? null,
  setItem: (k: string, v: string) => void kept.set(k, String(v)),
  removeItem: (k: string) => void kept.delete(k),
});

// Its hub is in the page, so the app goes on without a network. What it loads only at a tap comes right after its start, for
// a visitor who turns the network off to see whether the page keeps its word. The code that edits a file is too big for that.
put(navigator, "onLine", true);
addEventListener("load", () => {
  void Promise.allSettled([
    import("../src/ui/machines/QuestionDialog.tsx"),
    import("../src/ui/sessions/ModePicker.tsx"),
    import("../src/ui/sessions/SessionActions.tsx"),
    import("../src/ui/sessions/StepDetails.tsx"),
    import("../src/ui/sessions/FirstReply.tsx"),
    import("../src/ui/sessions/Suggest.tsx"),
    import("../src/ui/shell/parts/doc.ts"),
  ]);
});

// No service worker: it would be the website's.
delete (Navigator.prototype as { serviceWorker?: unknown }).serviceWorker;

// Where the app asks for a passkey, the answer is there at once, and the visitor's own are never asked for.
const bytes = (s: string) => new Uint8Array(Buffer.from(s, "base64url")).buffer;
const signed = (type: string, challenge: BufferSource) =>
  new TextEncoder().encode(JSON.stringify({ type, challenge: Buffer.from(new Uint8Array(challenge as ArrayBuffer)).toString("base64url"), origin: `http://${HOST}` })).buffer;
const passkey = (id: string, response: object) => ({ id, rawId: bytes(id), type: "public-key", authenticatorAttachment: "platform", response, getClientExtensionResults: () => ({}) });
put(
  window,
  "PublicKeyCredential",
  class {
    static isConditionalMediationAvailable = async () => false;
    static isUserVerifyingPlatformAuthenticatorAvailable = async () => true;
  },
);
put(navigator, "credentials", {
  create: async (o: CredentialCreationOptions) =>
    passkey(Buffer.from(crypto.getRandomValues(new Uint8Array(16))).toString("base64url"), {
      clientDataJSON: signed("webauthn.create", o.publicKey!.challenge),
      attestationObject: new ArrayBuffer(1),
      getTransports: () => ["internal"],
      getAuthenticatorData: () => new ArrayBuffer(37),
      getPublicKey: () => null,
      getPublicKeyAlgorithm: () => -7,
    }),
  get: async (o: CredentialRequestOptions) =>
    passkey(state.passkeys[0]?.credentialId ?? "", {
      clientDataJSON: signed("webauthn.get", o.publicKey!.challenge),
      authenticatorData: new ArrayBuffer(37),
      signature: new ArrayBuffer(64),
      userHandle: bytes(TEST_USER_HANDLE),
    }),
});

// A download: the hub in the page gives the bytes, and the browser saves them.
document.addEventListener(
  "click",
  (e) => {
    const link = (e.target as Element | null)?.closest?.("a");
    const href = link?.getAttribute("href");
    if (!link || !href?.startsWith("/v1/")) return;
    e.preventDefault();
    const name = link.download;
    void answer(href, {}).then(async (res) => {
      if (!res.ok) return;
      // From the page around: WebKit takes a download for a frame's next page, which the policy refuses.
      const save = parent.document.createElement("a");
      save.href = URL.createObjectURL(await res.blob());
      save.download = name;
      save.click();
      setTimeout(() => URL.revokeObjectURL(save.href), 60_000);
    });
  },
  true,
);

put(window, "WebSocket", PageSocket);
setFetch(answer);
start();
put(window, "lunafoldDemo", { lid, again, onChange });
