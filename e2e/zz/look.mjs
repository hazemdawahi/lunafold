import { DatabaseSync } from "node:sqlite";
import { createHash } from "node:crypto";
import { readdirSync, readFileSync, existsSync } from "node:fs";
import { join } from "node:path";
const base = "e2e/.state";
for (const run of readdirSync(base)) {
  const dir = join(base, run);
  if (!existsSync(join(dir, "logs"))) continue;
  const all = readdirSync(dir, { recursive: true }).map(String);
  const tokens = all.filter((p) => p.endsWith("device-token")).map((p) => [p, createHash("sha256").update(readFileSync(join(dir, p), "utf8").trim()).digest("hex")]);
  console.log("RUN", run, "token files", tokens.map(([p]) => p).join(" "));
  for (const f of all.filter((p) => p.endsWith(".sqlite"))) {
    try {
      const db = new DatabaseSync(join(dir, f));
      if (db.prepare("SELECT count(*) AS c FROM sqlite_master WHERE name = 'cred'").get().c === 0) continue;
      console.log("DB", f);
      for (const r of db.prepare("SELECT hash, kind, subject, state, created_at, expires_at FROM cred").all()) console.log("CRED", r.kind, r.subject, r.state, r.created_at, r.expires_at, tokens.filter(([, h]) => h === r.hash).map(([p]) => p).join(" "));
      for (const r of db.prepare("SELECT id, data FROM device").all()) { const d = JSON.parse(r.data); console.log("DEVICE", r.id, d.name, d.kind, "revoked", d.revokedAt, "seen", d.lastSeenAt, "created", d.createdAt); }
      for (const r of db.prepare("SELECT n, chain, data FROM trust ORDER BY chain, n").all()) { const l = JSON.parse(JSON.parse(r.data).text); console.log("LIST", r.chain, r.n, l.machines.map((m) => `${m.id}=${m.name}`).join(" ")); }
      for (const r of db.prepare("SELECT key, value FROM meta WHERE key LIKE 'trust_token_at%'").all()) console.log("ASKED", r.key, r.value);
    } catch (e) { console.log("ERR", f.slice(-40), e.message); }
  }
}
