import { useEffect, useMemo, useState } from "react";
import type { ValuesView } from "../../../../../contracts/ts/src/values.ts";
import { http } from "../../api/http.ts";
import { D } from "../../contract.ts";
import { whenSignedOut } from "../../state/app.ts";
import { needsYes, type JobView } from "../../state/jobs.ts";
import type { Machine } from "../../state/machines.ts";
import { projectAt, type ProjectView } from "../../state/projects.ts";
import { lessMotion } from "../motion.ts";
import { part } from "../shell/part.tsx";

// A job on a server waits for its project's .env values: for the owner's yes, for the computer that has them, or for
// their names (contracts/values.md §5.6). The cards are a download of their own (ValuesCards.tsx): most days have none.

export const ValuesAsk = part(() => import("./ValuesCards.tsx"), (m) => m.ValuesCards, () => null);

/** One card: a project's values on a server, and the jobs there that wait for them. */
export interface ValuesFor {
  key: string;
  m: Machine;
  sealKey: string;
  project: ProjectView;
  jobs: JobView[];
}
export interface ValuesNews {
  /** The cards whose words are known, with the hub's answer; null where it could not be asked, and `error` says why. */
  cards: Array<ValuesFor & { view: ValuesView | null }>;
  /** Each job that waits has its card. */
  whole: boolean;
  error: unknown;
  /** Asks again at once; ends when the answer shows. */
  ask(): Promise<void>;
}

function waiting(jobs: readonly JobView[], machines: readonly Machine[], projects: readonly ProjectView[]): ValuesFor[] {
  const all = new Map<string, ValuesFor>();
  for (const job of jobs) {
    if (!needsYes(job)) continue;
    // A computer has the values itself, and what a server that is not connected waits for nobody knows.
    const m = machines.find((x) => x.id === job.deviceId && x.kind === "server" && x.device?.presence === "online");
    const project = projectAt(job.spaceId, job.cwd, projects);
    // Without its key nothing can be sealed for the server: it sends one with its next word.
    if (!m?.device?.sealKey || !project) continue;
    const key = JSON.stringify([m.id, m.device.sealKey, project.spaceId, project.root]);
    all.set(key, { key, m, sealKey: m.device.sealKey, project, jobs: [...(all.get(key)?.jobs ?? []), job] });
  }
  return [...all.values()];
}

/** The hub's last answer, and the jobs for which it was asked: a card stands at once where the first screen is opened again. */
let last: { view: ValuesView; jobs: readonly string[] } | null = null;
whenSignedOut(() => void (last = null));

/**
 * The cards for all jobs that wait for values, each once its words are known. The hub tells no page that names came, or that
 * he said yes on his phone: while a job waits the page looks again, each time later.
 */
export function useValuesFor(jobs: readonly JobView[], machines: readonly Machine[], projects: readonly ProjectView[]): ValuesNews {
  const wanted = useMemo(() => waiting(jobs, machines, projects), [jobs, machines, projects]);
  const ids = wanted.flatMap((w) => w.jobs.map((j) => j.jobId));
  // A computer that woke up brings names, and the values.
  const about = JSON.stringify([ids, machines.filter((m) => m.kind === "computer" && m.state === "online").map((m) => m.id)]);
  const [{ said, error }, setNews] = useState<{ said: typeof last; error: unknown }>(() => ({ said: last, error: null }));
  useEffect(() => void (last = said), [said]);
  const ask = async () => {
    // `valuesApi.view` by itself: with all of api/values.ts the start of the page would be larger.
    const view = await http.get<ValuesView>("/v1/values", undefined, { retries: 0 });
    setNews({ said: { view, jobs: ids }, error: null });
  };
  useEffect(() => {
    if (ids.length === 0) return;
    let live = true;
    let timer = 0;
    const look = async (wait: number) => {
      await ask().catch((e: unknown) => setNews((s) => ({ ...s, error: e })));
      if (live) timer = window.setTimeout(() => void look(wait * 2), wait);
    };
    void look(D.webStartReadEveryMs);
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `about` stands for the jobs
  }, [about]);
  const cards = wanted.flatMap((w) => {
    const view = said && w.jobs.some((j) => said.jobs.includes(j.jobId)) ? said.view : null;
    return view || error ? [{ ...w, view }] : [];
  });
  return { cards, whole: cards.length === wanted.length, error, ask };
}

/** Brings the card that a job waits for into view, and puts the focus on its title. False without a card. */
export function showValuesAsk(job: JobView): boolean {
  const card = [...document.querySelectorAll<HTMLElement>('[data-slot="values-ask"]')].find((el) => el.dataset.jobs?.split(" ").includes(job.jobId) && !el.closest("[data-leaving]"));
  card?.scrollIntoView({ block: "center", behavior: lessMotion() ? "auto" : "smooth" });
  card?.querySelector<HTMLElement>("h3")?.focus({ preventScroll: true });
  return card !== undefined;
}
