import { useCallback, useEffect, useId, useRef, useState } from "react";
import { Check, Clock, KeyRound, Square, SquareTerminal, TriangleAlert } from "lucide-react";
import { isApiError, describeError } from "../../api/errors.ts";
import { jobsApi } from "../../api/routes.ts";
import type { JobOutputResponse } from "../../contract.ts";
import { DOT } from "../../lib/format.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import { jobNotes, jobTimes, jobWords, lastLines, needsYes, newestJob, runs, share, unheard, wentWrong, type JobMachine, type JobView } from "../../state/jobs.ts";
import { projectAt, projectInWords, useProjects } from "../../state/projects.ts";
import { useStore } from "../../state/store.ts";
import { askValuesFor } from "../../state/values.ts";
import { awayWords } from "../../state/words.ts";
import { useFocusKept } from "../focus.ts";
import { SOON, useJoined } from "../home/motion.tsx";
import { useSpaces } from "../hooks.ts";
import { ActionButton } from "../kit.tsx";
import { href } from "../router.ts";
import { Sentence } from "../shared/Lines.tsx";
import { Making } from "../shared/Making.tsx";
import { Disc, QUIET_TEXT, WordButton } from "../shared/Rack.tsx";
import { cn } from "@/lib/utils";

/** So much of the end of an output is asked for: the last lines are in it, unless they are very long. */
const LAST_BYTES = 8192;

/** A link and a small button in a line of words: 44 px to a finger, without making the line higher. */
const IN_LINE = "relative z-[2] rounded-sm font-medium text-brand-text outline-none after:absolute after:-inset-x-2 after:-inset-y-2.5 hover:underline focus-visible:ring-[3px] focus-visible:ring-ring/50";

/**
 * One command on one machine: how it goes, and Stop. A tap on it opens where it runs, who asked for it and its last lines.
 * `place` is the project of one that would read like another line without it. A start that needs the owner's yes leads to
 * the question: with `showYes` on this screen, else on the page of its server.
 */
export function JobLine({ job: listed, machine, place, now, showYes }: { job: JobView; machine: JobMachine; place: string | null; now: number; showYes?: (job: JobView) => boolean }) {
  const [open, setOpen] = useState(false);
  const [asks, setAsks] = useState(false);
  const [stopping, setStopping] = useState(false);
  /** The last Stop that did not work, and whether its machine was there when it was asked. */
  const [refused, setRefused] = useState<{ error: unknown; state: JobMachine["state"] } | null>(null);
  const [answered, setAnswered] = useState<JobView | null>(null);
  const row = useFocusKept<HTMLLIElement>((el) => el.querySelector<HTMLElement>('[data-slot="job-ask"]') ?? el.querySelector<HTMLElement>("[data-row-link]"));
  const joined = useJoined();
  const details = useId();

  const job = newestJob(listed, answered);
  const name = job.name ?? "A program";
  const plain = escapeRemote(name) + (place === null ? "" : ` in ${escapeRemote(place)}`);
  const on = escapeRemote(machine.name);
  const alive = runs(job);
  const old = unheard(job, machine);
  const works = alive && !old && !job.waits;
  const ends = alive && (stopping || job.stoppedBy !== undefined);
  // Gold is for what goes on right now: a machine that is away leaves the words.
  const far = old ? null : share(job);

  // What was said of a Stop holds for the machine as it was then. One that has come, or gone, is another matter.
  useEffect(() => setRefused(null), [machine.state]);

  const stop = async () => {
    setAsks(false);
    setStopping(true);
    setRefused(null);
    try {
      setAnswered((await jobsApi.stop(job.deviceId, job.jobId)).job);
    } catch (error) {
      setRefused({ error, state: machine.state });
    } finally {
      setStopping(false);
    }
  };

  const icon = needsYes(job) ? KeyRound : alive ? (job.waits ? Clock : SquareTerminal) : wentWrong(job) ? TriangleAlert : job.stoppedBy ? Square : Check;
  const words = jobWords(job, machine, now);
  return (
    <li ref={row} data-slot="job-line" data-part={job.jobId} aria-label={`${plain} on ${on}`} className={cn("relative isolate rounded-2xl px-2 py-2.5 press-row hover:bg-accent", joined && SOON)}>
      <div className="flex min-h-[52px] items-center gap-4">
        <Disc icon={icon} on={works} className={wentWrong(job) ? "text-destructive" : undefined} />
        <div className="min-w-0 flex-1">
          <button
            type="button"
            data-row-link
            aria-expanded={open}
            aria-controls={open ? details : undefined}
            onClick={() => setOpen(!open)}
            className="block max-w-full rounded-sm text-left type-title outline-none after:absolute after:inset-0 after:z-[1] after:rounded-2xl focus-visible:after:ring-[3px] focus-visible:after:ring-ring/50 focus-visible:after:ring-inset"
          >
            <RemoteText className={cn("[overflow-wrap:anywhere]", !open && "line-clamp-2")} text={name} />
          </button>
          <p data-slot="job-now" className={cn(QUIET_TEXT, "tabular-nums [overflow-wrap:anywhere]")}>
            <RemoteText text={machine.name} />
            {alive && old && machine.state !== "online" ? ` ${awayWords(machine.state)}` : null}
            {DOT}
            {place === null ? null : (
              <>
                <RemoteText text={place} />
                {DOT}
              </>
            )}
            {needsYes(job) ? (
              // More of its room is under it: a tap on the name right over it opens the line.
              <a href={href(["machines", job.deviceId])} onClick={(e) => (showYes?.(job) ? e.preventDefault() : askValuesFor(job))} className={cn(IN_LINE, "inline-block after:-bottom-3.5")}>
                {words}
              </a>
            ) : (
              <span className={wentWrong(job) ? "text-destructive" : undefined}>{words}</span>
            )}
          </p>
          {far === null ? null : <Making done={far} label={`${plain} on ${on}`} className="mt-2 max-w-[320px]" />}
        </div>
        {ends ? (
          <span role="status" className={cn(QUIET_TEXT, "shrink-0 pr-1")}>
            Stopping
          </span>
        ) : alive && !asks ? (
          <span className="relative z-[2] shrink-0">
            <WordButton
              label={`Stop ${plain} on ${on}`}
              onClick={() => {
                setRefused(null);
                setAsks(true);
              }}
              className="mr-0"
            >
              Stop
            </WordButton>
          </span>
        ) : null}
      </div>
      {alive && asks ? (
        <div data-slot="job-ask" role="group" aria-label={`Stop ${plain}?`} className="relative z-[2] flex flex-wrap items-center justify-end gap-x-2 pt-2.5 pl-[60px] appear">
          <p className="mr-auto min-w-0 type-row [overflow-wrap:anywhere]">
            Stop <RemoteText text={name} />
            {place === null ? null : (
              <>
                {" "}
                in <RemoteText text={place} />
              </>
            )}
            ?
          </p>
          <span className="flex">
            <WordButton onClick={() => setAsks(false)} className="mr-0">
              Cancel
            </WordButton>
            <WordButton tone="danger" onClick={stop} className="mr-0">
              Stop it
            </WordButton>
          </span>
        </div>
      ) : null}
      {alive && refused ? (
        <p role="alert" className={cn(QUIET_TEXT, "pt-1.5 pl-[60px] text-foreground")}>
          <Sentence text={refusedWords(refused.error, { ...machine, state: refused.state })} />
        </p>
      ) : null}
      {open ? <Details id={details} job={job} machine={machine} now={now} /> : null}
    </li>
  );
}

/**
 * What became of a Stop that did not work. The hub says `unavailable` of a machine that is away and was asked nothing, and
 * of one that was there and whose answer was lost: only of the first is it known that nothing was stopped.
 */
function refusedWords(e: unknown, m: JobMachine): string {
  if (!isApiError(e, "unavailable") || e.status === 0) return describeError(e);
  return m.state === "online" ? `${m.name} did not answer. It can still stop: look again in a moment.` : `${m.name} ${awayWords(m.state)}. Nothing was stopped.`;
}

/** Why there are no lines to show. */
function noLinesWords(e: unknown, m: JobMachine): string {
  if (isApiError(e, "not_found")) return "Its last lines are gone.";
  if (!isApiError(e, "unavailable") || e.status === 0) return describeError(e);
  return m.state === "online" ? `${m.name} did not answer.` : `Its last lines are on ${m.name}, which ${awayWords(m.state)}.`;
}

function Details({ id, job, machine, now }: { id: string; job: JobView; machine: JobMachine; now: number }) {
  const projects = useProjects();
  const space = useSpaces().find((s) => s.spaceId === job.spaceId)?.name;
  const devices = useStore(app, (s) => s.status?.devices);
  const asker = devices?.find((d) => d.deviceId === job.from?.deviceId)?.name;
  const project = projectAt(job.spaceId, job.cwd, projects);
  const [output, setOutput] = useState<{ answer: JobOutputResponse } | { error: unknown } | null>(null);
  const { deviceId, jobId, endedAt, waits } = job;
  const looks = useRef(0);
  const look = useCallback(async () => {
    const mine = ++looks.current;
    const next = await jobsApi.output(deviceId, jobId, LAST_BYTES).then(
      (answer) => ({ answer }),
      (error: unknown) => ({ error }),
    );
    // One that was overtaken by a later look knows less.
    if (mine === looks.current) setOutput(next);
  }, [deviceId, jobId]);
  // The last lines are other ones once it has begun, and once it has ended.
  useEffect(() => void look(), [look, endedAt, waits]);
  // And its machine, which nobody asked while it was away, is asked as soon as it is back.
  const there = !unheard(job, machine);
  const was = useRef(there);
  useEffect(() => {
    if (there && !was.current) {
      setOutput((o) => (o && "error" in o ? null : o));
      void look();
    }
    was.current = there;
  }, [there, look]);
  const lines = output && "answer" in output ? lastLines(output.answer.text) : "";
  return (
    <div id={id} data-slot="job-details" className="relative z-[2] flex flex-col gap-2 pt-3 pr-1 pl-1 appear @2xl/page:pl-[60px]">
      <p className={cn(QUIET_TEXT, "[overflow-wrap:anywhere]")}>
        <RemoteText text={[space, job.cwd].filter(Boolean).join("/")} />
        {job.from ? (
          <>
            {DOT}from {asker === undefined ? "a computer that you removed" : <RemoteText text={asker} />}
          </>
        ) : null}
        {DOT}
        {jobTimes(job, now)}
      </p>
      {jobNotes(job, machine, project ? projectInWords(project) : "the project", now).map((note) => (
        <p key={note} data-slot="job-note" className="type-quiet text-pretty">
          <Sentence text={note} />
        </p>
      ))}
      {output === null ? (
        <p role="status" className={QUIET_TEXT}>
          Looking…
        </p>
      ) : "error" in output ? (
        <p role="status" className={QUIET_TEXT}>
          <Sentence text={noLinesWords(output.error, machine)} />
        </p>
      ) : lines === "" ? (
        <p className={QUIET_TEXT}>It has printed nothing{runs(job) ? " yet" : ""}.</p>
      ) : (
        <pre data-slot="job-output" aria-label="Last lines" role="region" className="min-w-0 rounded-xl bg-muted px-3.5 py-2.5 text-left type-code whitespace-pre-wrap [overflow-wrap:anywhere]">
          <RemoteText text={lines} />
        </pre>
      )}
      {output === null ? null : (
        <ActionButton onClick={look} className={cn(IN_LINE, "self-start type-quiet inline-flex min-h-8 items-center gap-2")}>
          Look again
        </ActionButton>
      )}
    </div>
  );
}
