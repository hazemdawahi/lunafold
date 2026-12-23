import { PROJECT_URL } from "./contract.ts";

export const REPO = "hazemdawahi/lunafold";
export const RELEASE_DOWNLOAD_BASE = `${PROJECT_URL}/releases/download`;
export const PROJECT_URL_ISSUES = `${PROJECT_URL}/issues`;

/** The systems that setup sets up, by `process.platform`. The parts for Linux are there (platform/linux.ts). */
export const SETS_UP: string[] = ["darwin"];

export const LAUNCHD_LABEL = "com.github.hazemdawahi.lunafold";
/** The systemd user unit (config.md §7). */
export const SYSTEMD_UNIT = "lunafold.service";
/** The hub's name in an account that setups before D-637 gave it; a new hub is `lunafold-<rand6>`. */
export const DEFAULT_WORKER_NAME = "lunafold";
/** The folder that setup makes where it finds none (config.md §7). */
export const NEW_FOLDER = "my-workspace";
export const COMPATIBILITY_DATE = "2026-12-10";
export const RUN_WORKER_FIRST = ["/v1/*", "/dav", "/dav/*", "/share-target"];
export const WEBDAV_USERNAME = "lunafold";

/** install.sh's default container and volume names (machine.md §6): /data, and the agents' homes. */
export const OWN_CONTAINER_NAME = "lunafold-machine";
export const OWN_VOLUME_NAMES = ["lunafold-data", "lunafold-home", "lunafold-users"];

export const CLOUDFLARE_API_BASE = "https://api.cloudflare.com/client/v4";

/**
 * What setup's own Cloudflare sign-in asks for (D-635): the default list of wrangler 4.175.0 without `billing:write`, the
 * right to change what the account pays for. A smaller set waits for a proof on a real account.
 */
export const SIGN_IN_PERMISSIONS = [
  "k2.read",
  "k2.write",
  "account:read",
  "user:read",
  "workers:write",
  "workers_kv:write",
  "workers_routes:write",
  "workers_scripts:write",
  "workers_tail:read",
  "d1:write",
  "pages:write",
  "zone:read",
  "ssl_certs:write",
  "ai:write",
  "ai-search:write",
  "ai-search:run",
  "agent-memory:write",
  "queues:write",
  "pipelines:write",
  "secrets_store:write",
  "artifacts:write",
  "flagship:write",
  "containers:write",
  "cloudchamber:write",
  "connectivity:admin",
  "email_routing:write",
  "email_sending:write",
  "browser:write",
  "challenge-widgets.write",
] as const;

/** machine.md §3.1: setup and `lunafold doctor` warn this long before the deploy token expires. */
export const FLY_TOKEN_WARN_MS = 30 * 24 * 3600 * 1000;

export const SUGGESTED_WEBDAV_APPS = {
  ios: ["Owlfiles", "WebDAV Manager", "FE File Explorer"],
  android: ["Owlfiles", "DAVx⁵"],
};

// Links taken from the vendors' docs (docs/research, and the pages cited in docs/build/C2.md).
export const DASHBOARD = {
  cloudflare: "https://dash.cloudflare.com/",
  r2Overview: (accountId: string) => `https://dash.cloudflare.com/${accountId}/r2/overview`,
  spendLimitsGuide: "https://developers.cloudflare.com/billing/manage/spend-management/",
  edgeCertificates: "https://dash.cloudflare.com/?to=/:account/:zone/ssl-tls/edge-certificates",
  r2TokensGuide: "https://developers.cloudflare.com/r2/api/tokens/",
  bicGuide: "https://developers.cloudflare.com/waf/tools/browser-integrity-check/",
  workersOnboarding: (accountId: string) => `https://dash.cloudflare.com/${accountId}/workers/onboarding`,
  flySpendAlerts: "https://docs.fly.io/about/billing#spend-alerts",
  flyBilling: "https://fly.io/dashboard/personal/billing",
};
