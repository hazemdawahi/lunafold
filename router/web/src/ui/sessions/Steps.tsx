import { memo, useState } from "react";
import { Bot, ChevronRight, FileText, FolderInput, Globe, ListChecks, MessageCircleQuestion, Pencil, Search, Terminal, Trash2, Wrench, type LucideIcon } from "lucide-react";
import { RemoteText } from "../../render/remoteText.tsx";
import type { Steps } from "../../state/passages.ts";
import { diffOfPiece, stepOf, stepWords, type Step } from "../../state/steps.ts";
import { part } from "../shell/part.tsx";
import { useDisplay } from "./content.tsx";
import { useHere } from "./context.ts";
import { DiffView, Sums } from "./Diff.tsx";
import { Picture } from "./Picture.tsx";

// What the agent did between two messages: one quiet line for each run of the same kind, with its sign, and the one that
// goes on right now in its words. It opens to every call with all it said (StepDetails.tsx, a download of its own). A
// small change to one file stands open by itself, and so do the pictures a step made.

export const StepDetails = part(() => import("./StepDetails.tsx"), (m) => m.StepDetails, () => null);

const ICON: Record<string, LucideIcon> = { read: FileText, search: Search, fetch: Globe, web: Globe, edit: Pencil, delete: Trash2, move: FolderInput, execute: Terminal, think: Bot };
/** The agent's own tools have the sign of what they are about, by the field that says it (state/steps.ts). */
const OWN_ICON: Record<string, LucideIcon> = { questions: MessageCircleQuestion, plan: ListChecks, subject: ListChecks };

/** A change of at most so many rows is read faster than its line is opened. */
const SMALL = 14;

/** A step that is one small change and nothing else. */
function smallChange(steps: readonly Step[]): Step | null {
  const [s] = steps;
  if (!s || steps.length > 1 || s.group !== "edit" || (s.status !== "done" && s.status !== "open") || s.diffs.length !== 1 || s.output || s.whole !== undefined) return null;
  const [d] = s.diffs;
  if (d!.newText.length + (d!.oldText?.length ?? 0) > 4000) return null;
  return diffOfPiece(d!).rows.length <= SMALL ? s : null;
}

/** The lines that came and went. A change that failed, was cut or that the owner refused changed nothing. */
function sumsOf(steps: readonly Step[]): { added: number; removed: number } {
  const sums = { added: 0, removed: 0 };
  for (const s of steps) {
    for (const d of s.status === "failed" || s.status === "refused" || s.status === "stopped" ? [] : s.diffs) {
      const { added, removed } = diffOfPiece(d);
      sums.added += added;
      sums.removed += removed;
    }
  }
  return sums;
}

/** The words of a row, also of one call inside an opened one. `working`: the turn it belongs to still goes on. */
export function StepLine({ steps, working }: { steps: readonly Step[]; working: boolean }) {
  const show = useDisplay();
  const { verb, what, code, failed, running } = stepWords(steps, working);
  const last = steps[steps.length - 1]!;
  const about = running ? last : steps[0]!;
  const Icon = OWN_ICON[about.own?.field ?? ""] ?? ICON[about.kind] ?? Wrench;
  const sums = steps[0]!.group === "edit" ? sumsOf(steps) : null;
  const words = what === null ? null : <RemoteText text={show(what)} />;
  return (
    <>
      <Icon aria-hidden="true" strokeWidth={1.8} />
      <span className="step-words" data-running={(running && working) || undefined}>
        {verb}
        {verb && words ? " " : ""}
        {code && words ? <code>{words}</code> : words}
      </span>
      {sums && sums.added + sums.removed > 0 ? (
        <span className="step-more">
          <Sums {...sums} />
        </span>
      ) : null}
      {failed > 0 ? <span className="step-more text-destructive">{steps.length === 1 ? "failed" : `${failed} failed`}</span> : null}
      {last.status === "stopped" || (!working && (running || last.status === "open")) ? <span className="step-more">not finished</span> : null}
    </>
  );
}

/** The pictures the steps made, shown open under their line. */
function StepPictures({ steps }: { steps: readonly Step[] }) {
  const { sessionId } = useHere();
  const pictures = steps.flatMap((s) => s.pictures.map((p, i) => ({ key: `${s.id}:${i}`, p, s })));
  if (pictures.length === 0) return null;
  return pictures.map(({ key, p, s }) => <Picture key={key} source={{ sessionId, uri: p.uri, data: p.data, mimeType: p.mimeType }} alt={`Picture: ${s.title}`} />);
}

export const StepsRow = memo(function StepsRow({ item, working }: { item: Steps; working: boolean }) {
  // Once it has been opened its content stays in the page.
  const [opened, setOpened] = useState(false);
  const steps = item.tools.map(stepOf);
  const small = smallChange(steps);
  if (small) {
    return (
      <div data-slot="tool-row" data-change="">
        <DiffView piece={small.diffs[0]!} />
        {small.rest.length > 0 || small.truncated ? <StepDetails steps={[{ ...small, diffs: [], files: [] }]} working={false} /> : null}
      </div>
    );
  }
  return (
    <>
      <details data-slot="tool-row" data-group={item.group} className="steps" onToggle={(e) => e.currentTarget.open && setOpened(true)}>
        <summary onPointerEnter={StepDetails.preload} onPointerDown={StepDetails.preload}>
          <StepLine steps={steps} working={working} />
          <ChevronRight aria-hidden="true" className="chevron" />
        </summary>
        {opened ? <StepDetails steps={steps} working={working} /> : null}
      </details>
      <StepPictures steps={steps} />
    </>
  );
});
