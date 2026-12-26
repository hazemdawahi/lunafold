// The hub that the run on a real Cloudflare account puts there (docs/integration/real-machines.md): Lunafold's own hub,
// with not a line of it changed, and two things around it. It counts what Cloudflare's free plan counts, in the hub's one
// object and in those that hold its files where R2 is off. And it can make the daily copy of the index and the daily
// cleanup due at once. The extra routes answer only to the key that the script made for this one run.
//
// JavaScript on purpose: wrangler bundles this file, and the type check of e2e/ knows no types for Workers.
import { DurableObject } from "cloudflare:workers";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import * as router from "../../../router/src/index.ts";

export * from "../../../router/src/index.ts";

/** A count is stored this long after its first change: long before an idle object goes to sleep and forgets it. */
const STORE_AFTER_MS = 2_000;
const today = () => new Date().toISOString().slice(0, 10);

/**
 * What one object used, for each UTC day. Calls, WebSocket messages and alarms are Cloudflare's "requests"; `rowsWritten`
 * holds the rows of every statement and one for each alarm that was set; `ownRows` are the rows of this count itself.
 */
class Count {
  constructor(storage) {
    const { sql } = storage;
    const setAlarm = storage.setAlarm.bind(storage);
    this.sql = sql;
    this.cursors = [];
    this.running = 0;
    // The object under test gets a database and an alarm that remember what was asked of them.
    Object.defineProperty(storage, "sql", {
      value: {
        exec: (...args) => {
          const cursor = sql.exec(...args);
          this.cursors.push(cursor);
          return cursor;
        },
        get databaseSize() {
          return sql.databaseSize;
        },
      },
    });
    Object.defineProperty(storage, "setAlarm", {
      value: (...args) => {
        this.add("rowsWritten", 1);
        return setAlarm(...args);
      },
    });
    // Reads only: a used-up free day refuses every statement that may write, and the hub has to start on such a day too.
    const known = sql.exec("SELECT 1 FROM sqlite_master WHERE name = 'test_count'").toArray().length > 0;
    this.days = known ? JSON.parse(sql.exec("SELECT data FROM test_count").toArray()[0]?.data ?? "{}") : {};
    this.add("starts", 1);
  }

  get day() {
    return (this.days[today()] ??= { calls: 0, messages: 0, alarms: 0, starts: 0, rowsRead: 0, rowsWritten: 0, ownRows: 0, errors: {} });
  }

  add(what, n) {
    this.day[what] += n;
    this.timer ??= setTimeout(() => {
      this.timer = undefined;
      this.day.ownRows += 1;
      try {
        this.sql.exec("CREATE TABLE IF NOT EXISTS test_count (id INTEGER PRIMARY KEY, data TEXT NOT NULL)");
        this.sql.exec("INSERT OR REPLACE INTO test_count (id, data) VALUES (1, ?)", JSON.stringify(this.days));
      } catch {
        // The free day is used up. The next change stores the count.
      }
    }, STORE_AFTER_MS);
  }

  async entry(name, fn) {
    this.add(name === "webSocketMessage" ? "messages" : name === "alarm" ? "alarms" : "calls", 1);
    this.running += 1;
    try {
      return await fn();
    } catch (err) {
      const text = `${name}: ${String(err?.message ?? err).slice(0, 120)}`;
      this.day.errors[text] = (this.day.errors[text] ?? 0) + 1;
      throw err;
    } finally {
      this.running -= 1;
      // A statement knows its rows once it has been read to its end: that is so when no call runs.
      if (this.running === 0) {
        for (const cursor of this.cursors.splice(0)) {
          this.add("rowsRead", cursor.rowsRead);
          this.add("rowsWritten", cursor.rowsWritten);
        }
      }
    }
  }
}

/** `Base`, a class of Durable Objects, with every call into it counted in `count`; `inner` are the methods that only it calls. */
function counted(Base, inner = []) {
  class Counted extends Base {
    constructor(ctx, env) {
      const count = new Count(ctx.storage);
      super(ctx, env);
      this.count = count;
    }
  }
  for (let p = Base.prototype; p !== DurableObject.prototype; p = Object.getPrototypeOf(p)) {
    for (const name of Object.getOwnPropertyNames(p)) {
      if (Object.hasOwn(Counted.prototype, name) || inner.includes(name)) continue;
      Counted.prototype[name] = function (...args) {
        return this.count.entry(name, () => Base.prototype[name].apply(this, args));
      };
    }
  }
  return Counted;
}

/** The hub's one object. */
export class Control extends counted(
  class extends router.Control {
    /** Makes the hub do at its next alarm, now, what it does once a day: "copy" (of the index) or "cleanup". */
    testDue(what) {
      const { app } = this;
      const at = Date.now();
      app.db.setMeta("maint", { ...app.maintenance.state(at), [what === "copy" ? "nextCheckpoint" : "nextGc"]: at });
      return this.ctx.storage.setAlarm(at);
    }

    testState() {
      const { app } = this;
      const at = Date.now();
      const daily = app.maintenance.state(at);
      const spaces = app.files.namespaces();
      return {
        // The hub notes how far each copy of an index goes once the copy is written.
        copied: spaces.every((n) => daily.checkpoints[n.id] === n.head_seq),
        cleaned: !daily.gcRunning && daily.nextGc > at,
        failures: daily.failures ?? 0,
        databaseBytes: this.ctx.storage.sql.databaseSize,
        files: Object.fromEntries(spaces.map((n) => [n.id, n.tracked_files])),
        starts: Object.values(this.count.days).reduce((sum, day) => sum + day.starts, 0),
      };
    }

    testDays() {
      return this.count.days;
    }
  },
) {}

/** The objects that hold the files where R2 is off. */
export class Blobs extends counted(
  class extends router.Blobs {
    testDays() {
      return this.count.days;
    }
  },
  ["answer", "make", "rows", "slice", "insert", "store"],
) {}

/**
 * A free day that is used up, for a trial on this computer (`--local`): after `requests` requests no call reaches an object
 * any more, until the time `until`. Cloudflare does the real thing by itself, and no real deploy sets this variable.
 */
let asked = 0;
function onATestDay(env) {
  const day = env.LUNAFOLD_TEST_DAY === undefined ? null : JSON.parse(env.LUNAFOLD_TEST_DAY);
  if (day === null || Date.now() >= day.until || ++asked <= day.requests) return env;
  const refuse = async () => {
    throw new Error("the pretended free day is used up");
  };
  const refused = { getByName: () => new Proxy({}, { get: () => refuse }) };
  return { ...env, CONTROL: refused, ...(env.BLOBS === undefined ? {} : { BLOBS: refused }) };
}

export default {
  async fetch(request, bindings, ctx) {
    const env = onATestDay(bindings);
    const url = new URL(request.url);
    const route = /^\/v1\/test-hub\/([a-z-]+)$/.exec(url.pathname)?.[1];
    if (route === undefined) return router.default.fetch(request, env, ctx);
    if (request.headers.get("authorization") !== `Bearer ${env.LUNAFOLD_TEST_KEY}`) return new Response(null, { status: 404 });
    try {
      return Response.json(await answer(route, env));
    } catch (err) {
      // What Cloudflare itself says, for example past a limit of the free day.
      return Response.json({ platform: String(err?.message ?? err) }, { status: 503 });
    }
  },
};

async function answer(route, env) {
  const control = env.CONTROL.getByName("control");
  switch (route) {
    case "state":
      return control.testState();
    case "counts": {
      const blobs = env.BLOBS === undefined ? [] : Array.from({ length: DEFAULTS.doShards }, (_, shard) => env.BLOBS.getByName(String(shard)).testDays());
      return Promise.all([control.testDays(), ...blobs]);
    }
    case "copy":
    case "cleanup":
      return (await control.testDue(route)) ?? {};
    case "empty-bucket": {
      // One step: Cloudflare removes a bucket only when nothing is in it.
      const page = await env.BUCKET.list({ limit: 1000 });
      if (page.objects.length > 0) await env.BUCKET.delete(page.objects.map((o) => o.key));
      return { more: page.truncated };
    }
    default:
      throw new Error(`no such route: ${route}`);
  }
}
