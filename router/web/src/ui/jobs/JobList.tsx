import { useRef, useState } from "react";
import { flushSync } from "react-dom";
import { app } from "../../state/app.ts";
import { firstJobs, placeOf, restWords, type JobMachine, type JobView } from "../../state/jobs.ts";
import { useMachines } from "../../state/machines.ts";
import { projectAt, projectInWords, useProjects } from "../../state/projects.ts";
import { useStore } from "../../state/store.ts";
import { JOBS_PANEL, SkeletonJobs } from "../home/skeletons.tsx";
import { Rows } from "../shared/Rack.tsx";
import { JobLine } from "./JobLine.tsx";
import { useShownJobs } from "./shown.ts";

/** A machine that the hub no longer names. */
const GONE: JobMachine = { name: "Your machine", state: "offline" };

/**
 * What runs on the owner's machines, waits to, or ended in the last day: three lines at most, and one that opens the rest.
 * Without a job there is nothing at all. `count` is how many there were last time, for the page that opens with its copy.
 * `headedBy` is the id of the heading over it, where one names it. `showYes` brings the question that a start waits for into
 * view, on a screen that has it; false where it does not stand there.
 */
export function JobList({ count, headedBy, showYes }: { count: number; headedBy?: string; showYes?: (job: JobView) => boolean }) {
  const known = useStore(app, (s) => s.status?.jobs !== undefined);
  const machines = useMachines();
  const projects = useProjects();
  const { jobs, now } = useShownJobs();
  const list = useRef<HTMLElement>(null);
  const [all, setAll] = useState(false);
  // The line that was pressed last stays in sight when others come before it.
  const [touched, setTouched] = useState<string | null>(null);
  if (jobs.length === 0) return known ? null : <SkeletonJobs count={count} />;
  const { shown, rest } = firstJobs(jobs, touched);
  const projectOf = (job: JobView) => {
    const project = projectAt(job.spaceId, job.cwd, projects);
    return project && projectInWords(project);
  };
  const more = () => {
    flushSync(() => setAll(!all));
    // Where many lines went, the three that stay can be above the screen.
    if (all) list.current?.scrollIntoView({ block: "nearest" });
  };
  const named = headedBy ? { "aria-labelledby": headedBy } : { "aria-label": "Jobs" };
  return (
    <section ref={list} data-slot="home-jobs" data-part="jobs" {...named} className={JOBS_PANEL}>
      <Rows {...named} onClickCapture={(e) => setTouched((e.target as Element).closest<HTMLElement>("[data-part]")?.dataset.part ?? null)}>
        {(all ? jobs : shown).map((job) => (
          <JobLine key={job.jobId} job={job} machine={machines.find((m) => m.id === job.deviceId) ?? GONE} place={placeOf(job, jobs, projectOf)} now={now} showYes={showYes} />
        ))}
      </Rows>
      {rest.length > 0 ? (
        <button
          type="button"
          data-slot="jobs-rest"
          aria-expanded={all}
          onClick={more}
          className="flex min-h-11 w-full items-center rounded-2xl pr-3 pl-[68px] text-left type-quiet font-medium text-muted-foreground outline-none press hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset active:bg-accent"
        >
          {all ? "Show less" : restWords(rest)}
        </button>
      ) : null}
    </section>
  );
}
