// The signed list of machines of a run (contracts/trust.md §3): without one no program here connects as people get it, and no
// command starts. For a machine that a test only needs to have, app/cmd/fake-owner makes its keys and puts it on the list with
// the recovery code. A computer that joins with `npx lunafold` comes in by a yes instead (new-computer.ts, terminal.ts).
import { execFile } from "node:child_process";
import { existsSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import type { ChangeSigned, Signed, SignedPurpose } from "../../contracts/ts/src/index.ts";
import { runOnce } from "./instances.ts";
import { program, REPO_ROOT } from "./paths.ts";

/** What the owner types for a yes, on every computer of a run. */
export const YES_PASSWORD = "four words are good";

export interface ListedMachine {
  /** Of a machine that the hub's setup made; a new one gets its own. */
  id?: string;
  name: string;
  kind: "computer" | "server";
  /** Its state folder. */
  state: string;
  /** Of a computer: its linked folder. */
  folder?: string;
  /** Of a server: the owner's yes to the whole folder. */
  files?: boolean;
  /** Of a computer that somebody else manages: it gets no .env values (values.md §12.4). */
  apart?: boolean;
}

export class OwnerList {
  /** The recovery code, from the first list on. */
  code = "";
  private readonly hub: { hub: string; caFile: string; workspace: string; space: { id: string; name: string } };
  private readonly token: () => string;
  private readonly tool: string;

  private constructor(hub: OwnerList["hub"], token: () => string, tool: string) {
    this.hub = hub;
    this.token = token;
    this.tool = tool;
  }

  /** `token`: of the first computer, as it is at that moment. */
  static async make(binDir: string, hub: OwnerList["hub"], token: () => string): Promise<OwnerList> {
    const built = join(process.env.LUNAFOLD_E2E_BIN_DIR || binDir, program("fake-owner"));
    if (process.env.LUNAFOLD_E2E_BIN_DIR && existsSync(built)) return new OwnerList(hub, token, built); // Windows (tools/windows/tests.ps1)
    mkdirSync(binDir, { recursive: true });
    const tool = join(binDir, program("fake-owner"));
    await promisify(execFile)("go", ["build", "-o", tool, "./cmd/fake-owner"], { cwd: join(REPO_ROOT, "app"), timeout: 600_000 });
    return new OwnerList(hub, token, tool);
  }

  /** Puts these machines on the list, in one list, and answers their ids, and a token for each one that is new to the hub. */
  async add(...machines: ListedMachine[]): Promise<{ id: string; token: string }[]> {
    for (const m of machines) mkdirSync(m.state, { recursive: true, mode: 0o700 });
    return this.sign(machines);
  }

  /** A list that gives a server of it the whole folder, or takes that away. */
  async wholeFolder(id: string, files: boolean): Promise<void> {
    await this.sign([{ id, kind: "server", files }]);
  }

  /** A list without this machine, as `lunafold remove` signs it. */
  async remove(id: string): Promise<void> {
    await this.sign([], id);
  }

  /** What the program of the machine with this state folder would sign, for a message that a test sends in its place. */
  async signed(state: string, purpose: SignedPurpose, text: object): Promise<Signed> {
    return JSON.parse(await this.run({ sign: { state, purpose, text: JSON.stringify(text) } })) as Signed;
  }

  /** The signature of a change of a file: `entry` is what it makes of its path, `before` the stamp of what is there. */
  async signedChange(state: string, ns: string, entry: object, before: number): Promise<ChangeSigned> {
    return JSON.parse(await this.run({ change: { state, ns, entry, before } })) as ChangeSigned;
  }

  /** His yes to this text on the computer with this state folder, by the key that his password opens (trust.md §5.1). */
  async saysYes(state: string, purpose: SignedPurpose, text: string): Promise<Signed> {
    return JSON.parse(await this.run({ sign: { state, purpose, text, password: YES_PASSWORD } })) as Signed;
  }

  private async run(asks: object): Promise<string> {
    const { code, stdout, stderr } = await runOnce(this.tool, [], {}, JSON.stringify(asks), REPO_ROOT, 120_000);
    if (code !== 0) throw new Error(`the owner's part was not done (${code}): ${stderr}`);
    return stdout;
  }

  private async sign(machines: Partial<ListedMachine>[], remove = ""): Promise<{ id: string; token: string }[]> {
    const made = JSON.parse(await this.run({ ...this.hub, token: this.token(), code: this.code, password: YES_PASSWORD, machines, remove })) as { code: string; machines: { id: string; token: string }[] };
    this.code = made.code;
    return made.machines;
  }
}
