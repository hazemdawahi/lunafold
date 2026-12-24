import type { ReactNode } from "react";
import { RemoteText } from "../../render/remoteText.tsx";
import { BONE } from "../shared/RackWaiting.tsx";
import type { Fact } from "./facts.ts";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

/** The ground of the bar (ui/shared/Bar.tsx), for more values than a bar has room for: two in a row on a phone, four from 672 px. */
export const FACTS = "grid grid-cols-2 gap-x-4 gap-y-4 rounded-2xl border bg-(--bar) px-4 py-3.5 @2xl/page:grid-cols-4";

/** What is known of a machine or of the hub: a small word above, its value below. A value the hub has not said yet keeps its place. */
export function FactGrid({ facts }: { facts: readonly Fact[] }) {
  if (facts.length === 0) return null;
  return (
    <dl data-slot="facts" className={FACTS}>
      {facts.map((f) => (
        <FactCell key={f.label} label={f.label} wide={f.wide}>
          {f.value === null ? (
            // In a line as high as the value's own.
            <span aria-hidden="true" className="flex h-(--type-row-line) items-center">
              <Skeleton className={cn(BONE, "h-3 w-20 appear-late")} />
            </span>
          ) : (
            <RemoteText text={f.value} />
          )}
        </FactCell>
      ))}
    </dl>
  );
}

function FactCell({ label, wide = false, children }: { label: string; wide?: boolean; children: ReactNode }) {
  return (
    <div className={cn("min-w-0", wide && "col-span-2")}>
      <dt className="type-label text-muted-foreground">{label}</dt>
      <dd className="mt-px type-row font-semibold [overflow-wrap:anywhere]">{children}</dd>
    </div>
  );
}
