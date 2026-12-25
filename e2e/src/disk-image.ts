// A small disk of its own for a computer of the harness: an APFS image, on a Mac. What fills it never fills the disk of
// the person who runs the tests, since the image has a size of its own and lives in the run's folder.
import { execFileSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, rmSync, statfsSync } from "node:fs";
import { dirname, join } from "node:path";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";

export const DISK_IMAGES = process.platform === "darwin";

export interface Space {
  total: number;
  free: number;
}

export function space(dir: string): Space {
  const s = statfsSync(dir);
  return { total: s.blocks * s.bsize, free: s.bavail * s.bsize };
}

export class DiskImage {
  readonly dir: string;
  private readonly file: string;
  private attached = false;
  /** A test process that ends early leaves no disk behind. */
  private readonly atExit = (): void => this.eject();

  /** A disk of `megabytes` at the empty or new folder `dir`. */
  constructor(dir: string, megabytes: number) {
    if (!DISK_IMAGES) throw new Error("disk images are made on a Mac only");
    this.dir = dir;
    this.file = `${dir}.sparseimage`;
    mkdirSync(dir, { recursive: true });
    execFileSync("hdiutil", ["create", "-quiet", "-size", `${megabytes}m`, "-type", "SPARSE", "-fs", "APFS", "-volname", "lunafold-e2e", this.file]);
    execFileSync("hdiutil", ["attach", "-quiet", "-nobrowse", "-owners", "on", "-mountpoint", dir, this.file]);
    this.attached = true;
    process.on("exit", this.atExit);
    const { total } = space(dir);
    if (total > megabytes * 1024 * 1024) {
      this.eject();
      throw new Error(`${dir} is on a disk of ${total} bytes: the image was not attached there`);
    }
  }

  eject(): void {
    if (!this.attached) return;
    this.attached = false;
    process.off("exit", this.atExit);
    // What a failed run needs of the computer that lived there: the run's folder keeps it, or goes with it.
    const logs = join(this.dir, "h", ".lunafold", "logs");
    if (existsSync(logs)) cpSync(logs, `${this.dir}-logs`, { recursive: true });
    execFileSync("hdiutil", ["detach", "-quiet", "-force", this.dir]);
    rmSync(this.file, { force: true });
  }
}

/**
 * A disk of its own for a computer at `dir`, where this one's is nearly full: Lunafold keeps a part of a disk free
 * (data.md §5.5), so it would take no session there. Nothing where there is room.
 */
export function roomFor(s: { disks: { eject(): void }[] }, dir: string): void {
  const { total, free } = space(dirname(dir));
  if (DISK_IMAGES && free < Math.min(total * 0.25, 2 * DEFAULTS.diskReserveMaxBytes)) s.disks.push(new DiskImage(dir, 2_000));
}
