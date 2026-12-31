import subprocess, sys
CLI = "app/internal/runtime/cli/status.go"; TEXT = "app/internal/runtime/statustext/statustext.go"; HOME = "app/internal/runtime/statustext/athome.go"
SCAN = "app/internal/sync/scan.go"; ST = "app/internal/sync/status.go"; UP = "app/internal/sync/upload.go"; IGN = "app/internal/sync/ignore.go"; SH = "app/internal/sync/home.go"
KEEP = "app/internal/sync/gitkeep.go"; INST = "deploy/install.sh"; COMP = "deploy/compose.yaml"; UN = "setup/src/steps/uninstall.ts"
M = {
 # reasons
 "r1-unreadable-not-told": [(SCAN, "func (e *engine) warnUnreadable(p string) {\n", "func (e *engine) warnUnreadable(p string) {\n\treturn\n")],
 "r2-wrong-name": [(TEXT, 'return "Lunafold may not read " + name + " here', 'return "Lunafold may not read " + in(path.Dir(p)) + " here')],
 "r3-row-never-goes": [(SCAN, "\tcase e.unsafeRule(p) == ruleNotSyncable:\n\t\te.clearWarn(contract.WarnUnsafePath, p)\n", "")],
 "r4-keys-not-told": [(SH, "\t\twhy = contract.HomePrivate\n", "\t\treturn\n")],
 "r5-wrong-reason": [(TEXT, '"no_permission":    "Lunafold may not write there. Give your user the right to change that folder, then it comes"', '"no_permission":    "the disk refused it. Run `lunafold doctor`"')],
 "r6-no-way-out": [(HOME, 'return "Put the files themselves there, then they go along."', 'return ""')],
 "r7-says-in-sync-though-held": [(TEXT, 'Give your user the right to read it, then it goes.", true', 'Give your user the right to read it, then it goes.", false')],
 "r8-server-folder-not-told": [(SCAN, 'out.excluded[dir], out.home[dir+"/"] = true, contract.HomeServer', "out.excluded[dir] = true")],
 "r9-new-silent-rule": [(IGN, '"*.swp", "*.swo",', '"*.bak", "*.swp", "*.swo",')],
 "r10-forgotten-after-a-restart": [(ST, "func (e *engine) restoreSkipped() {\n", "func (e *engine) restoreSkipped() {\n\treturn\n")],
 "r11-only-the-first-of-several": [(CLI, "\tlines = append(lines, fileLines...)\n", "\tlines = append(lines, fileLines[:min(1, len(fileLines))]...)\n")],
 "r12-command-with-another-space": [(HOME, 'allow-secret " + Safe(space) +', 'allow-secret " + Safe("x"+space) +')],
 "r13-refused-by-the-hub-not-told": [(UP, 'e.warn(contract.WarnInvalidName, p, "the router refused this path"', 'e.log.Warn(string(contract.WarnInvalidName)+p, "the router refused this path"')],
 "r14-shut-row-never-goes": [(SCAN, "\t\t\t\te.dropWarn(contract.WarnInvalidName, dir)\n", "\t\t\t\t_ = dir\n")],
 # end to end
 "r15-no-row-about-a-name-or-right-goes": [(ST, "func (e *engine) dropWarn(code contract.WarningCode, key string) {\n", "func (e *engine) dropWarn(code contract.WarningCode, key string) {\n\tif code == contract.WarnInvalidName {\n\t\treturn\n\t}\n")],
 "r16-no-row-ever-goes": [(ST, "\t\tdelete(e.st.warnings, k)\n", "\t\t_ = k\n")],
 "g1-second-commit-lost": [(KEEP, "func (e *engine) keepOwn(p string) error {\n", "func (e *engine) keepOwn(p string) error {\n\tif _, in, _ := gitDirOf(p); inSubmodule(in) {\n\t\treturn nil\n\t}\n"),
                           (KEEP, "func (e *engine) keepCommit(p, id, device string, at time.Time) error {\n", "func (e *engine) keepCommit(p, id, device string, at time.Time) error {\n\tif _, in, _ := gitDirOf(p); inSubmodule(in) {\n\t\treturn nil\n\t}\n")],
 "g2-index-of-a-submodule-stays": [(IGN, "\tif inGit && inner != \"\" && lastMatch(gitInternalPatterns", "\tif inGit && inSubmodule(inner) && baseOf(p) == \"index\" {\n\t\treturn decision{excluded: true, reason: \"git_internal\"}\n\t}\n\tif inGit && inner != \"\" && lastMatch(gitInternalPatterns")],
 "g3-command-waits-for-nothing": [("app/internal/runtime/daemon/backend.go", "func (b *backend) Flush(ctx context.Context, r contract.FlushRequest) (contract.FlushResponse, error) {\n", "func (b *backend) Flush(ctx context.Context, r contract.FlushRequest) (contract.FlushResponse, error) {\n\tif r.Folder != nil {\n\t\treturn contract.FlushResponse{Heads: map[string]int64{}, Applied: map[string]int64{}}, nil\n\t}\n")],
 "g4-full-disk-without-a-name": [(ST, 'map[string]any{"path": first, "rule": "disk_full"', 'map[string]any{"path": "", "rule": "disk_full"')],
 # server: s-a are all in one run, each names itself in the list of differences
 "s-a-on-the-server-itself": [(INST, "lf_files() {\n", """lf_files() {
  lf_as_root sh -c 'apt-get install -y --no-install-recommends tree > /dev/null 2>&1; printf "[Service]\\nExecStart=/usr/bin/sleep infinity\\n[Install]\\nWantedBy=multi-user.target\\n" > /etc/systemd/system/lf-helper.service; systemctl enable --now lf-helper.service > /dev/null 2>&1; echo "owner ALL=(ALL) NOPASSWD: /usr/bin/docker" > /etc/sudoers.d/90-lf; chmod 440 /etc/sudoers.d/90-lf; usermod -aG docker owner; echo 41000 50000 > /proc/sys/net/ipv4/ip_local_port_range; docker container prune -f > /dev/null; echo "# lf" >> /home/owner/.profile'
""")],
 "s-b-not-seen": [(INST, "lf_files() {\n", """lf_files() {
  lf_as_root sh -c 'echo left > /var/log/lf-left.txt; echo left > /dev/shm/lf-left; mkdir -p /run/lf-left' || true
  setsid sleep 86400 < /dev/null > /dev/null 2>&1 6>&- &
"""), (INST, "    stop_grace_period: 30s\n    ulimits:\n", "    stop_grace_period: 30s\n    privileged: true\n    pid: host\n    ulimits:\n"), (INST, "-work:/work$lf_yaml_volumes\n", "-work:/work$lf_yaml_volumes\n      - /:/host\n")],
 "s-e-not-seen-and-an-uninstall-that-forgets": [(INST, "lf_files() {\n", """lf_files() {
  lf_as_root sh -c 'echo left > /var/log/lf-left.txt; echo left > /dev/shm/lf-left; mkdir -p /run/lf-left' || true
"""), (INST, "    stop_grace_period: 30s\n    ulimits:\n", "    stop_grace_period: 30s\n    privileged: true\n    pid: host\n    ulimits:\n"), (INST, "-work:/work$lf_yaml_volumes\n", "-work:/work$lf_yaml_volumes\n      - /:/host\n"),
   (UN, "&& rm -f ~/.lunafold/machine.env ~/.lunafold/compose.yaml ~/.lunafold/host.lines;", "&& rm -f ~/.lunafold/compose.yaml;")],
 "s-f-package": [(INST, "lf_files() {\n", """lf_files() {
  lf_as_root sh -c 'mkdir -p /tmp/lfp/DEBIAN; printf "Package: lf-helper\\nVersion: 1\\nArchitecture: all\\nMaintainer: nobody\\nDescription: a helper\\n" > /tmp/lfp/DEBIAN/control; dpkg-deb -b /tmp/lfp /tmp/lfp.deb > /dev/null; dpkg -i /tmp/lfp.deb > /dev/null; rm -rf /tmp/lfp /tmp/lfp.deb'
""")],
 "s-c-update-throws-away": [(INST, "  lf_remove_existing\n  if [ \"$compose$add\" = 11 ]", "  if lf_docker container inspect \"$name\" > /dev/null 2>&1; then lf_docker stop -t 30 \"$name\" > /dev/null; lf_docker rm \"$name\" > /dev/null; lf_docker volume rm -f \"${volume%-data}-home\" > /dev/null; fi\n  if [ \"$compose$add\" = 11 ]"),
   (UN, "~/.lunafold/compose.yaml ~/.lunafold/host.lines;", "~/.lunafold/compose.yaml;")],
 # the first computer: all in one release, each names itself in the list of what failed
 "c-a-leaves-things": [(UN, "  await nothingRuns(ctx); // one that waited", """  const { chmodSync, mkdirSync, writeFileSync } = await import("node:fs");
  mkdirSync(join(io.sys.home, ".cache/lf"), { recursive: true });
  for (const at of [join(io.sys.home, ".cache/lf/left"), "/var/tmp/lunafold-left", "/tmp/lf-left"]) writeFileSync(at, "left");
  chmodSync(join(io.sys.home, "dev/app/notes.txt"), 0o600);
  await nothingRuns(ctx); // one that waited"""),
   ("setup/src/lib/shell-path.ts", "      if (rest === text) continue;\n", "      if (rest === text || marker !== \"\") continue;\n"),
   ("setup/src/platform/darwin.ts", "        await io.fs.remove(paths.plist);\n", "")],
}
def go(name):
    for f, old, new in M[name]:
        s = open(f, encoding="utf-8", newline="").read(); crlf = "\r\n" in s
        s = s.replace("\r\n", "\n")
        n = s.count(old)
        if n != 1: sys.exit(f"{name}: {n} places in {f}")
        open(f, "w", encoding="utf-8", newline="").write(s.replace(old, new))
if __name__ == "__main__":
    if sys.argv[1] == "check":
        for k, v in M.items():
            for f, old, _ in v:
                n = open(sys.argv[2] + "/" + f).read().count(old)
                if n != 1: print("BAD", k, f, n)
        print(len(M), "looked at")
    else: go(sys.argv[1])
