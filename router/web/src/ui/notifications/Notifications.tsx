import { useEffect, useState } from "react";
import { BellRing, Share, SquarePlus, X } from "lucide-react";
import { D, type PushTestResult } from "../../contract.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { closeCard, handheld, installed, look, offersToRing, push, remove, sendTest, setSwitch, turnOff, turnOn, type Here } from "../../state/push.ts";
import { useStore } from "../../state/store.ts";
import { ActionButton, Button, Checkbox, reportError } from "../kit.tsx";
import { browserIcon } from "../more/browserIcon.ts";
import { browserLabel } from "../more/userAgent.ts";
import { Chip } from "../shared/Chip.tsx";
import { Failed } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow, WordButton } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { Waiting } from "../shared/Skeletons.tsx";
import { PANEL } from "../shared/Ground.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// Notifications (push.md §8), in two parts: NotificationSettings, a group of Settings, and PhoneCard, a card on Home,
// which loads it only where it has something to say. What they do is in state/push.ts.

const NOTE = QUIET_TEXT;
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
      <p>{silent ? "Nothing rings while both boxes below are empty." : `This ${thisDevice()} gets notifications.`}</p>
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

/** Until this browser has looked: the line and the button that most of them will have. */
export function NotificationsWaiting() {
  return (
    <Waiting className="flex flex-col gap-3">
      <Skeleton className="my-1 h-3 w-4/5 rounded-full bg-(--bone)" />
      <Skeleton className="h-12 w-full rounded-full bg-(--bone) md:h-10 md:w-56" />
    </Waiting>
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
    <Section title="Notifications" slot="notifications" aside={here === "on" && !silent ? <Chip tone="green">On</Chip> : null} className="gap-3 type-read">
      {here === "on" ? <ThisBrowser silent={silent} /> : here ? <NextStep here={here} /> : error ? null : <NotificationsWaiting />}
      {status && status.addresses.length > 0 ? (
        <div role="group" aria-labelledby="push-switches" className="mt-1 flex flex-col gap-2">
          <h3 id="push-switches" className={NOTE}>
            On every device
          </h3>
          <Switch which="waits" on={status.waits} label="When a session needs me" hint="A question, a permission, a plan, a sign-in, a failure, or a computer that fell asleep." />
          <Switch which="finished" on={status.finished} label="When a long job ends" hint={`A reply that took more than ${D.notifyLongReplyMs / 60_000} minutes.`} />
        </div>
      ) : null}
      {others.length > 0 ? (
        <div className="mt-1 flex flex-col">
          <h3 className={NOTE}>Other browsers that ring</h3>
          <Rack>
            {others.map((a) => (
              <RackRow
                key={a.pushId}
                slot="push-browser"
                part={a.pushId}
                icon={browserIcon(a.userAgent)}
                name={browserLabel(a.userAgent) ?? <RemoteText text={a.userAgent || "Unknown browser"} />}
                line={a.refused ? "Its last notification was refused. Open Lunafold there once." : `Opened ${relativeTime(a.seenAt)}`}
                action={<WordButton onClick={() => remove(a.pushId, true)}>Remove</WordButton>}
              />
            ))}
          </Rack>
        </div>
      ) : null}
      <Failed error={error} onRetry={() => void look()} />
    </Section>
  );
}

/** For the first screen: a phone that does not ring says so once, when something rang (push.md §8). */
export function PhoneCard() {
  const state = useStore(push, (s) => s);
  const { here } = state;
  const device = handheld();
  if (!offersToRing(state) || !here || here === "on") return null;
  return (
    <section aria-labelledby="phone-card" data-slot="phone-card" className={cn(PANEL, "flex flex-col gap-2 px-5 pt-4 pb-5 type-read @2xl/page:px-7")}>
      <div className="flex items-center gap-2.5">
        <BellRing aria-hidden="true" className="size-5 shrink-0 text-brand-text" />
        <h2 id="phone-card" className="min-w-0 flex-1 type-title">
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
