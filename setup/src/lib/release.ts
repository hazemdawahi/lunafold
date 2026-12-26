// Release artifacts (architecture.md §4.2) and `release-digests.json`, written by the release job and shipped in the
// npm package so a replaced GitHub Release asset cannot match (SEC-13). The format is C2's (docs/build/C2.md).
import { RELEASE_DOWNLOAD_BASE, REPO } from "../constants.ts";
import { MACHINE_IMAGE } from "../contract.ts";
import { SetupError } from "../errors.ts";

export const RELEASE_TARGETS = [
  { os: "darwin", arch: "arm64" },
  { os: "darwin", arch: "amd64" },
  { os: "linux", arch: "amd64" },
  { os: "linux", arch: "arm64" },
] as const;
/** In a release only when they were signed (D-864). */
export const SIGNED_TARGETS = [
  { os: "windows", arch: "amd64" },
  { os: "windows", arch: "arm64" },
] as const;

export interface ReleaseDigests {
  schemaVersion: 1;
  version: string;
  repository: string;
  /** Archive file name → lowercase hex SHA-256. */
  archives: Record<string, string>;
  image: {
    repository: string;
    tag: string;
    /** `sha256:<64 hex>` */
    digest: string;
    /** `<repository>:<tag>@<digest>`: what Fly and Docker run. */
    reference: string;
  };
}

export const archiveName = (version: string, os: string, arch: string): string =>
  `lunafold-${version}-${os}-${arch}.tar.gz`;

export const archiveUrl = (version: string, name: string): string =>
  `${RELEASE_DOWNLOAD_BASE}/v${encodeURIComponent(version)}/${encodeURIComponent(name)}`;

export const imageReference = (version: string, digest: string): string => `${MACHINE_IMAGE}:${version}@${digest}`;

const HEX64 = /^[0-9a-f]{64}$/;
const SEMVER = /^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/;

function bad(why: string): SetupError {
  return new SetupError(
    "release_digests_invalid",
    `release-digests.json is invalid: ${why}.`,
    "Reinstall the package (`npx lunafold@<version> init` with the exact version).",
  );
}

/** Parses and checks `release-digests.json` against the package version. */
export function parseReleaseDigests(text: string, packageVersion: string): ReleaseDigests {
  let o: unknown;
  try {
    o = JSON.parse(text);
  } catch {
    throw bad("not JSON");
  }
  const d = o as Partial<ReleaseDigests>;
  if (typeof d !== "object" || d === null || d.schemaVersion !== 1) throw bad("unknown schemaVersion");
  if (typeof d.version !== "string" || !SEMVER.test(d.version)) throw bad("version");
  if (d.version !== packageVersion) throw bad(`version ${d.version} does not match the package version ${packageVersion}`);
  if (d.repository !== REPO) throw bad("repository");
  if (typeof d.archives !== "object" || d.archives === null) throw bad("archives");
  for (const t of [...RELEASE_TARGETS, ...SIGNED_TARGETS]) {
    const name = archiveName(d.version, t.os, t.arch);
    const sum = (d.archives as Record<string, unknown>)[name];
    if (sum === undefined && t.os === "windows") continue;
    if (typeof sum !== "string" || !HEX64.test(sum)) throw bad(`no SHA-256 for ${name}`);
  }
  const img = d.image;
  if (typeof img !== "object" || img === null) throw bad("image");
  if (img.repository !== MACHINE_IMAGE || img.tag !== d.version) throw bad("image repository or tag");
  if (typeof img.digest !== "string" || !/^sha256:[0-9a-f]{64}$/.test(img.digest)) throw bad("image digest");
  if (img.reference !== imageReference(d.version, img.digest)) throw bad("image reference");
  return d as ReleaseDigests;
}
