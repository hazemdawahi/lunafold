import { spawnSync } from "node:child_process";
import { chmodSync, existsSync, linkSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { nodeFs } from "../../src/io/fs.ts";
import {
  PATH_LINE,
  PATH_MARKER,
  START_LINE,
  START_MARKER,
  hasPathLine,
  loginProfile,
  onPath,
  pathLineCommentedOut,
  profiles,
  readProfile,
  takeLineOut,
  terminalProfile,
  typed,
  terminalProfiles,
  tilde,
  withLine,
  withPathLine,
  withoutLine,
  writeProfile,
} from "../../src/lib/shell-path.ts";
import { World } from "../helpers/world.ts";

// The `lunafold` command on PATH: one marked line in the login shell's profile. Every profile here lives under a
// scratch HOME, never the real one.

const homes: string[] = [];
const scratchHome = () => {
  const d = mkdtempSync(join(tmpdir(), "lunafold-c2-home-"));
  homes.push(d);
  return d;
};
afterEach(() => {
  for (const d of homes.splice(0)) rmSync(d, { recursive: true, force: true });
});

describe("the PATH line", () => {
  it("is one marked line that sets PATH for sh-like shells", () => {
    expect(PATH_LINE).toBe('export PATH="$HOME/.lunafold/bin:$PATH" # added by lunafold setup');
    expect(withPathLine(null)).toBe(`${PATH_LINE}\n`);
    expect(withPathLine("export A=1")).toBe(`export A=1\n${PATH_LINE}\n`);
    expect(withPathLine("export A=1\n")).toBe(`export A=1\n${PATH_LINE}\n`);
    expect(hasPathLine(`a\n${PATH_LINE}\n`)).toBe(true);
    expect(hasPathLine('export PATH="$HOME/.lunafold/bin:$PATH"\n')).toBe(true);
    expect(hasPathLine('# export PATH="$HOME/.lunafold/bin:$PATH"\nexport A=1\n')).toBe(false);
    expect(withoutLine(`export A=1\n${PATH_LINE}\nexport B=2\n`, PATH_MARKER)).toBe("export A=1\nexport B=2\n");
    expect(withoutLine('export PATH="$HOME/.lunafold/bin:$PATH"\n', PATH_MARKER)).toBe('export PATH="$HOME/.lunafold/bin:$PATH"\n');
  });

  it("counts only lines that set PATH, not other lines naming the directory", () => {
    expect(hasPathLine("PATH=/Users/o/.lunafold/bin:$PATH\nexport PATH\n")).toBe(true);
    expect(hasPathLine("  path+=(~/.lunafold/bin)\n")).toBe(true);
    expect(hasPathLine("alias lf=~/.lunafold/bin/lunafold\n")).toBe(false);
    expect(hasPathLine('[ -x ~/.lunafold/bin/lunafold ] && echo "lunafold is installed"\n')).toBe(false);
    expect(hasPathLine("export MANPATH=~/.lunafold/bin:$MANPATH\n")).toBe(false);
    expect(hasPathLine("export PATH=~/.lunafold/binaries:$PATH\n")).toBe(false);
  });

  it("sees setup's marked line the owner commented out", () => {
    expect(pathLineCommentedOut(`export A=1\n# ${PATH_LINE}\n`)).toBe(true);
    expect(pathLineCommentedOut(`  #${PATH_LINE}\n`)).toBe(true);
    expect(pathLineCommentedOut(`export A=1\n${PATH_LINE}\n`)).toBe(false);
    expect(pathLineCommentedOut('# export PATH="$HOME/.lunafold/bin:$PATH"\n')).toBe(false);
  });

  it("keeps every other byte of a profile that is not UTF-8 when it adds and removes the line", async () => {
    const home = scratchHome();
    const fs = nodeFs();
    const profile = join(home, ".zprofile");
    // Latin-1 "café": 0xE9 alone is not UTF-8.
    const before = Buffer.concat([Buffer.from("export NAME=caf"), Buffer.from([0xe9]), Buffer.from("\nexport B=1")]);
    writeFileSync(profile, before);
    await writeProfile(fs, profile, withPathLine(await readProfile(fs, profile)));
    expect(readFileSync(profile)).toEqual(Buffer.concat([before, Buffer.from(`\n${PATH_LINE}\n`)]));
    await writeProfile(fs, profile, withoutLine((await readProfile(fs, profile)) ?? "", PATH_MARKER));
    expect(readFileSync(profile)).toEqual(Buffer.concat([before, Buffer.from("\n")]));
  });

  it("knows when the directory is on PATH already", () => {
    expect(onPath("/opt/homebrew/bin:/Users/o/.lunafold/bin/:/usr/bin", "/Users/o/.lunafold/bin")).toBe(true);
    expect(onPath("/opt/homebrew/bin:/usr/bin", "/Users/o/.lunafold/bin")).toBe(false);
    expect(onPath(undefined, "/Users/o/.lunafold/bin")).toBe(false);
  });

  it("goes to the profile of the login shell: .zprofile for zsh ($ZDOTDIR's when set), the profile a login bash reads", async () => {
    const home = scratchHome();
    const fs = nodeFs();
    expect(await loginProfile(fs, home, { SHELL: "/bin/zsh" })).toBe(join(home, ".zprofile"));
    expect(await loginProfile(fs, home, { SHELL: "/bin/zsh", ZDOTDIR: join(home, ".config/zsh") })).toBe(join(home, ".config/zsh/.zprofile"));
    expect(await loginProfile(fs, home, { SHELL: "/bin/zsh", ZDOTDIR: ".config/zsh" })).toBe(join(home, ".config/zsh/.zprofile"));
    expect(await loginProfile(fs, home, { SHELL: "/bin/zsh", ZDOTDIR: "" })).toBe(join(home, ".zprofile"));
    expect(await loginProfile(fs, home, { SHELL: "/bin/bash" })).toBe(join(home, ".bash_profile"));
    writeFileSync(join(home, ".profile"), "export A=1\n");
    expect(await loginProfile(fs, home, { SHELL: "/opt/homebrew/bin/bash" })).toBe(join(home, ".profile"));
    writeFileSync(join(home, ".bash_login"), "export A=1\n");
    expect(await loginProfile(fs, home, { SHELL: "/bin/bash" })).toBe(join(home, ".bash_login"));
    expect(await loginProfile(fs, home, { SHELL: "/opt/homebrew/bin/fish" })).toBeNull();
    expect(await loginProfile(fs, home, {})).toBeNull();
    // Uninstall looks at every one of them, $ZDOTDIR's too.
    expect(profiles(home, { ZDOTDIR: join(home, ".config/zsh") })).toEqual(
      [".config/zsh/.zprofile", ".zprofile", ".bash_profile", ".bash_login", ".profile"].map((f) => join(home, f)),
    );
    expect(tilde(home, join(home, ".config/zsh/.zprofile"))).toBe("~/.config/zsh/.zprofile");
    expect(tilde(home, "/etc/zprofile")).toBe("/etc/zprofile");
  });

  it("writes through a symlinked profile and keeps the link and the file's mode", async () => {
    const home = scratchHome();
    const fs = nodeFs();
    const target = join(home, "dotfiles-zprofile");
    const profile = join(home, ".zprofile");
    writeFileSync(target, "export A=1", { mode: 0o600 });
    symlinkSync(target, profile);
    await writeProfile(fs, profile, withPathLine(await fs.readText(profile)));
    expect(lstatSync(profile).isSymbolicLink()).toBe(true);
    expect(readFileSync(target, "utf8")).toBe(`export A=1\n${PATH_LINE}\n`);
    expect(statSync(target).mode & 0o777).toBe(0o600);
    await writeProfile(fs, profile, withoutLine(readFileSync(target, "utf8"), PATH_MARKER));
    expect(lstatSync(profile).isSymbolicLink()).toBe(true);
    expect(readFileSync(target, "utf8")).toBe("export A=1\n");
    const fresh = join(home, ".bash_profile");
    await writeProfile(fs, fresh, withPathLine(null));
    expect(readFileSync(fresh, "utf8")).toBe(`${PATH_LINE}\n`);
    expect(statSync(fresh).mode & 0o777).toBe(0o644);
  });

  it("writes the file itself: hard links stay, and a read-only profile is not replaced", async () => {
    const home = scratchHome();
    const fs = nodeFs();
    const profile = join(home, ".zprofile");
    const other = join(home, "zprofile-link");
    writeFileSync(profile, "export A=1\nexport B=2\n", { mode: 0o640 });
    linkSync(profile, other);
    const inode = statSync(profile).ino;
    await writeProfile(fs, profile, withPathLine(await fs.readText(profile)));
    expect(statSync(profile).ino).toBe(inode);
    expect(readFileSync(other, "utf8")).toBe(`export A=1\nexport B=2\n${PATH_LINE}\n`);
    expect(statSync(profile).mode & 0o777).toBe(0o640);
    // Shorter text: nothing of the old tail is left.
    await writeProfile(fs, profile, "export A=1\n");
    expect(readFileSync(other, "utf8")).toBe("export A=1\n");
    if (process.getuid?.() === 0) return; // root writes read-only files
    chmodSync(profile, 0o444);
    await expect(writeProfile(fs, profile, withPathLine("export A=1\n"))).rejects.toMatchObject({ code: "EACCES" });
    expect(readFileSync(profile, "utf8")).toBe("export A=1\n");
    expect(statSync(profile).mode & 0o777).toBe(0o444);
  });
});

describe("the line that starts Lunafold (Linux without a user manager)", () => {
  it("is the one of config.md §7", () => {
    const contract = readFileSync(new URL("../../../contracts/config.md", import.meta.url), "utf8");
    expect(contract).toContain(`\`${START_LINE}\``);
    expect(START_LINE.endsWith(START_MARKER)).toBe(true);
    // Each line has a mark of its own: taking one out leaves the other.
    expect(START_LINE.endsWith(PATH_MARKER)).toBe(false);
    expect(withoutLine(`${PATH_LINE}\n${START_LINE}\n`, PATH_MARKER)).toBe(`${START_LINE}\n`);
  });

  it.each([
    ["/bin/bash", ".bashrc"],
    ["/bin/zsh", ".zshrc"],
    ["/usr/bin/zsh", ".zshrc"],
  ])("%s runs it when a terminal opens, in silence, and for no other command", (shell, profile) => {
    if (!existsSync(shell)) return;
    const home = scratchHome();
    const bin = join(home, ".lunafold", "bin");
    const env = { HOME: home, PATH: "/usr/bin:/bin", TERM: "dumb" };
    const run = (...args: string[]) => {
      const r = spawnSync(shell, args, { encoding: "utf8", env, input: "" });
      return r.stdout + r.stderr.replace(/^.*(?:no job control|terminal process group).*\n/gm, "");
    };
    const ran = () => (existsSync(join(home, "ran")) ? readFileSync(join(home, "ran"), "utf8") : "");
    writeFileSync(join(home, profile), withLine(null, START_LINE));
    // Setup is gone, the line is not: no word about it.
    expect(run("-i", "-c", "echo hello")).toBe("hello\n");
    mkdirSync(bin, { recursive: true });
    writeFileSync(join(bin, "lunafold"), `#!/bin/sh\necho "$*" >> "${home}/ran"\necho noise\necho noise >&2\n`, { mode: 0o755 });
    expect(run("-c", `. "$HOME/${profile}"; echo hello`)).toBe("hello\n");
    expect(ran()).toBe("");
    expect(run("-i", "-c", "echo hello")).toBe("hello\n");
    expect(ran()).toBe("daemon start --quiet\n");
  });

  it("goes where every shell in a terminal reads, and so does the PATH line on Linux", async () => {
    const home = "/home/o";
    const env = (SHELL: string, ZDOTDIR?: string) => ({ SHELL, ZDOTDIR });
    expect(terminalProfile(home, env("/usr/bin/bash"))).toBe("/home/o/.bashrc");
    expect(terminalProfile(home, env("/usr/bin/zsh"))).toBe("/home/o/.zshrc");
    expect(terminalProfile(home, env("/usr/bin/zsh", "/home/o/.config/zsh"))).toBe("/home/o/.config/zsh/.zshrc");
    expect([terminalProfile(home, env("/usr/bin/fish")), terminalProfile(home, {})]).toEqual([null, null]);
    expect(await loginProfile(nodeFs(), home, env("/usr/bin/bash"), "linux")).toBe("/home/o/.bashrc");
    expect(terminalProfiles(home, env("/usr/bin/zsh", "/home/o/.config/zsh"))).toEqual([
      "/home/o/.config/zsh/.zshrc",
      "/home/o/.zshrc",
      "/home/o/.bashrc",
    ]);
  });
});

describe("a path in a command that setup names", () => {
  it.each(["dev/app", "my projects/app", "it's here", 'a "quoted" $HOME `x`', "naïve/ü"])("%s: the shell takes it as typed", (name) => {
    const home = scratchHome();
    const path = join(home, name);
    mkdirSync(path, { recursive: true });
    writeFileSync(join(path, "here"), name);
    const command = `cd ${typed(home, path)} && cat here`;
    expect(command.startsWith("cd ~/")).toBe(true);
    expect(spawnSync("/bin/sh", ["-c", command], { env: { HOME: home, PATH: "/usr/bin:/bin" }, encoding: "utf8" }).stdout).toBe(name);
  });

  it("stays as it is where nothing in it is special", () => {
    expect(typed("/Users/sam", "/Users/sam/dev/app")).toBe("~/dev/app");
    expect(typed("/Users/sam", "/Volumes/Work")).toBe("/Volumes/Work");
    expect(typed("/Users/sam", "/Volumes/My Work")).toBe("'/Volumes/My Work'");
  });
});

describe("taking a line out", () => {
  const HOME = "/Users/owner";
  const take = (w: World, files: string[], made?: { profile: string; created: boolean }) =>
    takeLineOut(w.io(), { marker: START_MARKER, name: "start line", files: files.map((f) => `${HOME}/${f}`), made });

  it("leaves the owner's lines, removes a file that setup made and that holds nothing else, and says each", async () => {
    const w = new World();
    w.fs.writeSync(`${HOME}/.bashrc`, `a\n${START_LINE}\nb\n`);
    w.fs.writeSync(`${HOME}/.zshrc`, `${START_LINE}\n`);
    expect(await take(w, [".bashrc", ".zshrc", ".other"], { profile: `${HOME}/.zshrc`, created: true })).toBe(true);
    expect(w.fs.text(`${HOME}/.bashrc`)).toBe("a\nb\n");
    expect(w.fs.files.has(`${HOME}/.zshrc`)).toBe(false);
    expect(w.out).toEqual([
      "ok Removed ~/.zshrc, which setup had created for its start line.",
      "ok Removed the start line setup added to ~/.bashrc.",
    ]);
    expect(await take(w, [".bashrc"])).toBe(false);
  });

  it("an empty file of the owner stays, and so does one that got a line of theirs since", async () => {
    const w = new World();
    w.fs.writeSync(`${HOME}/.bashrc`, `${START_LINE}\n`);
    w.fs.writeSync(`${HOME}/.zshrc`, `mine\n${START_LINE}\n`);
    await take(w, [".bashrc", ".zshrc"], { profile: `${HOME}/.zshrc`, created: true });
    expect([w.fs.text(`${HOME}/.bashrc`), w.fs.text(`${HOME}/.zshrc`)]).toEqual(["", "mine\n"]);
  });

  it("one it may not change gets a hint, and the others still lose theirs", async () => {
    const w = new World();
    w.fs.writeSync(`${HOME}/.bashrc`, `${START_LINE}\n`, 0o444);
    w.fs.writeSync(`${HOME}/.zshrc`, `${START_LINE}\n`);
    expect(await take(w, [".bashrc", ".zshrc"])).toBe(true);
    expect(w.out[0]).toBe(
      `! EACCES: permission denied, open '${HOME}/.bashrc'\nRemove the line ending in "# lunafold daemon start (added by lunafold setup)" from ~/.bashrc by hand.`,
    );
    expect(w.fs.text(`${HOME}/.zshrc`)).toBe("");
  });
});
