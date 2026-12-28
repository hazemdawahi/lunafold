import { runs, type JobView } from "../../state/jobs.ts";
import { SkeletonJobs } from "../home/skeletons.tsx";
import { part } from "../shell/part.tsx";
import { Head } from "./Head.tsx";
import { showValuesAsk } from "./ValuesAsk.tsx";

/** The lines of the jobs are a download of their own: whoever has none never loads it. */
export const JobList = part(() => import("../shell/parts/jobs.ts"), (m) => m.JobList, SkeletonJobs);

const TITLE = "workspace-running";

/** What runs on the owner's machines, waits to, or ended in the last day. What is over does not run now: without another one the heading says "Jobs". */
export function RunningNow({ jobs }: { jobs: readonly JobView[] }) {
  if (jobs.length === 0) return null;
  return (
    <div data-slot="running-now" data-part="running" className="relative z-[1] min-w-0">
      <Head id={TITLE}>{jobs.some(runs) ? "Running now" : "Jobs"}</Head>
      <JobList count={jobs.length} headedBy={TITLE} showYes={showValuesAsk} />
    </div>
  );
}

/** The room of as many jobs as there were last time: the copy does not have them, and which there are now nobody knows yet. */
export function JobsRoom({ count }: { count: number }) {
  return (
    <div data-slot="running-room" data-part="running" className="relative z-[1] min-w-0">
      <Head id={TITLE}>
        <span className="invisible">Jobs</span>
      </Head>
      <SkeletonJobs count={count} />
    </div>
  );
}
