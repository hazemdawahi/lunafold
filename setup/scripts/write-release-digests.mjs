#!/usr/bin/env node
// Writes release-digests.json (format: docs/build/C2.md) from the release's archives, four or six, and the machine image
// digest. Run by the release job; the file ships inside the npm package (architecture.md §4.2, SEC-13).
import { createHash } from "node:crypto";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";

const REPOSITORY = "hazemdawahi/lunafold";
const IMAGE = "ghcr.io/hazemdawahi/lunafold-machine";
const TARGETS = [
  ["darwin", "arm64"],
  ["darwin", "amd64"],
  ["linux", "amd64"],
  ["linux", "arm64"],
];
// Signed, or not in the release at all (contracts/DECISIONS.md D-864).
const SIGNED_TARGETS = [
  ["windows", "amd64"],
  ["windows", "arm64"],
];

function fail(message) {
  process.stderr.write(`write-release-digests: ${message}\n`);
  process.exit(1);
}

const { values } = parseArgs({
  options: {
    version: { type: "string" },
    dist: { type: "string" },
    "image-digest": { type: "string" },
    out: { type: "string", default: "release-digests.json" },
  },
});
const version = values.version ?? fail("--version is required");
const dist = resolve(values.dist ?? fail("--dist is required"));
const digest = values["image-digest"] ?? fail("--image-digest is required");
if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(version)) fail(`bad version ${version}`);
if (!/^sha256:[0-9a-f]{64}$/.test(digest)) fail(`bad image digest ${digest}`);

const archives = {};
const nameOf = ([os, arch]) => `lunafold-${version}-${os}-${arch}.tar.gz`;
const signed = SIGNED_TARGETS.some((target) => existsSync(join(dist, nameOf(target)))) ? SIGNED_TARGETS : [];
for (const target of [...TARGETS, ...signed]) {
  const name = nameOf(target);
  let bytes;
  try {
    bytes = readFileSync(join(dist, name));
  } catch {
    fail(`${join(dist, name)} not found`);
  }
  archives[name] = createHash("sha256").update(bytes).digest("hex");
}

const doc = {
  schemaVersion: 1,
  version,
  repository: REPOSITORY,
  archives,
  image: { repository: IMAGE, tag: version, digest, reference: `${IMAGE}:${version}@${digest}` },
};
writeFileSync(resolve(values.out), `${JSON.stringify(doc, null, 2)}\n`);
process.stdout.write(`write-release-digests: ${resolve(values.out)}\n`);
