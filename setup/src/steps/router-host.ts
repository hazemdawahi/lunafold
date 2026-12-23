// Step 2c: the Worker name and the router host: `<worker>.<subdomain>.workers.dev`, or a custom domain (D-47).
import { DASHBOARD, DEFAULT_WORKER_NAME } from "../constants.ts";
import { type Ctx, persist } from "../context.ts";
import { SetupError } from "../errors.ts";
import { rand6, validateHost, validateSubdomain, validateWorkerName } from "../lib/names.ts";
import { withRetry } from "../lib/retry.ts";
import { cloudflareFor, need } from "./common.ts";

async function chooseWorkerName(ctx: Ctx): Promise<string> {
  const { io, opts } = ctx;
  const cf = cloudflareFor(ctx);
  const accountId = need(ctx.state.cloudflare, "Cloudflare account").accountId;
  const exists = (n: string) => withRetry(io.clock, () => cf.workerExists(accountId, n));
  if (opts.recover) {
    const name =
      opts.workerName ??
      (await io.prompt.text("Worker name of your Lunafold router", { default: DEFAULT_WORKER_NAME, validate: validateWorkerName }));
    if (!(await exists(name))) {
      throw new SetupError("worker_not_found", `No Worker named "${name}" in this account.`, "Check the name, or run init without --recover.");
    }
    return name;
  }
  let name = opts.workerName ?? DEFAULT_WORKER_NAME;
  for (;;) {
    if (!(await exists(name))) return name;
    io.out.warn(`A Worker named "${name}" already exists in this Cloudflare account.`);
    const choice = await io.prompt.select(
      "What should setup do?",
      [
        { value: "rename", label: "Use another name for the Lunafold router" },
        { value: "recover", label: "It is my Lunafold router: take it over with this Mac (recovery revokes its devices)" },
        { value: "stop", label: "Stop" },
      ],
      "rename",
    );
    if (choice === "stop") throw new SetupError("aborted", "Stopped at your request.");
    if (choice === "recover") {
      opts.recover = true;
      return name;
    }
    name = await io.prompt.text("Worker name", { default: `lunafold-${rand6(io.random.bytes)}`, validate: validateWorkerName });
  }
}

async function chooseDomain(ctx: Ctx): Promise<string | null> {
  const { io, opts, state } = ctx;
  if (opts.domain !== undefined) return opts.domain;
  if (state.router !== undefined) return state.router.customDomain ? state.router.host : null;
  const custom = await io.prompt.confirm(
    opts.recover
      ? "Is your Lunafold router on a custom domain of yours? (No: its address ends in workers.dev. Passkeys work at that address alone.)"
      : "Serve Lunafold on a custom domain of yours instead of workers.dev? (Recommended when a WebDAV app gets blocked by Cloudflare's browser check.)",
    false,
  );
  if (!custom) return null;
  return (await io.prompt.text("Host name (for example files.example.com)", { validate: validateHost })).toLowerCase();
}

async function workersDevSubdomain(ctx: Ctx, accountId: string): Promise<string> {
  const { io } = ctx;
  const cf = cloudflareFor(ctx);
  const existing = await withRetry(io.clock, () => cf.getWorkersSubdomain(accountId));
  if (existing !== null) return existing;
  io.out.info("This Cloudflare account has no workers.dev subdomain yet; it is shared by all your Workers.");
  const suggestion =
    (ctx.state.cloudflare?.accountName ?? "")
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 40) || `lunafold-${rand6(io.random.bytes)}`;
  for (;;) {
    const name = await io.prompt.text("workers.dev subdomain (https://<name>.workers.dev)", {
      default: validateSubdomain(suggestion) === null ? suggestion : `lunafold-${rand6(io.random.bytes)}`,
      validate: validateSubdomain,
    });
    if (!(await withRetry(io.clock, () => cf.subdomainAvailable(accountId, name)))) {
      io.out.warn(`${name}.workers.dev is taken; choose another name.`);
      continue;
    }
    await withRetry(io.clock, () => cf.createWorkersSubdomain(accountId, name));
    io.out.success(`Registered ${name}.workers.dev.`);
    return name;
  }
}

export async function routerHost(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  const accountId = need(state.cloudflare, "Cloudflare account").accountId;
  const workerName = state.router?.workerName ?? (await chooseWorkerName(ctx));
  const domain = await chooseDomain(ctx);
  let host: string;
  let zoneId: string | undefined;
  if (domain !== null) {
    const zone = await withRetry(io.clock, () => cloudflareFor(ctx).findZone(accountId, domain));
    if (zone === null) {
      throw new SetupError(
        "zone_not_found",
        `No zone in this Cloudflare account holds ${domain}.`,
        "Add the domain to Cloudflare first, or run setup without a custom domain.",
      );
    }
    host = domain;
    zoneId = zone.id;
  } else {
    host = `${workerName}.${await workersDevSubdomain(ctx, accountId)}.workers.dev`;
  }
  const previous = state.router?.host;
  if (previous !== undefined && previous !== host && state.bootstrap !== undefined) {
    throw new SetupError(
      "host_change_unsupported",
      `The router already runs at ${previous}; passkeys are bound to that host name.`,
      "Keep the current host (re-run without --domain), or set up a new deployment.",
    );
  }
  state.router = {
    ...state.router,
    workerName,
    host,
    customDomain: domain !== null,
    ...(zoneId !== undefined ? { zoneId } : {}),
  };
  if (domain === null) delete state.router.zoneId;
  await persist(ctx);
  io.out.success(`Router address: https://${host}`);
  if (domain !== null && previous === undefined) {
    io.out.info("Passkeys are bound to this host name: changing it later means registering passkeys again.");
    // webdav.md §11: on the owner's own zone a configuration rule can skip Browser Integrity Check for WebDAV clients.
    io.out.info(
      `If a WebDAV app gets Cloudflare error 1010 at https://${host}/dav/, add a configuration rule to this zone that turns off Browser Integrity Check for URI paths starting with /dav/: ${DASHBOARD.bicGuide}`,
    );
  }
}
