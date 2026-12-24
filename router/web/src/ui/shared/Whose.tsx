import type { Entry } from "../../contract.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { cn } from "@/lib/utils";

// Two versions of a file that were written at once (files-api.md §8.7), told apart by the machine each is from: on Home's
// card (home/NeedItem.tsx) and on the file's page (files/TwoVersions.tsx).

/** Who wrote a version: a copy says it of itself. */
export const writer = (e: Entry): string => e.conflictOf?.deviceName ?? e.deviceName;
export const writtenAt = (e: Entry): number => e.conflictOf?.at ?? e.committedAt;

/** "Studio MacBook’s"; where the same machine wrote `other` too the time says which one it is. */
export function Whose({ of, other }: { of: Entry; other: Entry }) {
  if (writer(of) === writer(other)) return `the one from ${new Date(writtenAt(of)).toLocaleString([], { dateStyle: "medium", timeStyle: "medium" })}`;
  // On one line, unless it is as long as a line is: "build-box" is not cut at its hyphen.
  const name = writer(of);
  return (
    <span className={cn(name.length <= 24 && "whitespace-nowrap")}>
      <RemoteText text={name} />
      ’s
    </span>
  );
}
