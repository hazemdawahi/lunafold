// HTTPS for wrangler dev: WebDAV refuses plain http (webdav.md §1, SEC-23), so each run makes its own CA and a
// `localhost` server certificate with `openssl`. Node clients trust the CA per thread (tls.setDefaultCACertificates);
// the Go binaries trust it through LUNAFOLD_TEST_CA_FILE (needs app-runtime, see docs/integration/harness.md).
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { getCACertificates, setDefaultCACertificates } from "node:tls";
import { WINDOWS } from "./paths.ts";

export interface Certificates {
  dir: string;
  caCertPath: string;
  caPem: string;
  keyPath: string;
  certPath: string;
}

/** npm's public registry, whose stand-in on this machine shows this name (npm-stand-in.ts). */
export const NPM_REGISTRY = "registry.npmjs.org";

/** Git for Windows brings one, which stands on no PATH. */
const GITS_OPENSSL = "C:\\Program Files\\Git\\usr\\bin\\openssl.exe";
const OPENSSL = WINDOWS && existsSync(GITS_OPENSSL) ? GITS_OPENSSL : "openssl";

/** Creates `dir` with a CA (valid 2 days) and a server certificate for localhost, 127.0.0.1, ::1 and that stand-in. */
export function makeCertificates(dir: string): Certificates {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const caKey = join(dir, "ca.key");
  const caCertPath = join(dir, "ca.pem");
  const keyPath = join(dir, "server.key");
  const csr = join(dir, "server.csr");
  const certPath = join(dir, "server.pem");
  const ext = join(dir, "server.ext");
  const caExt = join(dir, "ca.ext");
  writeFileSync(
    caExt,
    [
      "[req]",
      "distinguished_name = dn",
      "x509_extensions = v3_ca",
      "prompt = no",
      "[dn]",
      "CN = Lunafold E2E test CA",
      "[v3_ca]",
      "basicConstraints = critical, CA:TRUE",
      "keyUsage = critical, keyCertSign, cRLSign",
      "subjectKeyIdentifier = hash",
      "",
    ].join("\n"),
  );
  writeFileSync(
    ext,
    [
      "basicConstraints = critical, CA:FALSE",
      "keyUsage = critical, digitalSignature, keyEncipherment",
      "extendedKeyUsage = serverAuth",
      `subjectAltName = DNS:localhost, IP:127.0.0.1, IP:::1, DNS:${NPM_REGISTRY}`,
      "subjectKeyIdentifier = hash",
      "authorityKeyIdentifier = keyid",
      "",
    ].join("\n"),
  );
  const openssl = (args: string[]): void => {
    execFileSync(OPENSSL, args, { cwd: dir, stdio: ["ignore", "ignore", "pipe"] });
  };
  openssl(["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", caKey, "-out", caCertPath, "-days", "2", "-config", caExt]);
  openssl(["req", "-new", "-newkey", "rsa:2048", "-nodes", "-keyout", keyPath, "-out", csr, "-subj", "/CN=localhost"]);
  openssl([
    "x509", "-req", "-in", csr, "-CA", caCertPath, "-CAkey", caKey, "-set_serial", `0x${randomSerial()}`,
    "-days", "2", "-sha256", "-extfile", ext, "-out", certPath,
  ]);
  return { dir, caCertPath, caPem: readFileSync(caCertPath, "utf8"), keyPath, certPath };
}

function randomSerial(): string {
  return Array.from({ length: 16 }, () => Math.floor(Math.random() * 16).toString(16)).join("").replace(/^0/, "1");
}

/** Adds `caPem` to the default CA list of this thread (fetch, https, ws). */
export function trustCa(caPem: string): void {
  const current = getCACertificates("default");
  if (current.includes(caPem)) return;
  setDefaultCACertificates([...current, caPem]);
}
