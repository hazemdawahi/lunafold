// Stand-in for `lunafold runner` in the provider server tests: reports its argv and environment, then behaves per
// STANDIN_MODE: "serve" (until SIGTERM, then exit 0), "crash" (exit 3 at once), "crash-once" (crash on the first
// start only), "ignore-term" (ignores SIGTERM), "idle-exit" (exit 0 after STANDIN_IDLE_MS, default 2500 ms).
import { appendFileSync, existsSync, writeFileSync } from "node:fs";

const report = process.env.STANDIN_REPORT;
if (report) appendFileSync(report, `${JSON.stringify({ pid: process.pid, argv: process.argv.slice(2), env: process.env })}\n`);

const mode = process.env.STANDIN_MODE ?? "serve";
const marker = process.env.STANDIN_MARKER;

if (mode === "crash") process.exit(3);
if (mode === "crash-once" && marker && !existsSync(marker)) {
  writeFileSync(marker, "crashed once\n");
  process.exit(3);
}
if (mode === "idle-exit") setTimeout(() => process.exit(0), Number(process.env.STANDIN_IDLE_MS ?? "2500"));
process.on("SIGTERM", () => {
  if (mode === "ignore-term") return;
  setTimeout(() => process.exit(0), 50);
});
setInterval(() => {}, 1000);
