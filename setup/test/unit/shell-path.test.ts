import { chmodSync, linkSync, lstatSync, mkdtempSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { nodeFs } from "../../src/io/fs.ts";
import {
  PATH_LINE,
  hasPathLine,
  loginProfile,
  onPath,
  pathLineCommentedOut,
  profiles,
  readProfile,
  tilde,
  withPathLine,
  withoutPathLine,
  writeProfile,
} from "../../src/lib/shell-path.ts";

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
    expect(withoutPathLine(`export A=1\n${PATH_LINE}\nexport B=2\n`)).toBe("export A=1\nexport B=2\n");
    expect(withoutPathLine('export PATH="$HOME/.lunafold/bin:$PATH"\n')).toBe('export PATH="$HOME/.lunafold/bin:$PATH"\n');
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
    await writeProfile(fs, profile, withoutPathLine((await readProfile(fs, profile)) ?? ""));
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
    await writeProfile(fs, profile, withoutPathLine(readFileSync(target, "utf8")));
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
