import { D } from "../../contract.ts";
import { countWords } from "../../state/syncAlert.ts";
import type { LoneFile } from "../../state/syncWords.ts";
import { Sentence } from "./Lines.tsx";
import { QUIET_TEXT } from "./RackWaiting.tsx";
import { Section } from "./Section.tsx";
import { Waiting } from "./Skeletons.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

/** Beside "In sync." of the page, and not "Files": a project has a tab of that name. */
const TITLE = "Not in sync";

/**
 * What is not everywhere, on a machine's page and on a project's. One quiet line for each file that is only on one
 * machine (state/syncWords.ts), a few of them, then how many more there are. `held` is what waits for an answer on Home.
 * `coming`: so many there were at the last look, and the hub has not said yet what they are.
 */
export function LoneFiles({ files, more = 0, held = null, coming = 0 }: { files: readonly LoneFile[]; more?: number; held?: string | null; coming?: number }) {
  if (coming > 0) return <ComingFiles n={coming} />;
  if (files.length === 0 && !held) return null;
  const shown = files.slice(0, D.webMachineFilesMax);
  const rest = files.length - shown.length + more;
  const line = cn(QUIET_TEXT, "[overflow-wrap:anywhere]");
  return (
    <Section title={TITLE} slot="lone-files">
      <ul role="list" className="flex min-w-0 flex-col gap-1.5">
        {shown.map((f) => (
          <li key={f.key} data-slot="lone-file" className={line}>
            <Sentence text={f.line} />
          </li>
        ))}
        {rest > 0 ? <li className={line}>And {countWords(rest)} more.</li> : null}
        {held ? <li className={line}>{held}</li> : null}
      </ul>
    </Section>
  );
}

/** Their lines on their way: as high as a line is with a name of usual length, two rows on a phone. */
function ComingFiles({ n }: { n: number }) {
  return (
    <Section title={TITLE}>
      <Waiting className={cn(QUIET_TEXT, "flex flex-col gap-1.5")}>
        {Array.from({ length: Math.min(n, D.webMachineFilesMax) }, (_, i) => (
          <div key={i} className="flex h-[2lh] items-center md:h-[1lh]">
            <Skeleton className="h-3 w-4/5 md:w-2/5" />
          </div>
        ))}
        {n > D.webMachineFilesMax ? <div className="h-[1lh]" /> : null}
      </Waiting>
    </Section>
  );
}
