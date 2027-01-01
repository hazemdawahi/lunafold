import { Fragment, useState } from "react";
import { describeError, isApiError } from "../../api/errors.ts";
import { authApi, statusApi } from "../../api/routes.ts";
import { normalizeUserCode, parseApproveId } from "../../auth/links.ts";
import { unlockName } from "../../auth/unlock.ts";
import { StepUpCancelled, withStepUp } from "../../auth/stepUp.ts";
import { serverClock } from "../../lib/clock.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useHasList } from "../../state/list.ts";
import { Button, buttonClass, Field, Input, Notice, Spinner } from "../kit.tsx";
import { JoinAsks } from "../more/CopyLine.tsx";
import { useAsync } from "../useAsync.ts";
import { AuthHeader, AuthLayout, AuthPanel } from "./AuthLayout.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// Admin-token approval (auth.md §4.1): the page shows what the request is for (purpose, device, expiry) when the router
// lets the web read it, and the owner compares the code printed by the CLI by typing it; the router never shows the
// code to the web, so a matching code is the comparison.

type Outcome = { kind: "approved" | "denied" } | null;

export interface ApproveDetails {
  purpose: string;
  /** The requesting computer's name, or its id when the device list does not have it. */
  device: string;
  expiresAt: number;
}

/**
 * The web read of the request (files-api.md §15, SHOULD); null when the router does not offer it (403/404), and "list" from one with
 * a list of machines, where a computer needs no approval of the page any more.
 */
export async function loadApproveDetails(id: string): Promise<ApproveDetails | "list" | null> {
  let purpose: string;
  let deviceId: string;
  let expiresAt: number;
  try {
    ({ purpose, deviceId, expiresAt } = await authApi.adminTokenRequest(id));
  } catch (e) {
    if (isApiError(e, "forbidden") && e.details.reason === "list") return "list";
    if (isApiError(e, "not_found", "forbidden")) return null;
    throw e;
  }
  const devices = await statusApi.devices().then(
    (r) => r.devices,
    () => [],
  );
  return { purpose, device: devices.find((d) => d.deviceId === deviceId)?.name ?? deviceId, expiresAt };
}

const DETAILS = "grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 rounded-2xl bg-(--bar) px-4 py-3 type-quiet shadow-[inset_0_0_0_1px_var(--border)]";

/** What the request says is on its way: its box is there, so that the field under it stays where it is. */
function DetailsWaiting() {
  return (
    <div data-slot="skeleton-region" aria-hidden="true" className={DETAILS}>
      {["w-40", "w-28", "w-16"].map((width) => (
        <Fragment key={width}>
          <span className="flex h-(--type-quiet-line) w-16 items-center">
            <Skeleton className="h-3 w-full opacity-70" />
          </span>
          <span className="flex h-(--type-quiet-line) items-center">
            <Skeleton className={cn("h-3", width)} />
          </span>
        </Fragment>
      ))}
    </div>
  );
}

function RequestDetails({ d }: { d: ApproveDetails }) {
  const now = serverClock.now();
  return (
    <dl aria-label="Request details" className={cn(DETAILS, "[&_dd]:[overflow-wrap:anywhere] [&_dt]:text-muted-foreground")}>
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

/** A link of an earlier version, at a hub with a list of machines (auth.md §13.2): nothing is approved here any more. */
function OnAComputer() {
  return (
    <AuthLayout tall>
      <AuthHeader title="Nothing to approve here">Your computers give the yes now.</AuthHeader>
      <AuthPanel>
        <JoinAsks />
        <a className={buttonClass({ variant: "outline" })} href="/#/">
          Open Lunafold
        </a>
      </AuthPanel>
    </AuthLayout>
  );
}

export function ApproveScreen() {
  const id = parseApproveId(location.hash);
  // Without the details (an older router, or the read failed) the screen still works with the code alone.
  const details = useAsync(() => (id ? loadApproveDetails(id).catch(() => null) : Promise.resolve(null)), [id]);
  const listed = useHasList();
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState<"approve" | "deny" | null>(null);
  const [message, setMessage] = useState<string | null>(null);
  const [outcome, setOutcome] = useState<Outcome>(null);
  const normalized = normalizeUserCode(code);

  const fail = (e: unknown) => {
    if (e instanceof StepUpCancelled) return setMessage("Not approved: the unlock was cancelled.");
    if (isApiError(e, "code_invalid")) return setMessage("That code does not match this request. Check the code in your terminal.");
    if (isApiError(e, "expired")) return setMessage("This request has expired. Run the command again on your computer.");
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

  if (listed || details.data === "list") return <OnAComputer />;
  return (
    <AuthLayout tall>
      <AuthHeader title="Approve this command">
        A <code className="font-mono text-[0.92em] font-medium whitespace-nowrap">lunafold</code> command on your computer asks for owner rights for a short time. Approve only if you just ran it.
      </AuthHeader>
      {!id ? (
        <Notice role="alert" className="relative z-[1] bg-(--panel)">
          This approval link is not valid. Open the exact link your terminal printed.
        </Notice>
      ) : outcome ? (
        <AuthPanel>
          <p role="status" className="type-read">
            <strong className="font-semibold">{outcome.kind === "approved" ? "Approved." : "Denied."}</strong>{" "}
            {outcome.kind === "approved" ? "Return to your terminal: the command goes on by itself." : "The command on your computer will stop."}
          </p>
          <a className={buttonClass({ variant: "outline" })} href="/#/">
            Open Lunafold
          </a>
        </AuthPanel>
      ) : (
        <AuthPanel>
          {details.data ? <RequestDetails d={details.data} /> : details.loading ? <DetailsWaiting /> : null}
          <Field label="Code shown in your terminal" hint={`8 letters and digits. Approving asks for ${unlockName()}.`}>
            <Input
              value={code}
              onChange={(e) => setCode(e.currentTarget.value)}
              placeholder="ABCD-EFGH"
              autoCapitalize="characters"
              autoComplete="one-time-code"
              spellCheck={false}
              inputMode="text"
              maxLength={11}
              className="font-mono tracking-[0.12em]"
            />
          </Field>
          <div className="grid grid-cols-2 gap-2.5">
            <Button onClick={() => void approve()} busy={busy === "approve"} disabled={!normalized || busy === "deny"}>
              {busy === "approve" ? <Spinner label="Approving" /> : null}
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
        </AuthPanel>
      )}
    </AuthLayout>
  );
}
