import { useEffect, useState } from "react";
import { Cloud, Folder } from "lucide-react";
import type { DeploymentStatus } from "../../contract.ts";
import { formatStored } from "../../lib/format.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app, askStored } from "../../state/app.ts";
import { useHubRoom } from "../../state/hubRoom.ts";
import { useMachines } from "../../state/machines.ts";
import { KEEP_FIELDS } from "../../state/settings.ts";
import { useStore } from "../../state/store.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { useNow } from "../hooks.ts";
import { href } from "../router.ts";
import { SlowLine } from "../shared/Lines.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { Notices } from "../shared/Notices.tsx";
import { Page } from "../shared/Page.tsx";
import { AddStorageSheet } from "../home/StorageCard.tsx";
import { Disc, QUIET_TEXT, Rack, RackRow, useRowPage, WordButton } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { SkeletonValue } from "../shared/Skeletons.tsx";
import { FactGrid } from "./FactGrid.tsx";
import { barOf, filesWords, historyLine, hubFacts, roomLine, storedOf, storedWords } from "./hub.ts";
import { NumbersComing, SettingsForm } from "./SettingsForm.tsx";
import { HubComing, PARTS, SLOW } from "./waiting.tsx";
import { Progress } from "@/components/ui/progress";
import { cn } from "@/lib/utils";

/** What goes on with its room, a line each and none of it a warning: the move, what waits, what stays on his computers. */
function RoomLines({ status }: { status: DeploymentStatus }) {
  const room = useHubRoom();
  const from = useMachines().find((m) => m.id === status.storage?.waiting?.deviceId);
  const line = roomLine(room, useNow(), undefined, from && from.state !== "online" ? escapeRemote(from.name) : undefined);
  const gave = historyLine(status);
  const [adding, setAdding] = useState(false);
  if (!line && !gave) return null;
  return (
    <div data-slot="hub-room" className="-mt-4 flex flex-col gap-1 type-read">
      {line ? (
        <div className="flex min-h-11 items-center justify-between gap-4 md:min-h-10">
          <p className="min-w-0">{line}</p>
          {(room.show === "ask" || room.show === "kept") && room.more === "add" ? (
            <WordButton tone="main" onClick={() => setAdding(true)}>
              Add storage
            </WordButton>
          ) : null}
        </div>
      ) : null}
      {gave ? <p className={QUIET_TEXT}>{gave}</p> : null}
      {adding ? <AddStorageSheet onClose={() => setAdding(false)} /> : null}
    </div>
  );
}

/** All of its page under the title. */
function Whole({ status }: { status: DeploymentStatus }) {
  // The copy of last time has no numbers of the owner's in it: they come with the hub's answer.
  const stale = useStore(app, (s) => s.stale);
  const [late] = useState(stale);
  const warnings = usePlacedWarnings(useNow()).filter((w) => w.place.at === "hub");
  const stored = storedOf(status);
  const words = storedWords(status);
  return (
    <>
      <section data-slot="hub-card" aria-label="Storage" className="flex items-center gap-4">
        <Disc icon={Cloud} className="size-14 [&>svg]:size-6" />
        <div className="min-w-0 flex-1">
          <div className="type-title tabular-nums">
            <Loaded loading={stale} skeleton={<SkeletonValue className="h-4 w-36" />}>
              <span>{words}</span>
            </Loaded>
          </div>
          <Progress
            aria-label="Storage used"
            aria-valuetext={words}
            value={barOf(stored)}
            className={cn("mt-2 h-1.5 [&>[data-slot=progress-indicator]]:rounded-full", stored.limit > 0 && stored.used > stored.limit && "[&>[data-slot=progress-indicator]]:bg-destructive")}
          />
        </div>
      </section>
      <RoomLines status={status} />
      <Notices warnings={warnings} />
      <FactGrid facts={hubFacts(status, stale)} />
      <Section title={status.spaces.length === 1 ? "Your folder" : "Your folders"} slot="hub-folders">
        <Rack className="-my-1">
          {status.spaces.map((s) => (
            <RackRow key={s.spaceId} slot="folder-row" part={s.spaceId} icon={Folder} name={<RemoteText text={s.name} />} line={`${filesWords(s.trackedFiles)}, ${formatStored(s.totalBytes)}`} href={href(["files", s.spaceId])} />
          ))}
        </Rack>
      </Section>
      <Section title="What it keeps" slot="hub-settings" className="gap-4">
        {stale ? <NumbersComing fields={KEEP_FIELDS} /> : <SettingsForm settings={status.settings} storage={status.storage} late={late} />}
        <SlowLine active={stale} className={SLOW} />
      </Section>
    </>
  );
}

/** The hub: what it holds, by folder, how much and how long it keeps it, and what works by itself. */
export function HubPage() {
  const status = useStore(app, (s) => s.status);
  useRowPage(href(["machines", "hub"]));
  useEffect(askStored, []);
  return (
    <Page slot="hub-page" title="Your hub" backHref="#/machines">
      <Loaded loading={!status} skeleton={<HubComing />} className={PARTS}>
        {status ? <Whole status={status} /> : null}
      </Loaded>
      <SlowLine active={!status} className={SLOW} />
    </Page>
  );
}
