import { useState } from "preact/hooks";
import { describeError, isApiError } from "../../api/errors.ts";
import { authApi, statusApi } from "../../api/routes.ts";
import { normalizeUserCode, parseApproveId } from "../../auth/links.ts";
import { StepUpCancelled, withStepUp } from "../../auth/stepUp.ts";
import { serverClock } from "../../lib/clock.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { Icon, Spinner, TopBar, useAsync } from "../kit.tsx";

// Admin-token approval (auth.md §4.1): the page shows what the request is for (purpose, device, expiry) when the router
// lets the web read it, and the owner compares the code printed by the CLI by typing it; the router never shows the
// code to the web, so a matching code is the comparison.

type Outcome = { kind: "approved" | "denied" } | null;

export interface ApproveDetails {
  purpose: string;
  /** The requesting laptop's name, or its id when the device list does not have it. */
  device: string;
  expiresAt: number;
}

/** The web read of the request (files-api.md §15, SHOULD); null when the router does not offer it (403/404). */
export async function loadApproveDetails(id: string): Promise<ApproveDetails | null> {
  let purpose: string;
  let deviceId: string;
  let expiresAt: number;
  try {
    ({ purpose, deviceId, expiresAt } = await authApi.adminTokenRequest(id));
  } catch (e) {
    if (isApiError(e, "not_found", "forbidden")) return null;
    throw e;
  }
  const devices = await statusApi.devices().then(
    (r) => r.devices,
    () => [],
  );
  return { purpose, device: devices.find((d) => d.deviceId === deviceId)?.name ?? deviceId, expiresAt };
}

function RequestDetails({ d }: { d: ApproveDetails }) {
  const now = serverClock.now();
  return (
    <dl class="kv" aria-label="Request details" style={{ marginBottom: "12px" }}>
      <dt>Command</dt>
      <dd>
        <RemoteText text={d.purpose} />
      </dd>
      <dt>From</dt>
      <dd>
        <RemoteText text={d.device} />
      </dd>
      <dt>Expires</dt>
      <dd>{d.expiresAt > now ? relativeTime(d.expiresAt, now) : "expired"}</dd>
    </dl>
  );
}

export function ApproveScreen() {
  const id = parseApproveId(location.hash);
  // Without the details (an older router, or the read failed) the screen still works with the code alone.
  const details = useAsync(() => (id ? loadApproveDetails(id).catch(() => null) : Promise.resolve(null)), [id]);
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState<"approve" | "deny" | null>(null);
  const [message, setMessage] = useState<string | null>(null);
  const [outcome, setOutcome] = useState<Outcome>(null);
  const normalized = normalizeUserCode(code);

  const fail = (e: unknown) => {
    if (e instanceof StepUpCancelled) return setMessage("Passkey confirmation was cancelled.");
    if (isApiError(e, "code_invalid")) return setMessage("That code does not match this request. Check the code in your terminal.");
    if (isApiError(e, "expired")) return setMessage("This request has expired. Run the command again on your laptop.");
    if (isApiError(e, "not_found")) return setMessage("This request does not exist.");
    if (isApiError(e, "invalid_state")) return setMessage("This request was already answered.");
    if (isApiError(e, "rate_limited")) return setMessage("Too many wrong codes. Wait a few minutes.");
    setMessage(describeError(e));
  };

  const approve = async () => {
    if (!id || !normalized) return;
    setBusy("approve");
    setMessage(null);
    try {
      await withStepUp(() => authApi.approveAdminToken(id, normalized), { reason: "Approve the command-line request" });
      setOutcome({ kind: "approved" });
    } catch (e) {
      fail(e);
    } finally {
      setBusy(null);
    }
  };

  const deny = async () => {
    if (!id) return;
    setBusy("deny");
    setMessage(null);
    try {
      await authApi.denyAdminToken(id);
      setOutcome({ kind: "denied" });
    } catch (e) {
      fail(e);
    } finally {
      setBusy(null);
    }
  };

  return (
    <main class="screen">
      <TopBar title="Approve laptop request" />
      <div class="content">
        <div class="center-col">
          {!id ? (
            <div class="banner error" role="alert">
              This approval link is not valid. Open the exact link your terminal printed.
            </div>
          ) : outcome ? (
            <div class={outcome.kind === "approved" ? "banner info" : "banner"} role="status">
              <strong>{outcome.kind === "approved" ? "Approved." : "Denied."}</strong>{" "}
              {outcome.kind === "approved" ? "Return to your terminal; the command continues on its own." : "The command on your laptop will stop."}
              <div class="actions">
                <a class="btn small" href="/#/">
                  Open Lunafold
                </a>
              </div>
            </div>
          ) : (
            <>
              <div class="card">
                <p style={{ marginTop: 0 }}>
                  A <code>lunafold</code> command on your laptop asks for owner rights for a short time. Approve only if you just ran it.
                </p>
                {details.data ? <RequestDetails d={details.data} /> : null}
                <label class="field">
                  <span>Code shown in your terminal</span>
                  <input
                    value={code}
                    onInput={(e) => setCode(e.currentTarget.value)}
                    placeholder="ABCD-EFGH"
                    autoCapitalize="characters"
                    autoComplete="one-time-code"
                    spellcheck={false}
                    inputMode="text"
                    maxLength={11}
                  />
                  <div class="hint">8 letters and digits. Approving asks for your passkey.</div>
                </label>
                <div class="row-actions">
                  <button class="btn primary" onClick={() => void approve()} disabled={!normalized || busy !== null}>
                    {busy === "approve" ? <Spinner label="Approving" /> : <Icon name="check" size={18} />}
                    Approve
                  </button>
                  <button class="btn danger" onClick={() => void deny()} disabled={busy !== null}>
                    {busy === "deny" ? <Spinner label="Denying" /> : null}
                    Deny
                  </button>
                </div>
              </div>
              {message ? (
                <div class="banner error" role="alert">
                  {message}
                </div>
              ) : null}
            </>
          )}
        </div>
      </div>
    </main>
  );
}
