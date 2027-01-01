import { describe, expect, it } from "vitest";
import { hostOf, nameIn, parseAdd as parse, USAGE } from "../../src/add/args.ts";
import { DEFAULTS } from "../../src/add/io.ts";
import { IMAGE } from "./world.ts";

/** With sessions of our own, as every test from before the switch (config.md §3). */
const parseAdd = (argv: string[], sessions = true) => parse(argv, sessions);
const PLAIN = { address: "sam@build-box", name: undefined, yes: false, key: false, verbose: false, dev: undefined, image: undefined };

describe("the command line", () => {
  it.each<[string[], object]>([
    [["sam@build-box"], PLAIN],
    [["build-box", "-y", "--key", "--verbose"], { ...PLAIN, address: "build-box", yes: true, key: true, verbose: true }],
    [["--name", "Build box", "root@203.0.113.7"], { ...PLAIN, address: "root@203.0.113.7", name: "Build box" }],
    [["sam@[2001:db8::7]"], { ...PLAIN, address: "sam@2001:db8::7" }],
    [["2001:db8::7"], { ...PLAIN, address: "2001:db8::7" }],
    [["sam@build-box", "--dev", "/src/lunafold", "--image", IMAGE], { ...PLAIN, dev: "/src/lunafold", image: IMAGE }],
  ])("%j", (argv, options) => {
    expect(parseAdd(argv)).toEqual(options);
    if (!argv.includes("--key")) expect(parseAdd(argv, false)).toEqual(options);
  });

  it("knows no --key without sessions of our own, and no help names it", () => {
    for (const argv of [["--key"], ["--key", "sk-ant-api03-secret"], ["--key=sk-ant-api03-secret"], ["-y", "--key"]]) {
      expect(parseAdd(["sam@build-box", ...argv], false)).toEqual({ status: 2, text: "Unknown option '--key'. This shows every option: npx lunafold add --help\n" });
    }
    expect(USAGE).not.toContain("--key");
  });

  it("names the one way when there is no address", () => {
    const answer = parseAdd([]);
    expect(answer).toMatchObject({ status: 2, text: expect.stringMatching(/npx lunafold add user@server\n[\s\S]*asks you once/) });
    // No page of the hub makes a line for a server.
    expect(USAGE).not.toMatch(/dashboard|paste/);
    expect(parseAdd(["--help"])).toEqual({ text: USAGE, status: 0 });
    expect(USAGE.split("\n").every((line) => line.length <= 80)).toBe(true);
  });

  it.each([
    ["a second word, which can be a key", ["sam@build-box", "--key", "sk-ant-api03-secret"], /^--key takes no value/],
    ["a second server", ["sam@build-box", "sam@other"], /^Add one server at a time/],
    ["a port", ["sam@build-box:2222"], /~\/\.ssh\/config/],
    ["a port behind brackets", ["sam@[2001:db8::7]:2222"], /~\/\.ssh\/config/],
    ["a port as ssh takes it", ["-p", "2222", "sam@build-box"], /^Another port goes into ~\/\.ssh\/config, as a Port line/],
    ["a key as ssh takes it", ["-i", "secret.pem", "ubuntu@203.0.113.7"], /^A key goes into ~\/\.ssh\/config, as an IdentityFile line/],
    ["an option of ssh in brackets", ["[-v]"], /^That is not an address/],
    ["an option of ssh as the address", ["--", "-oProxyCommand=touch /tmp/x"], /^That is not an address/],
    ["a command in the address", ["sam@box;reboot"], /^That is not an address/],
    ["words around it", ["sam@build box"], /^That is not an address/],
    ["an empty address", [""], /^That is not an address/],
    ["a user without a server", ["ubuntu@"], /^That is not an address of a server\. It looks like user@server\.\n$/],
    ["a name of a control character", ["build-box", "--name", "a\u001b[2Jb"], /^--name takes letters/],
    ["a name that is too long", ["build-box", "--name", "x".repeat(DEFAULTS.deviceNameMaxChars + 1)], /^--name takes letters/],
    ["an image without a checkout", ["build-box", "--image", IMAGE], /^--image goes with --dev/],
    ["an image without its digest", ["build-box", "--dev", ".", "--image", "ghcr.io/lunafold/machine:1.0.0"], /^--image needs a digest/],
    ["an option that nobody knows", ["build-box", "--no-hub"], /^Unknown option '--no-hub'\. This shows every option/],
    ["an option without its value", ["build-box", "--name"], /--help\n$/],
    ["the example as it stands on the dashboard", ["user@server"], /^Put your own server's user and address in place of user@server\.\n$/],
  ])("refuses %s", (_, argv, why) => {
    const answer = parseAdd(argv);
    expect(answer).toMatchObject({ status: 2, text: expect.stringMatching(why) });
    expect("text" in answer && answer.text).not.toMatch(/secret|\u001b/);
    expect("text" in answer && answer.text.trimEnd().split("\n").length).toBe(1);
  });
});

it.each([
  ["sam@build-box", "build-box", "build-box"],
  ["build-box.example.com", "build-box.example.com", "build-box"],
  ["sam@example.com@build-box", "build-box", "build-box"],
  ["sam@203.0.113.7", "203.0.113.7", null],
  ["sam@2001:db8::7", "2001:db8::7", null],
  ["2001:db8::7", "2001:db8::7", null],
  ["fe80::1%en0", "fe80::1%en0", null],
  ["build_box%2", "build_box%2", "build_box-2"],
  [`${"x".repeat(200)}.example.com`, `${"x".repeat(200)}.example.com`, "x".repeat(DEFAULTS.deviceNameMaxChars)],
  ["--", "--", null],
])("knows the host and the name in %s", (address, host, name) => {
  expect(hostOf(address)).toBe(host);
  expect(nameIn(address)).toBe(name);
});
