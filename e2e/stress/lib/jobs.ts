// Commands that a person starts on other machines while the storm goes on, with `lunafold run` in the project's folder: two at
// once, one on the server and one on the other computer. Each start has a word of its own, and each time that its script
// begins it leaves a line outside of the linked folder. So a command that ran twice shows, whatever anybody says of it.
import { spawn, type ChildProcess } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import type { JobsResponse, JobView } from "../../../contracts/ts/src/jobs.ts";
import type { Phone } from "../../src/phone.ts";
import type { Seat } from "./seat.ts";
import type { Finds } from "./storm.ts";

const SCRIPT = `#!/bin/sh
# sh job.sh <word> <seconds> <file for the starts>: a line every second, and a result at the end.
set -eu
echo "$1" >> "$3"
mkdir -p "jobs/$1"
n=0
while [ "$n" -lt "$2" ]; do
  sleep 1
  n=$((n + 1))
  echo "$n of $2" | tee -a "jobs/$1/log.txt"
done
echo "the result of $1" > "jobs/$1/.lunafold-tmp-result"
mv "jobs/$1/.lunafold-tmp-result" "jobs/$1/result.txt"
echo "$1 over" >> "$3"
`;

export interface Target {
  /** One word. */
  name: string;
  deviceId: string;
  /** What the owner calls it. */
  machine: string;
  /** Times at which all of its programs were killed, as a machine that starts anew does it. */
  restarts: number[];
}

export interface Start {
  tag: string;
  from: Seat;
  on: Target;
  seconds: number;
  at: number;
  /** All that `lunafold run` printed. */
  said: string;
  /** Null while it still waits. */
  code: number | null;
}

export class Jobs {
  readonly starts: Start[] = [];
  private readonly children = new Set<ChildProcess>();

  constructor(
    private readonly phone: Phone,
    /** The project, in the linked folder. */
    private readonly project: string,
    private readonly log: string,
  ) {}

  /** The project's part, on the computer where it begins. */
  static script(dir: string): void {
    writeFileSync(join(dir, "job.sh"), SCRIPT);
  }

  /** `lunafold run`. The answer comes when the command runs or did not start, or when nobody waits any more (`leave`). */
  async run(from: Seat, on: Target, tag: string, seconds: number): Promise<Start> {
    const s: Start = { tag, from, on, seconds, at: Date.now(), said: "", code: null };
    this.starts.push(s);
    const { laptop } = from;
    const child = spawn(laptop.o.binaries.lunafold, ["run", on.machine, "--", `sh job.sh ${tag} ${seconds} '${this.log}'`], { cwd: join(laptop.spacePath, this.project), env: laptop.env(), stdio: ["ignore", "pipe", "pipe"] });
    this.children.add(child);
    for (const out of [child.stdout, child.stderr]) out.on("data", (d: Buffer) => (s.said += d.toString("utf8")));
    await new Promise<void>((resolve) => child.on("close", (code) => {
      s.code = code ?? -1;
      this.children.delete(child);
      resolve();
    }));
    return s;
  }

  /** Nobody waits in a terminal any more. A start that a machine has goes on. */
  leave(): void {
    for (const c of this.children) c.kill("SIGINT");
  }

  async views(): Promise<JobView[]> {
    return (await this.phone.web<JobsResponse>("GET", "/v1/jobs")).body.jobs;
  }

  /** How often its script began, or came to its end. */
  began(s: Start, line = s.tag): number {
    return existsSync(this.log) ? readFileSync(this.log, "utf8").split("\n").filter((l) => l === line).length : 0;
  }

  /** Its script began, and is neither over nor cut off by a restart of its machine. */
  runs(s: Start): boolean {
    return this.began(s) > this.began(s, `${s.tag} over`) && !s.on.restarts.some((t) => t >= s.at);
  }

  static idOf(s: Start): string | null {
    return /job_[0-9a-hjkmnp-tv-z]{26}/.exec(s.said)?.[0] ?? null;
  }

  static refused(s: Start): boolean {
    return s.said.includes("Nothing was started");
  }

  /** What it left in the folder of the computer that asked is whole. */
  isHome(s: Start): boolean {
    const dir = join(s.from.laptop.spacePath, this.project, "jobs", s.tag);
    const text = (name: string): string => (existsSync(join(dir, name)) ? readFileSync(join(dir, name), "utf8") : "");
    const lines = Array.from({ length: s.seconds }, (_, i) => `${i + 1} of ${s.seconds}\n`).join("");
    return text("result.txt") === `the result of ${s.tag}\n` && text("log.txt") === lines;
  }

  /** Looks at every start since `t0`, and says how many ran to their end. `views` is what the hub says of them. */
  judge(t0: number, views: JobView[], finds: Finds): number {
    let done = 0;
    for (const s of this.starts.filter((x) => x.at >= t0)) {
      const n = this.began(s);
      const id = Jobs.idOf(s);
      const view = views.find((v) => v.jobId === id);
      const it = `${s.tag} on the ${s.on.name}`;
      const says = JSON.stringify(view ?? s.said.slice(-300));
      if (n > 1) finds.find(`${it} ran ${n} times: ${says}`);
      else if (Jobs.refused(s) || (view?.notStarted !== undefined && view.notStarted !== "unknown")) {
        if (n > 0) finds.find(`${it} ran, and "nothing was started" was said: ${s.said.slice(-300)} ${says}`);
        else finds.noted("not started", `${it}: ${/Nothing was started: (.*)/.exec(s.said)?.[1]?.slice(0, 90) ?? view?.notStarted ?? ""}`);
      } else if (view === undefined) {
        if (n > 0) finds.find(`${it} ran, and the hub does not know it: ${says}`);
        else finds.noted("a start that got lost before it was sent", it);
      } else if (view.notStarted === "unknown") finds.noted("nobody knows if it started", it);
      else if (view.lost === true || view.stoppedBy === "machine") {
        if (s.on.restarts.some((t) => t >= s.at)) finds.noted("cut off by a restart of its machine", it);
        else finds.find(`${it} was cut off, and its machine did not start anew: ${says}`);
      } else if (view.endedAt === null) finds.find(`${it} never ended: ${says}`);
      else if (n === 0 || view.failed === true) finds.find(`${it} ${n === 0 ? "never began" : "failed"}: ${says}`);
      else if (!this.isHome(s)) finds.find(`the result of ${it} is not in the folder of the ${s.from.name}, which asked for it: ${says}`);
      else done++;
    }
    return done;
  }
}
