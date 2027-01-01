// Adding a server: the agreement and the pasted line (src/server-add.ts), and the tables of machine.md §6.2 to §6.7,
// which the tests of install.sh and of setup read their words from.
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterAll, describe, expect, it } from "vitest";
import { DEFAULTS, type EnrollmentCodeResponse } from "../src/index.ts";
import { agentsOn } from "../src/agent-profiles.ts";
import { agreement, isPrivateAddress, pastedLine, type AgreementPart, type PastedLineArgs } from "../src/server-add.ts";

const contractsDir = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const example = <T>(name: string): T => JSON.parse(readFileSync(join(contractsDir, "examples", "files-api", name), "utf8")) as T;

describe("the agents that are on", () => {
  it("can each open a sign-in of their own on a server", () => {
    expect(agentsOn().length).toBeGreaterThan(0);
    for (const agent of agentsOn()) {
      expect(agent.signIn.ways.some((w) => w.way === "own_login" && w.on.includes("machine")), agent.kind).toBe(true);
    }
  });
});

describe("the agreement", () => {
  // The longest name in letters and the longest one in words that a device name can be.
  const names = ["build-box", "a".repeat(32), "a b c d e f g h i j k l m n o pq", null];
  const docker: AgreementPart[][] = [["docker_install"], ["docker_start"], ["docker_install", "docker_start"]];
  const lists: AgreementPart[][] = [...docker, ...docker.map((l): AgreementPart[] => [...l, "gpu_driver"]), ["gpu_driver"]];

  it("is one short sentence for every list of parts, and names the bill only where there is one", () => {
    for (const parts of lists) {
      for (const name of names) {
        for (const address of [undefined, "sam@203.0.113.7", "sam@192.168.1.20"]) {
          const a = agreement(parts, name, address);
          if (a === null) throw new Error("no agreement");
          expect(a.sentence.split(/\s+/).length).toBeLessThanOrEqual(DEFAULTS.agreementWordsMax);
          expect(a.sentence).toContain(name ?? "your server");
          expect(a.sentence.includes("bills")).toBe(address !== "sam@192.168.1.20");
          expect(a.changes).toContain("When Lunafold goes, Docker stays.");
          // NVIDIA's license and the restart are said before the yes, and only where the driver comes.
          expect(/accept NVIDIA's license, and one restart/.test(a.sentence)).toBe(parts.includes("gpu_driver"));
          for (const line of [a.sentence, ...a.changes]) expect(line).toMatch(/^[ -~]+\.$/);
        }
      }
    }
    expect(agreement(["docker_install"], "build-box", "sam@build-box")?.sentence).toBe(
      "Lunafold sets up Docker on build-box. Your provider bills this server.",
    );
    // Nobody has looked at that server yet, so the line of the web app names everything that can change.
    const line = agreement(["docker_install", "docker_start"], null);
    expect(line?.sentence).toBe("Lunafold sets up Docker on your server if it is missing or stopped. Your provider bills that server.");
    expect(line?.changes).toContain("A Docker that is there already starts now, and at every boot from now on.");
  });

  it("is not asked for where the server itself does not change", () => {
    expect(agreement([], "build-box")).toBeNull();
  });

  it("knows a private address in every form that ssh takes", () => {
    const own = ["10.0.0.4", "sam@172.16.0.1", "172.31.9.9", "192.168.1.20", "100.64.0.1", "169.254.1.1", "127.0.0.1", "localhost"];
    own.push("sam@nas.local", "pi.lan", "pi.home.arpa", "::1", "[fd12:3456::1]", "sam@fe80::1%en0");
    for (const a of own) expect(isPrivateAddress(a), a).toBe(true);
    const rented = ["203.0.113.7", "172.15.0.1", "172.32.0.1", "192.169.1.1", "100.128.0.1", "11.0.0.1", "build-box", "sam@example.com"];
    rented.push("2001:db8::1", "[2001:db8::1]", "10.example.com", "local", "sam@local.example.com");
    for (const a of rented) expect(isPrivateAddress(a), a).toBe(false);
  });
});

describe("the pasted line", () => {
  const args: PastedLineArgs = {
    version: "0.2.0",
    sha256: "4f1c9b7e2a6d8035c1e4f7a90b3d6c258e17f4a2b9d05c63817ea2f4c6b0d9e3",
    hub: "https://lunafold-k3x9q2.sam.workers.dev",
    image: "ghcr.io/hazemdawahi/lunafold-machine:0.2.0@sha256:9c1f0a7d5e3b8264f0d1c2a3b4958677e8f9a0b1c2d3e4f5061728394a5b6c7d",
    code: "lfe_EXAMPLEenrollCODEexampleENROLLcodeEXAMPLE00",
  };

  it("is the one of the example, in the form of machine.md §6.6", () => {
    const line = pastedLine(args);
    expect(line).toBe(example<EnrollmentCodeResponse>("EnrollmentCodeResponse.new-line.json").command);
    const form = section("6.6").split("\n").find((l) => l.startsWith("`LUNAFOLD_ENROLL_CODE="));
    const filled = form
      ?.slice(1, -1)
      .replace("<version>", args.version)
      .replace("<sha256>", args.sha256 ?? "")
      .replace("lfe_…", args.code)
      .replace("https://<host>", args.hub)
      .replace("<reference>", args.image ?? "");
    expect(line).toBe(filled);
  });

  it("is not offered when a value is missing or is not in its form", () => {
    const bad: Partial<PastedLineArgs>[] = [
      { version: "0.0.0-dev" },
      { version: "0.0.0" },
      { version: "1.2" },
      { version: "0.2.0;reboot" },
      { sha256: undefined },
      { sha256: "4F1C" },
      { image: undefined },
      { image: "ghcr.io/hazemdawahi/lunafold-machine:0.2.0" },
      { image: `ghcr.io/a'b:0.2.0@sha256:${"0".repeat(64)}` },
      { hub: "http://lunafold.example" },
      { hub: "https://lunafold.example/$(reboot)" },
      { code: "lfe_short" },
    ];
    for (const change of bad) expect(pastedLine({ ...args, ...change }), JSON.stringify(change)).toBeNull();
    expect(pastedLine({ ...args, version: "0.3.0-beta.1" })).toContain("/v0.3.0-beta.1/deploy/install.sh");
  });

  // The line in a real shell, with stand-ins for what fetches and hashes: nothing leaves this computer.
  const dir = mkdtempSync(join(tmpdir(), "lunafold-line-"));
  afterAll(() => rmSync(dir, { recursive: true, force: true }));
  const script = `printf '%s\\n' "code $LUNAFOLD_ENROLL_CODE" "$@"\n`;
  const real = pastedLine({ ...args, sha256: createHash("sha256").update(script).digest("hex") }) ?? "";
  const temp = join(dir, "temp");
  const standIn = (name: string, body: string): void => {
    writeFileSync(join(dir, name), `#!/bin/sh\n${body}\n`);
    chmodSync(join(dir, name), 0o755);
  };
  writeFileSync(join(dir, "install.sh"), script);
  standIn("mktemp", `: > '${temp}'; echo '${temp}'`);
  standIn("sha256sum", 'openssl dgst -sha256 -r "$1"');
  const paste = (curl: string, wget: string): { stdout: string; stderr: string } => {
    standIn("curl", curl);
    standIn("wget", wget);
    const run = spawnSync("sh", ["-c", real], { encoding: "utf8", env: { PATH: `${dir}:/usr/bin:/bin` } });
    expect(existsSync(temp)).toBe(false);
    return run;
  };
  const fromCurl = `cp '${dir}/install.sh' "$4"`;
  const fromWget = `cp '${dir}/install.sh' "$2"`;
  const answer = [`code ${args.code}`, "--router-url", args.hub, "--image", args.image, "--install-docker", "--gpu", ""].join("\n");

  it("is one command of a form that every shell knows, fish too", () => {
    expect(real).toMatch(/^LUNAFOLD_ENROLL_CODE=\S+ sh -c '[^']+'$/);
  });

  it("runs install.sh with the code in the environment and not in the arguments", () => {
    execFileSync("sh", ["-n", "-c", real]);
    expect(paste(fromCurl, "exit 1")).toMatchObject({ stdout: answer, stderr: "" });
    expect(paste("echo 'curl: not found' >&2; exit 127", fromWget)).toMatchObject({ stdout: answer, stderr: "" });
  });

  it("runs nothing that did not arrive whole, and says so", () => {
    const broken = [paste("exit 22", "exit 4"), paste(`${fromCurl}; echo reboot >> "$4"`, "exit 1"), paste('head -c 9 /dev/zero > "$4"; exit 18', "exit 1")];
    for (const run of broken) {
      expect(run).toMatchObject({ stdout: "", stderr: "x   install.sh did not arrive whole. This server needs curl and the internet.\n" });
    }
  });
});

const machineMd = readFileSync(join(contractsDir, "machine.md"), "utf8");
/** The text of one section of machine.md. */
function section(number: string): string {
  const at = machineMd.indexOf(`\n### ${number} `);
  const end = machineMd.indexOf("\n### ", at + 1);
  return machineMd.slice(at, end === -1 ? undefined : end);
}
/** The rows of the table with this head: a list of cells each. */
function table(number: string, ...head: string[]): string[][] {
  const lines = section(number).split("\n").map((l) => l.trim());
  const at = lines.indexOf(`| ${head.join(" | ")} |`);
  const rows: string[][] = [];
  for (const line of lines.slice(at + 2)) {
    if (at === -1 || !line.startsWith("|")) break;
    rows.push(line.slice(1, -1).split(/(?<!\\)\|/).map((cell) => cell.trim()));
  }
  expect(rows.length, `machine.md §${number}: ${head.join(", ")}`).toBeGreaterThan(0);
  return rows;
}
const words = (cell: string | undefined): string[] => [...(cell ?? "").matchAll(/`([^`]+)`/g)].map((m) => m[1] ?? "");
const word = (cell: string | undefined): string => words(cell)[0] ?? "";

describe("the tables of machine.md §6", () => {
  const facts = table("6.2", "Key", "Values", "What it says");
  const outcomes = table("6.3", "Outcome", "When", "Line", "Command", "Next");
  const ends = table("6.3", "Outcome", "When", "Line", "Command");
  const notes = table("6.3", "Note", "When", "Line");
  const stops = table("6.7", "Stop", "When", "Line", "Command");

  it("name every fact once, from check to end, with its words", () => {
    const keys = facts.map((r) => word(r[0]));
    expect(keys[0]).toBe("check");
    expect(keys.at(-1)).toBe("end");
    expect(new Set(keys).size).toBe(keys.length);
    for (const [key, values] of facts) expect(words(values).length > 0 || ["text", "number", "name", "address"].includes(values ?? ""), key).toBe(true);
    const valuesOf = (key: string): string[] => words(facts.find((r) => word(r[0]) === key)?.[1]);
    expect(valuesOf("who")).toEqual(table("6.5", "`state`", "While").map((r) => word(r[0])));
    expect(valuesOf("family")).toEqual(["apt", ...table("6.4", "Family", "Names", "Command").map((r) => word(r[0]))]);
  });

  it("give each outcome one plain line, and a command exactly where the line ends with a colon", () => {
    const known = ["{hub}", "{hub_there}", "{registry}", "{disk}", "{min}", "{memory}", "{reason}", "{dir}", "{container}", "{volumes}"];
    const ofAdd = ["{name}", "{address}", "{typed}", "{user}", "{host}", "{server}", "{quoted}", "{reason}", "{container}", "{env}", "{maker}", "{prefix}", "{size}", "{free}", "{most}"];
    const all = [...outcomes, ...ends, ...stops];
    expect(new Set(all.map((r) => word(r[0]))).size).toBe(all.length);
    for (const [rows, names] of [[[...outcomes, ...ends, ...notes], known], [stops, ofAdd]] as const) {
      for (const [cell, , line = "", command = ""] of rows) {
        expect(line, cell).toMatch(/^[ -~]*[.:]$/);
        if (!notes.some((n) => n[0] === cell)) expect(command !== "", cell).toBe(line.endsWith(":"));
        for (const [placeholder] of `${line} ${command}`.matchAll(/\{[^}]*\}/g)) expect(names, `${cell} ${placeholder}`).toContain(placeholder);
      }
    }
  });

  it("say what an add does next, and keep the line short where it goes on", () => {
    for (const [cell, , line = "", , next = ""] of outcomes) {
      expect(["stop", "wait", "install", "sign-in"], cell).toContain(next);
      if (next === "install" || next === "sign-in") expect(line.length, cell).toBeLessThanOrEqual(60);
    }
  });

  it("use only numbers that config.md §9 has", () => {
    const text = ["6.1", "6.2", "6.3", "6.4", "6.5", "6.7", "6.8"].map(section).join("\n");
    const named = new Set([...text.matchAll(/`([a-z][A-Za-z]+(?:Ms|Mb|MaxS|WaitS|TimeoutS|Max|Chars|Bytes))`/g)].map((m) => m[1] ?? ""));
    expect(named.size).toBeGreaterThan(12);
    for (const name of named) expect(DEFAULTS, name).toHaveProperty(name);
  });
});
