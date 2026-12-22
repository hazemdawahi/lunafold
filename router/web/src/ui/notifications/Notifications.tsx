import { useEffect, useState } from "react";
import { BellRing, Share, SquarePlus, X } from "lucide-react";
import { D, type PushTestResult } from "../../contract.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { closeCard, handheld, installed, look, push, remove, sendTest, setSwitch, turnOff, turnOn, type Here } from "../../state/push.ts";
import { useStore } from "../../state/store.ts";
import { ActionButton, Button, Checkbox, reportError, Spinner } from "../kit.tsx";
import { Failed, Panel, SMALL } from "../more/page.tsx";
import { browserLabel } from "../more/userAgent.ts";
import { Chip } from "../sessions/SessionChip.tsx";

// Notifications (push.md §8), in two parts that any screen can take: NotificationSettings, a card for Settings, and
// PhoneCard, one card for the first screen. What they do is in state/push.ts.

const NOTE = "text-[13px] leading-5 text-muted-foreground";
const ICON = "inline size-4 align-[-3px]";

/** "iPhone", or "browser" on a computer. */
const thisDevice = () => handheld() ?? "browser";

/** Where the owner takes back a no, in the words of the system. */
function whereToAllow(): string {
  const device = handheld();
  if (device === "iPhone" || device === "iPad") return `On this ${device}, open Settings, then Notifications, then Lunafold.`;
  if (device) return installed() ? "In the settings of your device, open Apps, then Lunafold, then Notifications." : "In the browser's menu, open Site controls, then Permissions, then Notifications.";
  if (browserLabel(navigator.userAgent)?.startsWith("Safari")) return "In Safari's menu, open Settings, then Websites, then Notifications.";
  return "Click the icon beside the address and allow notifications there.";
}

/** The one thing that is missing before this browser rings. */
function NextStep({ here }: { here: Exclude<Here, "on"> }) {
  switch (here) {
    case "off":
      return (
        <>
          <p>Lunafold rings when a session needs you or a long job ends.</p>
          <ActionButton variant="default" className="sm:self-start" onClick={async () => (await turnOn()) && toast(`This ${thisDevice()} rings now.`, "success")}>
            <BellRing aria-hidden="true" className="size-[18px]" />
            Turn on notifications
          </ActionButton>
        </>
      );
    case "home_screen":
      return (
        <>
          <p>An {handheld()} rings only from the Home Screen.</p>
          <ol className="flex list-decimal flex-col gap-1.5 pl-5">
            <li>
              Tap Share <Share aria-hidden="true" className={ICON} />, then Add to Home Screen <SquarePlus aria-hidden="true" className={ICON} />. Share can be behind the three dots.
            </li>
            <li>Open Lunafold from your Home Screen, sign in, and turn on notifications there.</li>
          </ol>
        </>
      );
    case "blocked":
      return <p>Notifications are blocked here. {whereToAllow()}</p>;
    case "unsupported":
      return <p>This browser cannot show notifications.</p>;
  }
}

// A test that did not get through was sent once more by itself (state/push.ts): nothing here is the owner's to repair.
const FAILED = "The test did not get through. Try again in a minute.";
const TEST_SAYS: Record<PushTestResult, () => string> = {
  sent: () => `Sent. Nothing there? Check Focus or Do Not Disturb, then the notification settings of ${installed() ? "Lunafold" : "this browser"}.`,
  gone: () => FAILED,
  refused: () => FAILED,
  unreachable: () => "The push service did not answer. Try again in a minute.",
};

function ThisBrowser({ silent }: { silent: boolean }) {
  const [test, setTest] = useState<PushTestResult | null>(null);
  return (
    <>
      <p>{silent ? "Nothing rings while both switches are off." : `This ${thisDevice()} gets notifications.`}</p>
      <div className="flex flex-wrap gap-2">
        <ActionButton variant="outline" onClick={async () => setTest(await sendTest())}>
          Send a test
        </ActionButton>
        <ActionButton variant="ghost" onClick={turnOff}>
          Turn off
        </ActionButton>
      </div>
      <p role="status" className={test ? NOTE : "sr-only"}>
        {test ? TEST_SAYS[test]() : null}
      </p>
    </>
  );
}

function Switch({ which, on, label, hint }: { which: "waits" | "finished"; on: boolean; label: string; hint: string }) {
  return (
    <Checkbox checked={on} onChange={(e) => void setSwitch(which, e.currentTarget.checked).catch(reportError)}>
      <span className="block font-medium">{label}</span>
      <span className={NOTE}>{hint}</span>
    </Checkbox>
  );
}

/** For Settings: this browser, what rings, and the other browsers that do. */
export function NotificationSettings() {
  const { here, status, error, pushId } = useStore(push, (s) => s);
  useEffect(() => void look(), []);
  const others = (status?.addresses ?? []).filter((a) => a.pushId !== pushId);
  // Both switches off: nothing rings, whatever this browser allows.
  const silent = status !== null && !status.waits && !status.finished;
  return (
    <Panel title="Notifications" data-slot="notifications" aside={here === "on" && !silent ? <Chip tone="green">On</Chip> : null} className="gap-3 text-[15px] leading-6 sm:text-sm">
      {here === "on" ? <ThisBrowser silent={silent} /> : here ? <NextStep here={here} /> : error ? null : <Spinner />}
      {status && status.addresses.length > 0 ? (
        <div role="group" aria-labelledby="push-switches" className="flex flex-col gap-2 border-t pt-3">
          <h3 id="push-switches" className={NOTE}>
            On every device
          </h3>
          <Switch which="waits" on={status.waits} label="When a session needs me" hint="A question, a permission, a plan, a sign-in, a failure, or a computer that fell asleep." />
          <Switch which="finished" on={status.finished} label="When a long job ends" hint={`A reply that took more than ${D.notifyLongReplyMs / 60_000} minutes.`} />
        </div>
      ) : null}
      {others.length > 0 ? (
        <div className="flex flex-col gap-2.5 border-t pt-3">
          <h3 className={NOTE}>Other browsers that ring</h3>
          <ul role="list" className="flex flex-col gap-2.5">
            {others.map((a) => (
              <li key={a.pushId} className="flex items-center gap-3">
                <div className="min-w-0 flex-1">
                  <div className="truncate font-medium">{browserLabel(a.userAgent) ?? <RemoteText text={a.userAgent || "Unknown browser"} />}</div>
                  <div className={NOTE}>{a.refused ? "Its last notification was refused. Open Lunafold there once." : `opened ${relativeTime(a.seenAt)}`}</div>
                </div>
                <ActionButton variant="danger" size="sm" className={SMALL} onClick={() => remove(a.pushId, true)}>
                  Remove
                </ActionButton>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      <Failed error={error} onRetry={() => void look()} />
    </Panel>
  );
}

/** For the first screen: a phone that does not ring says so once, when something rang (push.md §8). */
export function PhoneCard() {
  const { here, status, cardClosed } = useStore(push, (s) => s);
  const device = handheld();
  if (!device || !status?.last || cardClosed || !here || here === "on" || here === "unsupported") return null;
  // The owner turned both switches off: nothing rings anywhere, and that is what he asked for.
  if (!status.waits && !status.finished) return null;
  // A tab beside the app on the Home Screen, which rings.
  if (here === "home_screen" && status.addresses.some((a) => a.userAgent.includes(device))) return null;
  return (
    <section aria-labelledby="phone-card" data-slot="phone-card" className="flex flex-col gap-2 rounded-2xl border border-brand-violet/30 bg-brand-violet/[0.07] p-3.5 text-[15px] leading-6 sm:text-sm dark:border-brand-lilac/30 dark:bg-brand-violet/[0.14]">
      <div className="flex items-center gap-2.5">
        <BellRing aria-hidden="true" className="size-5 shrink-0 text-brand-violet-deep dark:text-[#c3b4ff]" />
        <h2 id="phone-card" className="min-w-0 flex-1 font-semibold">
          This {device} does not ring yet
        </h2>
        <Button variant="ghost" size="icon-lg" aria-label="Close" className="-my-2 -mr-2 max-md:size-11" onClick={closeCard}>
          <X className="size-5" />
        </Button>
      </div>
      <NextStep here={here} />
    </section>
  );
}
