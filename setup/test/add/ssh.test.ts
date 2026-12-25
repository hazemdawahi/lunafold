// The one SSH connection of an add: every argument that ssh gets, and what a key that changed, a password or a socket's
// path that is too long do to it (machine.md §6.7).
import { describe, expect, it } from "vitest";
import type { SshCall, SshEnd } from "../../src/add/io.ts";
import { CODE, HUB, IMAGE, KEY, SCRIPT, World } from "./world.ts";

const ALWAYS = [
  "-a -k -x -o ClearAllForwardings=yes -o RemoteCommand=none",
  "-o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -o EscapeChar=none -o LogLevel=ERROR",
  "-o StrictHostKeyChecking=accept-new",
].join(" ");
const QUIET = "-o BatchMode=yes";
/** The arguments of every call as one line; the socket is `SOCKET`. */
const lines = (w: World): string[] =>
  w.calls.map(({ args }) => args.map((a) => a.replace(/"[^"]*\/ssh\/[0-9a-z]+"/, "SOCKET")).join(" "));
const SHARED = "-o ControlMaster=auto -o ControlPersist=600 -o ControlPath=SOCKET";
const INSTALL = `sh -c '{ rm -f ~/.lunafold/install.env; sh ~/.lunafold/install.sh --image ${IMAGE} --env-stdin --report --install-docker --sign-in claude; } < ~/.lunafold/install.env'`;

/** The world with ssh answering `-G` with these lines more, and with `door` in place of its own first calls. */
function configured(w: World, config: string, door: (call: SshCall) => SshEnd | null = () => null): void {
  const io = w.io.bind(w);
  w.io = () => {
    const all = io();
    return {
      ...all,
      ssh: async (call) => {
        if (call.args[0] === "-G") {
          call.onOutput?.(config);
          return { status: 0, errors: "" };
        }
        const end = door(call);
        if (end === null) return all.ssh(call);
        w.calls.push(call);
        return end;
      },
    };
  };
}

describe("the calls of ssh", () => {
  it("are one connection, which is closed at the end", async () => {
    const w = new World();
    w.answers = [""];
    expect(await w.add()).toBe(0);
    const call = `-T ${ALWAYS} ${QUIET} ${SHARED} -- sam@build-box`;
    expect(lines(w)).toEqual([
      "-G -- sam@build-box",
      `${call} true`,
      `${call} sh -s`, // the look
      `${call} sh -s -- look`, // for a GPU
      `${call} sh -s`, // the install, which tells its id in the hub
      "-O exit -o ControlPath=SOCKET -- sam@build-box",
    ]);
    // One socket, with an absolute path.
    const sockets = new Set(w.calls.flatMap(({ args }) => args.filter((a) => a.startsWith("ControlPath="))));
    expect([...sockets]).toEqual([expect.stringMatching(/^ControlPath="\/Users\/sam\/\.lunafold\/ssh\/[0-9a-z]+"$/)]);
    expect(w.calls.some((c) => c.terminal)).toBe(false);
  });

  it("asks on the terminal once where a key is not enough, and never again", async () => {
    const w = new World();
    w.server.door = "password";
    w.answers = [""];
    expect(await w.add()).toBe(0);
    const terminal = w.calls.flatMap((c, i) => (c.terminal ? [i] : []));
    expect(terminal).toEqual([2]);
    expect(lines(w)[2]).toBe(`-T ${ALWAYS} ${SHARED} -- sam@build-box true`);
    for (const [i, line] of lines(w).entries()) if (i !== 2 && /^-tt? /i.test(line)) expect(line).toContain(QUIET);
  });

  it("asks nobody for a password where nobody is", async () => {
    const w = new World();
    w.server.door = "password";
    w.terminal = false;
    expect(await w.add({ yes: true })).toBe(1);
    expect(w.calls.some((c) => c.terminal)).toBe(false);
    expect(w.lines()).toEqual(["build-box does not let sam in. When this works, add the server again:", "ssh sam@build-box"]);
  });

  it("says why there is no connection in plain words, unless another host stands in between", async () => {
    const any = "This computer cannot connect to sam@build-box. When this works, add the server again:";
    for (const [door, line] of [
      ["nameless", "There is no server named build-box. Check the name, then add the server again."],
      ["off", "build-box does not answer. Check that it is on and lets SSH in, then add it again."],
      ["shut", "build-box is on, but SSH does not run there. When this works, add the server again:"],
      ["foreign", "build-box does not let deploy in. When this works, add the server again:"],
      ["odd", any],
    ] as const) {
      for (const [between, said] of [["", line], ["proxyjump none\n", line], ["proxyjump gate\n", any], ["proxycommand nc -X 5 %h %p\n", any]] as const) {
        const w = new World();
        w.server.door = door;
        w.terminal = false;
        configured(w, `hostname 203.0.113.7\nuser deploy\nport 22\n${between}`);
        expect(await w.add()).toBe(1);
        expect(w.lines(), door + between).toEqual(said.endsWith(":") ? [said, "ssh sam@build-box"] : [said]);
      }
    }
  });

  it("is one connection for each call where the socket's path is too long for the system", async () => {
    // The longest folder that a socket still fits below: with its name of eight letters and what ssh adds.
    for (const [platform, max] of [["darwin", 103], ["linux", 107]] as const) {
      const longest = max - 17 - "/mjh0x1ab".length;
      for (const [length, shares] of [[longest, true], [longest + 1, false]] as const) {
        const w = new World();
        w.platform = platform;
        w.sockets = `/${"h".repeat(length - 1)}`;
        w.answers = [""];
        expect(await w.add()).toBe(0);
        expect(w.calls.some((c) => c.args.includes("ControlMaster=auto")), `${platform} ${length}`).toBe(shares);
        if (!shares) expect(lines(w)[1]).toBe(`-T ${ALWAYS} ${QUIET} -- sam@build-box true`);
      }
    }
  });

  it("does not take a path that ssh would read as something else", async () => {
    for (const [folder, path] of [
      ["/Users/a b%c/.lunafold/ssh", '"/Users/a b%%c/.lunafold/ssh/'],
      ['/Users/a"b/.lunafold/ssh', null],
      ["/Users/a\\b/.lunafold/ssh", null],
    ] as const) {
      const w = new World();
      w.sockets = folder;
      w.answers = [""];
      expect(await w.add()).toBe(0);
      const found = w.calls.flatMap((c) => c.args.filter((a) => a.startsWith("ControlPath=")));
      if (path === null) expect(found).toEqual([]);
      else for (const f of found) expect(f.startsWith(`ControlPath=${path}`)).toBe(true);
    }
  });

  it("stops at a key that changed, before anything else, and names the key's own entry", async () => {
    const w = new World();
    w.server.door = "changed";
    configured(w, "hostname box.example.com\nport 2222\n");
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toBe("ssh-keygen -R '[box.example.com]:2222'");
    expect(w.trace.filter((t) => t === "look" || t === "install")).toEqual([]);
  });

  it("saves no new key where the owner's own configuration forbids it", async () => {
    const strict = "hostname 203.0.113.7\nport 22\nstricthostkeychecking true\n";
    const known = new World();
    known.answers = [""];
    configured(known, strict);
    expect(await known.add()).toBe(0);
    expect(known.calls.length).toBeGreaterThan(3);
    expect(lines(known).join("\n")).not.toContain("StrictHostKeyChecking");

    // A server that he does not know yet has no other key than last time: ssh itself says what is missing.
    const unknown = new World();
    const said = "No ED25519 host key is known for 203.0.113.7 and you have requested strict checking.\r\nHost key verification failed.\r\n";
    configured(unknown, strict, () => ({ status: 255, errors: said }));
    expect(await unknown.add()).toBe(1);
    expect(unknown.lines().at(-1)).toBe("ssh sam@build-box");
    expect(unknown.calls.some((c) => c.terminal)).toBe(false);
  });

  it("asks on the terminal also where ssh says nothing, as behind a jump host that wants a password", async () => {
    for (const terminal of [true, false]) {
      const w = new World();
      w.terminal = terminal;
      w.answers = [""];
      let asked = 0;
      configured(w, "hostname 10.0.0.7\nport 22\n", (call) => {
        if (asked > 0 || call.args.at(-1) !== "true") return null;
        if (call.terminal) asked++;
        return call.terminal ? null : { status: 255, errors: "" };
      });
      expect(await w.add({ yes: true }), w.drawn(80)).toBe(terminal ? 0 : 1);
      expect(w.calls.filter((c) => c.terminal).length).toBe(terminal ? 1 : 0);
    }
  });

  it("is closed at every stop", async () => {
    for (const set of [
      (w: World) => void (w.answers = ["no"]),
      (w: World) => void (w.server.facts.docker = "snap"),
      (w: World) => void (w.server.says = () => "hello\n"),
      (w: World) => void (w.before = (what) => void (what === "ask" && w.stop.abort())),
    ]) {
      const w = new World();
      set(w);
      await w.add();
      expect(lines(w).at(-1)).toBe("-O exit -o ControlPath=SOCKET -- sam@build-box");
    }
  });
});

describe("what goes through it", () => {
  const env = { ANTHROPIC_API_KEY: KEY };
  const code = `${CODE.slice(0, -2)}01`;

  it("is install.sh as setup streams it, with one line after it", async () => {
    const w = new World();
    w.env = env;
    w.answers = [""];
    await w.add({ key: true });
    const [look, gpu, install] = w.calls.flatMap((c) => (c.stdin === undefined ? [] : [c.stdin]));
    expect(look).toBe(`LUNAFOLD_INSTALL_DEFER=1\n${SCRIPT}{ lunafold_install --check --router-url '${HUB}' --image '${IMAGE}'; }\n`);
    expect(gpu).toBe("# gpu.sh of this test\n");
    expect(install).toBe(
      `LUNAFOLD_INSTALL_DEFER=1\n${SCRIPT}{ printf '%s\\n' 'LUNAFOLD_ROUTER_URL=${HUB}' 'ANTHROPIC_API_KEY=${KEY}' 'LUNAFOLD_ENROLL_CODE=${code}' | ` +
        `lunafold_install --image '${IMAGE}' --env-stdin --report --install-docker; }\n`,
    );
  });

  it.each<[string, Record<string, string>, boolean]>([
    ["on the same network for sure", {}, true],
    ["on another one", { home_gateway: "aa:bb:cc:dd:ee:99" }, false],
    ["told before", { at_home: "yes" }, false],
    ["without a network of its own", { home_ip: "", home_gateway: "" }, false],
  ])("tells the server that this computer is on its network: %s", async (_what, facts, told) => {
    const w = new World();
    Object.assign(w.server.facts, { home_ip: "192.168.1.20/24", home_gateway: "aa:bb:cc:dd:ee:01" }, facts);
    w.networks.add("192.168.1.20/24 aa:bb:cc:dd:ee:01");
    w.answers = [""];
    expect(await w.add()).toBe(0);
    const install = w.calls.flatMap((c) => c.stdin ?? []).find((s) => s.includes("--env-stdin"));
    expect(install?.includes("--report --install-docker --at-home; }")).toBe(told);
  });

  it.each<[string, Record<string, string>, "not_seen" | undefined, boolean]>([
    ["that nobody told", {}, "not_seen", true],
    ["that nobody told, where only sudo with a password could show it", { root: "password" }, "not_seen", true],
    ["from another network", { home_gateway: "aa:bb:cc:dd:ee:99" }, "not_seen", false],
    ["that was told", { at_home: "yes" }, "not_seen", false],
    ["that has its Stop", {}, undefined, false],
  ])("installs a connected server at home once more only to tell it so: one %s", async (_what, facts, noPlan, tells) => {
    const w = new World();
    Object.assign(w.server.facts, { docker: "ok", image: "yes", files: "yes", volumes: "yes", container: "running", who: "connected", device: "dev_1" }, { home_ip: "192.168.1.20/24", home_gateway: "aa:bb:cc:dd:ee:01", at_home: "no" }, facts);
    w.hub.server = { deviceId: "dev_1", name: "build-box", state: "ready", ...(noPlan && { noPlan }) };
    w.server.signedIn = [{ agent: "claude", at: 0 }];
    w.record = { own: { mode: "ssh", host: "sam@build-box", signIn: "confirmed" }, done: { machineSecrets: 1 } };
    w.networks.add("192.168.1.20/24 aa:bb:cc:dd:ee:01");
    expect(await w.add()).toBe(0);
    const sent = [...w.calls.flatMap((c) => c.stdin ?? []), ...lines(w)].filter((s) => s.includes("--at-home"));
    expect(sent.length > 0).toBe(tells);
    if (!tells) expect(w.lines().at(-1)).toBe("build-box is connected, and nothing is missing.");
  });

  it("brings the settings as a file, which goes before sudo asks, where sudo asks for a password", async () => {
    const w = new World();
    w.server.facts.root = "password";
    w.answers = [""];
    expect(await w.add()).toBe(0);
    const at = w.calls.findIndex((c) => c.terminal);
    expect(lines(w)[at]).toBe(`-tt ${ALWAYS} ${QUIET} ${SHARED} -- sam@build-box ${INSTALL}`);
    expect(w.calls[at - 1]?.stdin).toBe(
      [
        "umask 077",
        "mkdir -p ~/.lunafold && rm -f ~/.lunafold/install.sh ~/.lunafold/install.env && cat > ~/.lunafold/install.sh << 'LUNAFOLD_INSTALL_SH' && " +
          `printf '%s\\n' 'LUNAFOLD_ROUTER_URL=${HUB}' 'LUNAFOLD_ENROLL_CODE=${code}' > ~/.lunafold/install.env`,
        SCRIPT.trimEnd(),
        "LUNAFOLD_INSTALL_SH",
        "",
      ].join("\n"),
    );
    expect(w.server.envFile).toBeNull();
  });

  it("takes the file with the code away again when ssh did not begin", async () => {
    const w = new World();
    w.server.facts.root = "password";
    w.answers = [""];
    const io = w.io.bind(w);
    w.io = () => {
      const all = io();
      return { ...all, ssh: (call) => (call.terminal ? Promise.resolve({ status: 255, errors: "" }) : all.ssh(call)) };
    };
    expect(await w.add()).toBe(1);
    expect(w.server.envFile).toBeNull();
    expect(lines(w).some((l) => l.endsWith("rm -f ~/.lunafold/install.env"))).toBe(true);
  });

  it("asks for Docker only after the agreement", async () => {
    for (const [answers, docker] of [[[""], true], [[], false]] as const) {
      const w = new World();
      w.answers = [...answers];
      if (!docker) Object.assign(w.server.facts, { docker: "ok", container: "none" });
      await w.add();
      expect(w.calls.some((c) => c.stdin?.includes("--install-docker"))).toBe(docker);
    }
  });

  it("has every secret in stdin alone", async () => {
    for (const facts of [{}, { root: "password" }]) {
      const w = new World();
      Object.assign(w.server.facts, facts);
      w.env = env;
      w.answers = [""];
      // It says back what it got.
      w.server.sudoSays = `password for ${code}: `;
      expect(await w.add({ key: true, verbose: true })).toBe(0);
      expect(w.calls.some((c) => c.stdin?.includes(KEY) && c.stdin.includes(code))).toBe(true);
      const seen = JSON.stringify([w.calls.map((c) => c.args), w.events, w.record, w.logins]);
      for (const secret of [KEY, code]) expect(seen).not.toContain(secret);
    }
  });

  it("is no word of the owner or the hub that a shell would read", async () => {
    const w = new World();
    w.answers = [""];
    const io = w.io.bind(w);
    w.io = () => ({ ...io(), hub: async () => ({ hub: "https://a.example/$(reboot)'", connects: ["server"] }) });
    expect(await w.add()).toBe(1);
    expect(w.calls.filter((c) => c.stdin !== undefined)).toEqual([]);
  });
});
