// The tests of this folder that wait for a part: the only place where one is marked. Each stands with the part that will make it
// green, and with the words with which it fails today. An ordinary run wants it to fail with exactly these: it is red when such
// a test holds, or fails in another way, so nobody can forget its line here. LUNAFOLD_E2E_RED=1 runs all as they stand.
import { expect, it } from "vitest";

export const RED: Record<string, { part: string; today: RegExp }> = {
  "the doctor there does not call a missing agent an error": {
    part: "a computer without an agent (app/internal/agents/claude/doctor.go)",
    today: /^lunafold doctor says: ERROR +claude_version +Claude Code was not found\.$/,
  },
  // Today both files go to the second way for big files, which finds no way to another computer and says so only on the page. With
  // that way asleep the file sync has them itself: it names the first one, and for the second one it needs the other part, too.
  "a video over the size of a file: what is small goes on, and the status names it": {
    part: "the second way for big files is asleep",
    today: /^timed out after \d+ ms waiting for the status names Videos\/Wedding\.mp4; last seen: Connected\. .* is in sync\.$/m,
  },
  "a hub without room: what is small goes on, and the status names the video": {
    part: "the second way for big files is asleep, and a file without room in the hub stays here alone and has its name in the status",
    today: /^timed out after \d+ ms waiting for the status names Videos\/Vacation\.mp4; last seen: Connected\. .* is in sync\.$/m,
  },
};

export function holds(name: string, right: () => Promise<void>, timeoutMs?: number): void {
  const waits = RED[name];
  if (waits === undefined || process.env.LUNAFOLD_E2E_RED === "1") {
    it(name, right, timeoutMs);
    return;
  }
  it(`red until its part is built: ${name}`, async () => {
    const failed = await right().then(() => null, (err: unknown) => err as Error);
    if (failed === null) throw new Error(`this holds now: take "${name}" out of ordinary/red.ts`);
    expect(failed.message, `it waits for ${waits.part} and fails in another way`).toMatch(waits.today);
    console.log(`[e2e]   red until this part is there: ${waits.part}: ${failed.message.split("\n")[0]}`);
  }, timeoutMs);
}
