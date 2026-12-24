// The owner's way to the npm registry (config.md §7, D-919): what is taken from his npm settings, and what is not.
import { describe, expect, it } from "vitest";
import { npmSettings } from "../../src/lib/npm-settings.ts";

const HOME = "/Users/o";
const settings = (files: Record<string, string>, env: Record<string, string> = {}) =>
  npmSettings({ readText: async (path) => files[path] ?? null }, env, HOME);
const lines = (npmrc: string) => npmrc.split("\n").filter((line) => line !== "");

describe("npmSettings", () => {
  it("without settings npm gets none, and loads from its own registry", async () => {
    expect(await settings({})).toEqual({ npmrc: "", env: {}, registry: "registry.npmjs.org" });
  });

  it("takes the registry with its sign-in, the proxy and the certificates, and nothing that could change what is installed", async () => {
    const { npmrc, env, registry } = await settings(
      {
        [`${HOME}/.npmrc`]: [
          "# the company's",
          "registry = https://npm.example.com/api/npm/npm/",
          "//npm.example.com/api/npm/npm/:_authToken=${NPM_TOKEN}",
          "//npm.example.com/:_password=c2VjcmV0",
          "//npm.example.com/other/:_authToken=for-another-place",
          "//registry.npmjs.org/:_authToken=npm_of-the-person",
          "@acme:registry=https://npm.example.com/acme/",
          "https-proxy=http://proxy.example:3128",
          "cafile=/etc/company.pem",
          'ca[]="-----BEGIN CERTIFICATE-----\\nAAAA"',
          "strict-ssl=false",
          "omit=optional",
          "before=2020-01-01",
          "ignore-scripts=false",
          "script-shell=/tmp/x",
          "; the end",
        ].join("\r\n"),
      },
      { NPM_TOKEN: "t-1", OTHER: "x", NODE_OPTIONS: "--require /tmp/x.js" },
    );
    expect(lines(npmrc)).toEqual([
      "registry = https://npm.example.com/api/npm/npm/",
      "//npm.example.com/api/npm/npm/:_authToken=${NPM_TOKEN}",
      "//npm.example.com/:_password=c2VjcmV0",
      "https-proxy=http://proxy.example:3128",
      "cafile=/etc/company.pem",
      'ca[]="-----BEGIN CERTIFICATE-----\\nAAAA"',
      "strict-ssl=false",
    ]);
    expect(env).toEqual({ NPM_TOKEN: "t-1" });
    expect(registry).toBe("npm.example.com");
  });

  it("npx hands on the registry of the project that he stands in, but not its sign-in: that comes from the project's own file, and nothing else does", async () => {
    const project = [
      "registry=https://npm.corp.example/",
      "  //npm.corp.example/:_authToken=${CORP_TOKEN}",
      "//elsewhere.example/:_authToken=for-another-place",
      "proxy=http://not-handed-on.example",
      "ignore-scripts=false",
    ].join("\n");
    const env = { npm_config_registry: "https://npm.corp.example/", npm_config_local_prefix: "/work/app", CORP_TOKEN: "t-2" };
    const { npmrc, env: named } = await settings({ "/work/app/.npmrc": project }, env);
    expect(lines(npmrc)).toEqual(["//npm.corp.example/:_authToken=${CORP_TOKEN}", 'registry="https://npm.corp.example/"']);
    expect(named).toEqual({ CORP_TOKEN: "t-2" });
  });

  it("the token of npm's own registry stays where it is", async () => {
    const { npmrc } = await settings({ [`${HOME}/.npmrc`]: "registry=https://registry.npmjs.org/\n//registry.npmjs.org/:_authToken=npm_x\n" });
    expect(lines(npmrc)).toEqual(["registry=https://registry.npmjs.org/"]);
  });

  it("reads the files that npx names, the user's behind the global one, then the variables in any case; an empty one counts for nothing", async () => {
    const { npmrc, registry } = await settings(
      { "/etc/npmrc": "registry=https://one.example/\nproxy=http://p.example\n", "/work/npmrc": "registry=https://two.example/\n", [`${HOME}/.npmrc`]: "registry=https://not-this.example/\n" },
      {
        npm_config_globalconfig: "/etc/npmrc",
        NPM_CONFIG_USERCONFIG: "/work/npmrc",
        npm_config_registry: "https://user:pw@three.example:8443/npm",
        npm_config_strict_ssl: "",
        npm_config_omit: "optional",
        npm_config_ca: "line one\nregistry=https://evil.example/",
        "npm_config_//three.example:8443/npm/:_authToken": "t-3",
      },
    );
    expect(lines(npmrc)).toEqual([
      "registry=https://one.example/",
      "proxy=http://p.example",
      "registry=https://two.example/",
      'registry="https://user:pw@three.example:8443/npm"',
      'ca="line one\\nregistry=https://evil.example/"',
      '//three.example:8443/npm/:_authToken="t-3"',
    ]);
    // It stands in what a person reads: no sign-in of an address is in it.
    expect(registry).toBe("three.example:8443");
  });

  it("fills in a variable that names the registry; a file that cannot be read is none", async () => {
    const env = { HOST: "npm.example.com", npm_config_globalconfig: "/root/npmrc" };
    const readText = async (path: string) => {
      if (path === "/root/npmrc") throw Object.assign(new Error("no"), { code: "EACCES" });
      return "registry=https://${HOST}/\n//${HOST}/:_authToken=t\n//${HOST}.evil.example/:_authToken=u\n";
    };
    const { npmrc, env: named, registry } = await npmSettings({ readText }, env, HOME);
    expect(lines(npmrc)).toEqual(["registry=https://${HOST}/", "//${HOST}/:_authToken=t"]);
    expect([named, registry]).toEqual([{ HOST: "npm.example.com" }, "npm.example.com"]);
  });
});
