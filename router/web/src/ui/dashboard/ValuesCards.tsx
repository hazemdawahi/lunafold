import type { ReactNode } from "react";
import type { ValuesView } from "../../../../../contracts/ts/src/values.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { useHasList } from "../../state/list.ts";
import type { Machine } from "../../state/machines.ts";
import { useProjects } from "../../state/projects.ts";
import { canRead, countOfValues } from "../../state/trustCard.ts";
import { sentTo, valuesOn, valuesProjectName, type ServerValues } from "../../state/values.ts";
import { useFocusKept } from "../focus.ts";
import { useSettled } from "../hooks.ts";
import { ASK_PANEL } from "../home/skeletons.tsx";
import { reportError } from "../kit.tsx";
import { AllowValues } from "../more/CopyLine.tsx";
import { Answers, AskWords } from "../shared/Answers.tsx";
import { answerLook } from "../shared/Ask.tsx";
import { Failed } from "../shared/Page.tsx";
import { useValuesYes, ValueNames, YesButton, YesNotes } from "../shared/ValuesYes.tsx";
import type { ValuesFor, ValuesNews } from "./ValuesAsk.tsx";
import { cn } from "@/lib/utils";

/** One card for each project and server, until no job there waits any more: the question, and then that the values are on their way. */
export function ValuesCards({ news, machines }: { news: ValuesNews; machines: readonly Machine[] }) {
  const projects = useProjects();
  return news.cards.map((w) => <Card key={w.key} w={w} view={w.view} name={valuesProjectName(w.project, projects)} machines={machines} news={news} />);
}

function Card({ w, view, name, machines, news: { error, ask } }: { w: ValuesFor; view: ValuesView | null; name: string; machines: readonly Machine[]; news: ValuesNews }) {
  // The button of the question goes with the yes.
  const card = useFocusKept<HTMLElement>((el) => el.querySelector("h3"));
  const listed = useHasList();
  const awake = (id: string) => machines.some((m) => m.id === id && m.state === "online");
  const v = view ? valuesOn(view, { deviceId: w.m.id, sealKey: w.sealKey }, [w.project], awake).find((x) => x.project.spaceId === w.project.spaceId && x.project.root === w.project.root) : undefined;
  return (
    <section ref={card} data-slot="values-ask" data-part={w.key} data-jobs={w.jobs.map((j) => j.jobId).join(" ")} aria-label={`Values of ${escapeRemote(name)}`} className={cn(ASK_PANEL, "flex flex-col gap-4 px-5 pt-[18px] pb-5 @2xl/page:px-7 @2xl/page:py-5")}>
      {!view ? (
        <>
          <Words w={w} title={<RemoteText text={name} />} />
          <Failed error={error} onRetry={() => void ask().catch(reportError)} />
        </>
      ) : listed && v && !v.files.some((f) => sentTo(f, w.m.id)) ? (
        <OnAComputer w={w} v={v} name={name} />
      ) : v && !listed && v.yeses.length === 0 ? (
        <Question w={w} v={v} name={name} onGiven={ask} />
      ) : (
        <OnTheirWay w={w} v={v} name={name} machines={machines} />
      )}
    </section>
  );
}

function Words({ w, title, what = " for the values in its .env files", children }: { w: ValuesFor; title: ReactNode; what?: string; children?: ReactNode }) {
  const one = w.jobs.length === 1;
  return (
    <AskWords
      quiet={
        <>
          {one ? "A job" : `${w.jobs.length} jobs`} on <RemoteText text={w.m.name} /> {one ? "waits" : "wait"}
          {what}
        </>
      }
      title={title}
    >
      {children}
    </AskWords>
  );
}

const TEXT = "mt-2 type-quiet text-pretty text-muted-foreground";

/** There is nothing to do here: he has given them, or the hub has no name of them yet. */
function OnTheirWay({ w, v, name, machines }: { w: ValuesFor; v: ServerValues | undefined; name: string; machines: readonly Machine[] }) {
  if (!v) {
    return (
      <Words
        w={w}
        what=""
        title={
          <>
            <RemoteText text={name} /> waits for its .env values
          </>
        }
      >
        <p className={TEXT}>They come from the computer that has the file, when it is on.</p>
      </Words>
    );
  }
  const one = v.names === 1;
  const starts = w.jobs.length === 1 ? "job starts" : "jobs start";
  const asleep = v.waitsFor?.awake === false ? (machines.find((m) => m.id === v.waitsFor?.computer)?.name ?? "the computer that has them") : null;
  return (
    <Words
      w={w}
      title={
        <>
          <RemoteText text={name} /> gets its {countOfValues(v.names)}
        </>
      }
    >
      <p className={TEXT}>
        {asleep ? (
          <>
            {one ? "It comes" : "They come"} when <RemoteText text={asleep} /> is awake. Then the {starts}.
          </>
        ) : (
          `The ${starts} when ${one ? "it is" : "they are"} there.`
        )}
      </p>
    </Words>
  );
}

/** With a list of machines the yes is given on a computer (contracts/trust.md §12): the card says how, and has no button. */
function OnAComputer({ w, v, name }: { w: ValuesFor; v: ServerValues; name: string }) {
  return (
    <Words
      w={w}
      title={
        <>
          <RemoteText text={name} /> needs your yes for its {countOfValues(v.names)}
        </>
      }
    >
      <div className="mt-2">
        <ValueNames files={v.files} />
      </div>
      <p className={cn(TEXT, "mb-3")}>Say yes at Lunafold's icon on the computer that started it, or type this command.</p>
      <AllowValues server={w.m} root={v.project.root} />
    </Words>
  );
}

function Question({ w, v, name, onGiven }: { w: ValuesFor; v: ServerValues; name: string; onGiven: () => Promise<void> }) {
  const yes = useValuesYes(v.project, w.m.id);
  // One tap decides, so none counts that was meant for what stood here a moment ago.
  const settled = useSettled(w.key);
  return (
    <>
      <Words
        w={w}
        title={
          <>
            Give <RemoteText text={name} /> its {countOfValues(v.names)}?
          </>
        }
      >
        <div className="mt-2">
          <ValueNames files={v.files} />
        </div>
        <p className={TEXT}>
          <RemoteText text={canRead(v.names, w.m.name)} />
        </p>
        <YesNotes yes={yes} />
      </Words>
      <Answers className={cn("*:min-w-0", !settled && "pointer-events-none")}>
        <YesButton {...answerLook("main")} verb="Give" yes={yes} then={onGiven} />
      </Answers>
    </>
  );
}
