// A small disk of its own at one folder: a disk image on a Mac, a memory disk on Linux. Linux needs `sudo` without a
// password, as on GitHub's machines; anywhere else this fails and says so, since a lane never skips.
import { execFileSync } from "node:child_process";
import { DISK_IMAGES, DiskImage, space } from "../../src/disk-image.ts";

export interface SmallDisk {
  /** Takes the disk away, with all that is on it. */
  eject(): void;
}

/** Puts an empty disk of `megabytes` at the empty folder `at`. */
export function smallDisk(at: string, megabytes: number): SmallDisk {
  return DISK_IMAGES ? new DiskImage(at, megabytes) : memoryDisk(at, megabytes);
}

function memoryDisk(at: string, megabytes: number): SmallDisk {
  const { uid, gid } = { uid: process.getuid?.() ?? 0, gid: process.getgid?.() ?? 0 };
  try {
    execFileSync("sudo", ["-n", "mount", "-t", "tmpfs", "-o", `size=${megabytes}m,uid=${uid},gid=${gid},mode=0700`, "lunafold-lane", at], { stdio: ["ignore", "ignore", "pipe"] });
  } catch (err) {
    throw new Error(`the lane needs \`sudo\` without a password to put a small disk at ${at}: ${(err as Error).message}`);
  }
  return { eject: () => void execFileSync("sudo", ["-n", "umount", at]) };
}

/** Throws unless `dir` is on a disk under 1 GB: what fills a disk calls this first, so that it never fills a real one. */
export function onSmallDisk(dir: string): void {
  const { total } = space(dir);
  if (total >= 1e9) throw new Error(`${dir} is on a disk of ${total} bytes, not on the lane's small one`);
}
