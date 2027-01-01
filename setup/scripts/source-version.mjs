// The version of a build from source (D-1768): that of the newest release before this code, as its tag says it. Beside a hub that
// a release made, such a computer is then not older by mistake, and never gives the hub a higher version than any release has.
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";

/** `root`: the clone. Without a tag, and for code that is ahead of its last one, it is the version of setup/package.json. */
export function sourceVersion(root) {
  const { version } = JSON.parse(readFileSync(join(root, "setup/package.json"), "utf8"));
  const { stdout } = spawnSync("git", ["describe", "--tags", "--abbrev=0", "--match", "v[0-9]*"], { cwd: root, encoding: "utf8" });
  const tag = /^v(\d+\.\d+\.\d+(?:-[\w.-]{1,40})?)\s*$/.exec(stdout ?? "")?.[1];
  const numbers = (v) => v.split("-")[0].split(".").map((n) => n.padStart(9, "0")).join();
  const older = (a, b) => (numbers(a) === numbers(b) ? a.includes("-") && !b.includes("-") : numbers(a) < numbers(b));
  return tag === undefined || older(tag, version) ? version : tag;
}
