import { PROJECT_URL } from "./contract.ts";

export const REPO = "hazemdawahi/lunafold";
export const RELEASE_DOWNLOAD_BASE = `${PROJECT_URL}/releases/download`;
export const PROJECT_URL_ISSUES = `${PROJECT_URL}/issues`;

export const LAUNCHD_LABEL = "com.github.hazemdawahi.lunafold";
export const DEFAULT_WORKER_NAME = "lunafold";
export const COMPATIBILITY_DATE = "2026-12-10";
export const RUN_WORKER_FIRST = ["/v1/*", "/dav", "/dav/*", "/share-target"];
export const WEBDAV_USERNAME = "lunafold";

/** install.sh's default container and volume names (machine.md §6): /data, and the agents' homes. */
export const OWN_CONTAINER_NAME = "lunafold-machine";
export const OWN_VOLUME_NAMES = ["lunafold-data", "lunafold-home", "lunafold-users"];

export const CLOUDFLARE_API_BASE = "https://api.cloudflare.com/client/v4";

/** machine.md §3.1: setup and `lunafold doctor` warn this long before the deploy token expires. */
export const FLY_TOKEN_WARN_MS = 30 * 24 * 3600 * 1000;

export const SUGGESTED_WEBDAV_APPS = {
  ios: ["Owlfiles", "WebDAV Manager", "FE File Explorer"],
  android: ["Owlfiles", "DAVx⁵"],
};

// Links taken from the vendors' docs (docs/research, and the pages cited in docs/build/C2.md).
export const DASHBOARD = {
  cloudflare: "https://dash.cloudflare.com/",
  r2Overview: "https://dash.cloudflare.com/?to=/:account/r2/overview",
  spendLimitsGuide: "https://developers.cloudflare.com/billing/manage/spend-management/",
  edgeCertificates: "https://dash.cloudflare.com/?to=/:account/:zone/ssl-tls/edge-certificates",
  r2TokensGuide: "https://developers.cloudflare.com/r2/api/tokens/",
  bicGuide: "https://developers.cloudflare.com/waf/tools/browser-integrity-check/",
  workersOnboarding: (accountId: string) => `https://dash.cloudflare.com/${accountId}/workers/onboarding`,
  flySpendAlerts: "https://docs.fly.io/about/billing#spend-alerts",
  flyBilling: "https://fly.io/dashboard/personal/billing",
};
