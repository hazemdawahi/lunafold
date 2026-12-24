import { useMachines } from "../../state/machines.ts";
import { needsOf, twoVersions, useNeeds } from "../../state/needs.ts";
import { useStore } from "../../state/store.ts";
import { EMPTY, WORKSPACE } from "../../state/words.ts";
import { useNow } from "../hooks.ts";
import { AnswerLink } from "../shared/Ask.tsx";
import { SlowLine } from "../shared/Lines.tsx";
import { Page } from "../shared/Page.tsx";
import { MoonFrame } from "./MoonFrame.tsx";
import { NeedsPanel, useWordsOf } from "./needs.tsx";
import { SkeletonAsk } from "./skeletons.tsx";

const TITLE = "Needs you";
const FILES_TITLE = "Changed on two machines";

/** Everything that needs the owner, on one panel. `filesOnly` has every file that two machines changed at once. */
export function NeedsScreen({ filesOnly }: { filesOnly: boolean }) {
  const { needs, count, loading, copiesKnown } = useNeeds();
  const copies = useStore(twoVersions, (s) => s.byNs);
  const machines = useMachines();
  const now = useNow();
  const files = Object.entries(copies).flatMap(([ns, list]) => list.flatMap((copy) => needsOf({ sessions: {}, requests: [], details: {}, machines: [], guards: [], warnings: [], adds: [], copies: { [ns]: [copy] } })));
  const shown = filesOnly ? files : needs;
  useWordsOf(loading ? [] : shown);
  const coming = loading || (shown.length === 0 && (filesOnly ? !copiesKnown : count > 0));
  if (!coming && shown.length === 0) {
    // Nothing is left: one line with the moon, and the way back to the workspace.
    return (
      <MoonFrame slot="needs-screen" line={EMPTY.needs} backHref="#/">
        <AnswerLink look="main" href="#/" className="relative z-[1] mt-7 ml-1 md:ml-0">
          {WORKSPACE}
        </AnswerLink>
      </MoonFrame>
    );
  }
  return (
    <Page slot="needs-screen" title={filesOnly ? FILES_TITLE : TITLE} backHref="#/">
      {coming ? (
        <>
          <SlowLine active />
          <SkeletonAsk count={filesOnly ? 1 : Math.max(1, count)} />
        </>
      ) : (
        <NeedsPanel needs={shown} count={shown.length} machines={machines} now={now} />
      )}
    </Page>
  );
}
