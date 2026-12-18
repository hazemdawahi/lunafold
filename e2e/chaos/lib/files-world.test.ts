// bytesOf makes the files of the files chaos scenarios, up to 160 MiB each and two at once in B4. Test code shares its
// event loop with its HTTP client: the router under wrangler dev closes a keep-alive connection after 15 s idle, and
// undici drops an idle connection on a 4 s timer that cannot fire while a step computes. In CI run 50180244913 the
// generator of the time (one SHA-256 per 32 bytes) held the loop about 19 s for B4's two files, and B4's next request
// went out on a connection the router had closed: "fetch failed / SocketError: other side closed".
import { describe, expect, it } from "vitest";
import { bytesOf } from "./files-world.ts";

const MiB = 1024 * 1024;

describe("bytesOf", () => {
  it("gives the same bytes for a seed, other bytes for another seed, exactly `size` of them, not UTF-8 text", () => {
    for (const n of [0, 1, 31, 32, 33, MiB - 1, MiB + 3]) expect(bytesOf("s", n).length).toBe(n);
    expect(bytesOf("s", MiB + 3).equals(bytesOf("s", MiB + 3))).toBe(true);
    expect(bytesOf("s", 4096).equals(bytesOf("t", 4096))).toBe(false);
    expect(() => new TextDecoder("utf-8", { fatal: true }).decode(bytesOf("s", 4096))).toThrow();
  });

  it("makes B4's two files of 160 MiB in under 2 s, far from the router's 15 s idle close", () => {
    const t0 = performance.now();
    bytesOf("b4 v1", 160 * MiB + 3);
    bytesOf("b4 v2", 160 * MiB + 3);
    expect(performance.now() - t0).toBeLessThan(2_000);
  });
});
