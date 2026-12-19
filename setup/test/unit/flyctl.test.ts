// flyctl and Homebrew as setup runs them (src/io/tools.ts, DECISIONS.md D-130): `fly auth whoami` is signed in by its
// exit code alone (a failed one is only matched for "No access token"), and of `fly auth login` only the sign-in address
// shows; the rest of their output names the account's email.
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { nodeExec } from "../../src/io/exec.ts";
import { flyctl } from "../../src/io/tools.ts";
import { fakeExec } from "../helpers/fake-exec.ts";

const FLY = { fly: "/opt/homebrew/bin/fly" };
const BREW = { brew: "/opt/homebrew/bin/brew" };

describe("flyctl sign-in", () => {
  it("`fly auth whoami` exits 0 within the HTTP limit: signed in; flyctl's \"No access token\" or no flyctl: signed out", async () => {
    const yes = fakeExec(() => ({ stdout: "owner@example.com\n" }), FLY);
    expect(await flyctl(yes.exec).loginState()).toBe("signed-in");
    expect(yes.ran).toEqual([{ cmd: "/opt/homebrew/bin/fly", args: ["auth", "whoami"], opts: { timeoutMs: DEFAULTS.setupHttpTimeoutMs } }]);
    const no = fakeExec(() => ({ code: 1, stderr: "Error: No access token available. Please login with 'flyctl auth login'\n" }), FLY);
    expect(await flyctl(no.exec).loginState()).toBe("signed-out");
    expect(no.ran).toHaveLength(1);
    const missing = fakeExec();
    expect(await flyctl(missing.exec).loginState()).toBe("signed-out");
    expect(missing.ran).toEqual([]);
  });

  it("another whoami failure (the network, Fly's API) is tried once more, then unknown; one past the time limit is not tried again", async () => {
    let n = 0;
    const offline = { code: 1, stderr: 'Error: Post "https://api.fly.io/graphql": dial tcp: lookup api.fly.io: no such host\n' };
    const flaky = fakeExec(() => (++n === 1 ? offline : { stdout: "owner@example.com\n" }), FLY);
    expect(await flyctl(flaky.exec).loginState()).toBe("signed-in");
    expect(flaky.ran).toHaveLength(2);
    const down = fakeExec(() => offline, FLY);
    expect(await flyctl(down.exec).loginState()).toBe("unknown");
    expect(down.ran).toHaveLength(2);
    const slow = fakeExec(() => ({ code: 1, timedOut: true }), FLY);
    expect(await flyctl(slow.exec).loginState()).toBe("unknown");
    expect(slow.ran).toHaveLength(1);
  });

  it("`fly auth login` passes on the sign-in address once, and nothing else of its output", async () => {
    const { exec, ran } = fakeExec((r) => {
      const out = r.opts.onOutput;
      out?.("Opening browser to url \u001b[1mhttps://fly.io/app/auth/cli/", "stdout");
      out?.("4f1c0d9e2b\u001b[0m\n", "stdout");
      out?.("Waiting for session...⣽\rWaiting for session...⣻\r", "stderr");
      out?.("failed opening browser. Copy the url (https://fly.io/app/auth/cli/4f1c0d9e2b) into a browser and continue\n", "stderr");
      out?.("successfully logged in as owner@example.com", "stdout");
      return { code: 0 };
    }, FLY);
    const urls: string[] = [];
    await flyctl(exec).login(600_000, (u) => urls.push(u));
    expect(urls).toEqual(["https://fly.io/app/auth/cli/4f1c0d9e2b"]);
    expect(ran).toHaveLength(1);
    expect(ran[0]).toMatchObject({ cmd: "/opt/homebrew/bin/fly", args: ["auth", "login"], opts: { timeoutMs: 600_000 } });
    expect(ran[0]?.opts.inherit).toBeUndefined();
  });

  it("a failed sign-in or sign-out names flyctl's error line, without an email address", async () => {
    const failed = fakeExec(() => ({ code: 1, stderr: "Waiting for session...\nError: owner@example.com: Login expired, please try again\n" }), FLY);
    await expect(flyctl(failed.exec).login(1000, () => undefined)).rejects.toMatchObject({
      code: "flyctl_failed",
      message: "The Fly sign-in failed (`fly auth login` exited with 1).\nError: (email): Login expired, please try again",
    });
    const out = fakeExec(() => ({}), FLY);
    await flyctl(out.exec).logout();
    expect(out.ran).toEqual([{ cmd: "/opt/homebrew/bin/fly", args: ["auth", "logout"], opts: { timeoutMs: DEFAULTS.setupHttpTimeoutMs } }]);
    await expect(flyctl(fakeExec(() => ({ code: 2 }), FLY).exec).logout()).rejects.toMatchObject({
      code: "flyctl_failed",
      message: "Signing out of Fly failed (`fly auth logout` exited with 2).",
    });
    await expect(flyctl(fakeExec().exec).login(1000, () => undefined)).rejects.toMatchObject({ code: "flyctl_missing" });
  });
});

describe("flyctl from Homebrew", () => {
  it("Homebrew is `brew` on PATH; `brew install flyctl` is attached to the terminal so its progress shows", async () => {
    const path: Record<string, string> = { ...BREW };
    const { exec, ran } = fakeExec((r) => {
      if (r.args[0] === "install") path.fly = "/opt/homebrew/bin/fly";
      return {};
    }, path);
    expect(await flyctl(exec).brewAvailable()).toBe(true);
    await flyctl(exec).install();
    expect(ran).toEqual([{ cmd: "/opt/homebrew/bin/brew", args: ["install", "flyctl"], opts: { inherit: true } }]);
    expect(await flyctl(fakeExec().exec).brewAvailable()).toBe(false);
  });

  it("a `brew` off PATH counts in Homebrew's own folders, and a flyctl it installs off PATH runs from Homebrew's bin", async () => {
    for (const brew of ["/opt/homebrew/bin/brew", "/usr/local/bin/brew"]) {
      expect(await flyctl(fakeExec(() => ({}), { [brew]: brew }).exec).brewAvailable()).toBe(true);
    }
    const path: Record<string, string> = { brew: "/Users/owner/bin/brew" };
    const { exec, ran } = fakeExec((r) => {
      if (r.args[0] === "install") path["/opt/homebrew/bin/flyctl"] = "/opt/homebrew/bin/flyctl";
      return r.args[0] === "--prefix" ? { stdout: "/opt/homebrew\n" } : {};
    }, path);
    const f = flyctl(exec);
    await f.install();
    expect(await f.available()).toBe(true);
    await f.login(1000, () => undefined);
    expect(ran.map((r) => [r.cmd, ...r.args].join(" "))).toEqual([
      "/Users/owner/bin/brew install flyctl",
      "/Users/owner/bin/brew --prefix",
      "/opt/homebrew/bin/flyctl auth login",
    ]);
  });

  it("a flyctl Homebrew installed where setup cannot find it: says so in plain words", async () => {
    const { exec } = fakeExec((r) => (r.args[0] === "--prefix" ? { stdout: "/opt/homebrew\n" } : {}), BREW);
    await expect(flyctl(exec).install()).rejects.toMatchObject({
      code: "flyctl_missing",
      message: "Homebrew installed flyctl, but setup cannot find it: it is neither on your PATH nor in /opt/homebrew/bin.",
    });
  });

  it("a failed install says so in plain words", async () => {
    await expect(flyctl(fakeExec(() => ({ code: 1 }), BREW).exec).install()).rejects.toMatchObject({
      code: "flyctl_install_failed",
      message: "Homebrew could not install flyctl (`brew install flyctl` exited with 1; its output is above).",
    });
  });
});

describe("fly tokens create org", () => {
  it("stops after setupHttpTimeoutMs and says so in plain words", async () => {
    const { exec, ran } = fakeExec(() => ({ code: 1, timedOut: true }), FLY);
    await expect(flyctl(exec).createOrgToken("personal", "lunafold-setup", 24)).rejects.toMatchObject({
      code: "flyctl_timeout",
      message: `\`fly tokens create org\` did not answer within ${DEFAULTS.setupHttpTimeoutMs / 1000} seconds.`,
    });
    expect(ran[0]?.opts).toEqual({ timeoutMs: DEFAULTS.setupHttpTimeoutMs });
  });
});

describe("node exec time limit", () => {
  it("stops a child that runs past timeoutMs and marks the result timedOut", async () => {
    const exec = nodeExec({ PATH: "/usr/bin:/bin" });
    expect(await exec.run("/bin/sleep", ["5"], { timeoutMs: 50 })).toMatchObject({ code: 1, timedOut: true });
    expect(await exec.run("/bin/sh", ["-c", "exit 3"], { timeoutMs: 5000 })).toEqual({ code: 3, stdout: "", stderr: "" });
  });
});

describe("node exec output as it arrives", () => {
  it("hands each piece of stdout and stderr to onOutput, and still captures it", async () => {
    const seen: string[] = [];
    const r = await nodeExec({ PATH: "/usr/bin:/bin" }).run("/bin/sh", ["-c", "echo out; echo err >&2"], {
      onOutput: (text, stream) => seen.push(`${stream}: ${text}`),
    });
    expect(r).toEqual({ code: 0, stdout: "out\n", stderr: "err\n" });
    expect(seen.sort()).toEqual(["stderr: err\n", "stdout: out\n"]);
  });
});
