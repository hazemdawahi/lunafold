// One of the owner's computers in the storm of typed conversations: who sits there, what is open, and what hits it.
import type { ChildProcess } from "node:child_process";
import { killLaptop } from "../../chaos/lib/power-faults.ts";
import type { FaultProxy } from "../../chaos/lib/proxy.ts";
import { lid } from "../../chaos/lib/typed-world.ts";
import type { Laptop } from "../../src/instances.ts";
import type { Typed } from "../../src/typed.ts";
import { sleep } from "../../src/wait.ts";
import { holds, network, pick, type Fault, type Finds, type Stream } from "./storm.ts";

export class Seat {
  /** Nobody types at a computer that sleeps. */
  awake = true;
  /** Agents that are open here. */
  readonly windows = new Set<Typed>();
  /** How often it stood still, and how often its daemon went away: a call that met one of them may take long. */
  froze = 0;
  died = 0;
  /** When this computer was without its line, its daemon or its power. */
  readonly without: { from: number; to: number }[] = [];
  private opening = 0;

  constructor(
    /** One word. */
    readonly name: string,
    readonly laptop: Laptop,
    readonly line: FaultProxy,
    private readonly program: ChildProcess | null,
  ) {}

  /** The computer does not go to sleep in the moment in which a window opens: a window that never came would be nobody's. */
  async opens(open: () => Promise<Typed>): Promise<Typed> {
    while (!this.awake) await sleep(100);
    this.opening++;
    try {
      const t = await open();
      this.windows.add(t);
      return t;
    } finally {
      this.opening--;
    }
  }

  /** False: there was nothing to hit. */
  async strike(f: Fault, r: Stream, finds: Finds): Promise<boolean> {
    const from = Date.now();
    if (f.lane === `${this.name}'s network`) await network(f, this.line, r);
    else if (f.what === "kill") {
      if (this.laptop.daemon?.running !== true) return false;
      this.died++;
      await killLaptop(this.laptop);
      await holds(f);
      await finds.attempt(`the start of the ${this.name}`, () => this.laptop.start());
    } else await this.stands(f, r, finds);
    this.without.push({ from, to: Date.now() });
    return true;
  }

  /** The daemon, every window and every hook stand still together. Before a sleep the system says so. */
  private async stands(f: Fault, r: Stream, finds: Finds): Promise<void> {
    const { control } = this.laptop;
    this.awake = false;
    while (this.opening > 0) await sleep(20);
    if (f.what === "sleep") {
      await finds.attempt(`the ${this.name} goes to sleep`, () => control.power("will_sleep"));
      await finds.attempt(`the network of the ${this.name}`, () => control.network(false));
    }
    this.froze++;
    this.program?.kill("SIGSTOP");
    const first = () => pick(r, ["daemon", "windows"] as const);
    const opens = lid(this.laptop, first(), ...this.windows);
    await holds(f);
    opens(first());
    this.program?.kill("SIGCONT");
    if (f.what === "sleep") {
      await finds.attempt(`the network of the ${this.name}`, () => control.network(true));
      await finds.attempt(`the ${this.name} wakes up`, () => control.power("did_wake"));
    }
    this.awake = true;
  }
}
