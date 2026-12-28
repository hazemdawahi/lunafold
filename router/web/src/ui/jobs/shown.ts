import { useMemo } from "react";
import { app } from "../../state/app.ts";
import { jobsOf, jobsShown, type JobView } from "../../state/jobs.ts";
import { useStore } from "../../state/store.ts";
import { useNow, useOffline } from "../hooks.ts";

/** The jobs that the first screen shows, in their order, and the time that their lines count with. The heading over them asks here too. */
export function useShownJobs(): { jobs: JobView[]; now: number } {
  const status = useStore(app, (s) => s.status);
  const heardAt = useStore(app, (s) => s.heardAt);
  const clock = useNow();
  // While the hub cannot be reached nobody knows how a job goes on: its line stands as it was when the hub was last heard.
  const now = useOffline() && heardAt !== null ? Math.min(clock, heardAt) : clock;
  return { jobs: useMemo(() => jobsShown(jobsOf(status), now), [status, now]), now };
}
