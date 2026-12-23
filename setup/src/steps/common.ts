import type { Arch } from "../contract.ts";
import { type Ctx, routerUrl } from "../context.ts";
import { SetupError } from "../errors.ts";
import type { Problem, RouterClient, Wrangler } from "../io/types.ts";
import { platformOf } from "../platform/index.ts";

/** A value an earlier step must have produced; a missing one is a bug, not an owner error. */
export function need<T>(value: T | undefined | null, what: string): T {
  if (value === undefined || value === null) throw new Error(`internal: ${what} is not set`);
  return value;
}

/** What only the person can put right. `code` is the stop's, where nobody presses Enter. */
export interface Trouble extends Problem {
  code: string;
  /** What to do before Enter. */
  fix: string;
}

/** Says what went wrong and waits for Enter. Without a terminal, or at the end of its input, it is a stop. */
export async function untilEnter(ctx: Ctx, { code, ...problem }: Trouble, stopFix = "run the same command again."): Promise<void> {
  const { io } = ctx;
  const stop = new SetupError(code, problem.what, stopFix, { why: problem.why });
  if (!io.prompt.interactive) throw stop;
  io.out.fail(problem);
  await new Promise<void>((resolve, reject) => {
    const quiet = io.keys.listen((key) => {
      if (key !== "enter" && key !== "end") return;
      quiet();
      if (key === "enter") resolve();
      else reject(stop);
    });
  });
}

export const wranglerFor = (ctx: Ctx): Wrangler =>
  ctx.io.wrangler({
    apiToken: ctx.session.cloudflareApiToken ?? null,
    accountId: ctx.state.cloudflare?.accountId ?? null,
    home: ctx.session.cloudflareHome ?? null,
  });

export const routerFor = (ctx: Ctx): RouterClient => ctx.io.router(routerUrl(ctx));

export const laptopArch = (ctx: Ctx): Arch => {
  const a = ctx.io.sys.arch;
  if (a !== "arm64" && a !== "amd64") throw new SetupError("unsupported_platform", `Unsupported CPU architecture ${a}.`);
  return a;
};

export const laptopInfo = (ctx: Ctx) => ({
  name: need(ctx.state.deviceName, "device name"),
  appVersion: ctx.pkg.version,
  os: platformOf(ctx.io).os,
  arch: laptopArch(ctx),
});

/** `ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest>` from release-digests.json, or `--image` in dev mode. */
export function machineImage(ctx: Ctx): string {
  if (ctx.opts.image !== undefined) return ctx.opts.image;
  const ref = ctx.pkg.digests?.image.reference;
  if (ref === undefined) {
    throw new SetupError(
      "image_unknown",
      "This package has no release-digests.json, so the machine image digest is unknown.",
      "Use a published version (`npx lunafold@<version> init`), or pass --image in dev mode.",
    );
  }
  return ref;
}

/** An own server's name in setup's words: its SSH address without the user. */
export const serverName = (host: string): string => host.slice(host.lastIndexOf("@") + 1);

export const machineName = (provider: "fly" | "own"): string => (provider === "fly" ? "Cloud machine" : "Own machine");

export const fmtTime = (ms: number): string => new Date(ms).toISOString().replace("T", " ").replace(/\.\d+Z$/, " UTC");
