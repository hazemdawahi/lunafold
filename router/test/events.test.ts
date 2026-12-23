// What a long conversation costs the hub's database (stream.md §8.5): Cloudflare's Free plan ends at 5 million rows read a
// day, and one conversation can have tens of thousands of events. So nothing that comes with every event, or at every
// end of a reply, may read the events before it.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { expect, it } from "vitest";
import type { CanonicalEventInput } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { newSessionRec } from "../src/control/sessions/model.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import type { Json } from "./helpers/client.ts";

const AT = 1_800_000_000_000;
const EVENTS = 2000;

/** The rows that the statements of `fn` read, as Cloudflare counts them. */
function rowsRead(app: App, fn: () => void): number {
  const db = app.db as { sql: SqlStorage };
  const real = db.sql;
  const cursors: { rowsRead: number }[] = [];
  db.sql = {
    exec: (query: string, ...args: SqlStorageValue[]) => {
      const cursor = real.exec(query, ...args);
      cursors.push(cursor);
      return cursor;
    },
  } as unknown as SqlStorage;
  try {
    fn();
  } finally {
    db.sql = real;
  }
  return cursors.reduce((n, c) => n + c.rowsRead, 0);
}

it("an event, a retraction and the end of a reply read what they name, not the whole conversation", async () => {
  const hash = await sha256Hex("x");
  const input = (eventKey: string, type: string, data: Json) => ({ eventKey, type, ts: AT, contentHash: hash, data }) as unknown as CanonicalEventInput;
  const says = (n: number) => input(`msg:${n}`, "acp.update", { update: { sessionUpdate: "agent_message_chunk", messageId: `m${n}`, content: { type: "text", text: `part ${n}` } }, source: "transcript", promptId: null });
  await runInDurableObject(env.CONTROL.getByName("control"), (instance: Control) => {
    const app = (instance as unknown as { app: App }).app;
    const { events } = app.sessions;
    const s = newSessionRec("a-long-conversation", AT, {});
    const add = (e: CanonicalEventInput) => events.insert(s, e, "dev_a", 1, AT);
    for (let n = 1; n <= EVENTS; n++) add(says(n));
    const cost = {
      new: rowsRead(app, () => add(says(EVENTS + 1))),
      again: rowsRead(app, () => expect(add(says(7)).event).toBeNull()),
      retracted: rowsRead(app, () => add(input("retract:1", "retract", { eventKeys: Array.from({ length: 100 }, (_, i) => `msg:${i + 1}`) }))),
      ofTheEnd: 0,
      notice: rowsRead(app, () => expect(events.keys(s.sessionId, "notice:t1", null, 1).keys).toEqual([])),
    };
    add(input("turn:t1:start", "turn.started", { turnId: "t1", promptId: null, source: "terminal", prompt: null }));
    add(says(EVENTS + 2));
    cost.ofTheEnd = rowsRead(app, () => expect(events.endOfReply(s.sessionId, "t1").text).toBe(`part ${EVENTS + 2}`));
    expect(cost.new).toBeLessThanOrEqual(2);
    expect(cost.again).toBeLessThanOrEqual(2);
    expect(cost.retracted).toBeLessThanOrEqual(3 * 100 + 2);
    expect(cost.ofTheEnd).toBeLessThanOrEqual(4);
    expect(cost.notice).toBeLessThanOrEqual(2);
  });
});
