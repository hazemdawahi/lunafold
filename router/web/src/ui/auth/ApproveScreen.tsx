import { useState } from "react";
import { Check } from "lucide-react";
import { describeError, isApiError } from "../../api/errors.ts";
import { authApi, statusApi } from "../../api/routes.ts";
import { normalizeUserCode, parseApproveId } from "../../auth/links.ts";
import { StepUpCancelled, withStepUp } from "../../auth/stepUp.ts";
import { serverClock } from "../../lib/clock.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { Button, buttonClass, Field, Input, Notice, Spinner, useAsync } from "../kit.tsx";
import { AuthHeader, AuthLayout } from "./AuthLayout.tsx";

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
    <dl aria-label="Request details" className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 rounded-2xl border bg-muted/60 px-4 py-3 text-sm leading-5 [&_dd]:[overflow-wrap:anywhere] [&_dt]:text-muted-foreground">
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
    if (!id || !normalized || busy) return;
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
    if (!id || busy) return;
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
    <AuthLayout>
      <AuthHeader title="Approve laptop request" logo={48} />
      {!id ? (
        <Notice tone="error" role="alert">
          This approval link is not valid. Open the exact link your terminal printed.
        </Notice>
      ) : outcome ? (
        <Notice tone={outcome.kind === "approved" ? "info" : "warn"} role="status">
          <strong className="font-semibold">{outcome.kind === "approved" ? "Approved." : "Denied."}</strong>{" "}
          {outcome.kind === "approved" ? "Return to your terminal; the command continues on its own." : "The command on your laptop will stop."}
          <div className="mt-2.5">
            <a className={buttonClass({ variant: "outline", size: "sm" })} href="/#/">
              Open Lunafold
            </a>
          </div>
        </Notice>
      ) : (
        <>
          <p className="text-center text-[15px] leading-6 text-balance [&_code]:rounded-md [&_code]:bg-muted [&_code]:px-1.5 [&_code]:py-0.5 [&_code]:font-mono [&_code]:text-[13px] [&_code]:whitespace-nowrap">
            A <code>lunafold</code> command on your laptop asks for owner rights for a short time. Approve only if you just ran it.
          </p>
          {details.data ? <RequestDetails d={details.data} /> : null}
          <Field label="Code shown in your terminal" hint="8 letters and digits. Approving asks for your passkey.">
            <Input
              value={code}
              onChange={(e) => setCode(e.currentTarget.value)}
              placeholder="ABCD-EFGH"
              autoCapitalize="characters"
              autoComplete="one-time-code"
              spellCheck={false}
              inputMode="text"
              maxLength={11}
              className="font-mono tracking-[0.12em] md:text-base"
            />
          </Field>
          <div className="grid grid-cols-2 gap-2">
            <Button onClick={() => void approve()} busy={busy === "approve"} disabled={!normalized || busy === "deny"}>
              {busy === "approve" ? <Spinner label="Approving" /> : <Check aria-hidden="true" className="size-[18px]" />}
              Approve
            </Button>
            <Button variant="danger" onClick={() => void deny()} busy={busy === "deny"} disabled={busy === "approve"}>
              {busy === "deny" ? <Spinner label="Denying" /> : null}
              Deny
            </Button>
          </div>
          {message ? (
            <Notice tone="error" role="alert">
              {message}
            </Notice>
          ) : null}
        </>
      )}
    </AuthLayout>
  );
}
