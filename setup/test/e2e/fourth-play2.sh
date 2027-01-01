# From the root of the repository: the play again, each repair taken away exactly, the two sentences repaired, and help by the built setup.
V="npx vitest run --disable-console-intercept"; cd setup && npm ci --ignore-scripts > /dev/null 2>&1
short() { grep "Tests \|FAIL " | cut -c1-230 | sort -u; }
echo "== play"; $V test/e2e/fourth-older.test.ts > /tmp/play.txt 2>&1; grep "^PLAY2c\|^PLAY4\|^PLAY5\|^PLAY3b\|silent\|dev /repo" /tmp/play.txt | cut -c1-420 | grep -v "^PLAY1 silent" ; grep "Tests \|FAIL " /tmp/play.txt | cut -c1-200 | sort -u
echo "== the program with its key says nothing (state.ts as it was)"
cp src/state.ts /tmp/state.ts; python3 - <<'P'
f="src/state.ts"; t=open(f).read(); a="(joined !== undefined || done.keychain !== undefined)"; assert t.count(a)==1; open(f,"w").write(t.replace(a,"joined !== undefined"))
P
$V test/e2e/again.test.ts test/e2e/older-hub.test.ts test/e2e/uninstall-running.test.ts 2>&1 | short; cp /tmp/state.ts src/state.ts
echo "== deploy.ts as it was: --recover"; (cd .. && patch -p1 -R -s < setup/test/e2e/m2-deploy.patch); $V test/e2e/fourth-older.test.ts -t "5. " 2>&1 | grep "^PLAY5\|silent\|cut" | cut -c1-200; (cd .. && patch -p1 -s < setup/test/e2e/m2-deploy.patch)
echo "== repaired"
python3 - <<'P'
def ch(f,a,b):
    t=open(f).read(); assert t.count(a)==1,(f,a,t.count(a)); open(f,"w").write(t.replace(a,b))
u="src/steps/uninstall.ts"
ch(u,'''  if (hub !== undefined && before) lines.push("To set Lunafold up again: `npx lunafold init --new`. That makes a new hub, and this one keeps your older versions and deleted files until you delete it.");
  else if (hub !== undefined && !ctx.opts.purge) lines.push("To set up in another Cloudflare account instead: `npx lunafold init --new`. `npx lunafold` alone goes back into this hub.");
''','')
ch(u,'''empty it, then delete it`);
''','''empty it, then delete it`);
  // Without a list it can be a hub that this version cannot use, and another computer can have made the new one by now.
  if (hub !== undefined && state.done.trust === undefined) lines.push("To set Lunafold up again: `npx lunafold`. Until you delete this hub, it keeps your older versions and deleted files for 30 days.");
  else if (hub !== undefined && !ctx.opts.purge) lines.push("To set up in another Cloudflare account instead: `npx lunafold init --new`. `npx lunafold` alone goes back into this hub.");
''')
ch(u,"cloudSide(ctx, before)","cloudSide(ctx)"); ch(u,"function cloudSide(ctx: Ctx, before: boolean)","function cloudSide(ctx: Ctx)"); ch(u,"  const before = fromBefore(state);\n",""); ch(u,"import { fromBefore, hasHub }","import { hasHub }")
ch("src/steps/router-host.ts","The old hub keeps your older versions and deleted files until you delete it.","The old hub keeps your older versions and deleted files for 30 days.")
P
npx tsc -p tsconfig.json | head; $V test/e2e/fourth-older.test.ts > /tmp/play3.txt 2>&1; grep "^PLAY2c\|^PLAY3b" /tmp/play3.txt | cut -c1-300; grep "Tests \|FAIL " /tmp/play3.txt | cut -c1-200 | sort -u
$V 2>&1 | short
git checkout -q src
echo "== help"; npm run build > /dev/null 2>&1; ls dist | head; H=$(mktemp -d); export HOME=$H GOPATH=/tmp/gopath GOCACHE=/tmp/gocache; cd ..
say() { echo "-- $*" | sed 's/^-- node [^ ]*/-- setup/; s/^-- [^ ]*bin\/lunafold/-- program/'; "$@" > /tmp/o.txt 2> /tmp/e.txt < /dev/null; echo "   exit $?, out $(wc -l < /tmp/o.txt) lines: $(grep -m1 . /tmp/o.txt | cut -c1-90); wrong $(wc -l < /tmp/e.txt) lines: $(tr '\n' ' ' < /tmp/e.txt | cut -c1-170) sum $(cat /tmp/o.txt /tmp/e.txt | md5sum | cut -c1-8)"; }
L="node $PWD/setup/dist/cli.js"
for a in "help" "help run" "help --all" "--help" "-h" "help --help"; do say $L $a; done
(cd app && go build -o $H/.lunafold/bin/lunafold ./cmd/lunafold 2> /dev/null) && echo "== the program is there"
for a in "help" "help run" "help --all" "--help" "-h" "help help" "help --help" "help nothing" "help uninstall" "help init" "help join"; do say $L $a; say $H/.lunafold/bin/lunafold $a; done
echo "== pipes, and an agent"; $L help --all 2>&1 | head -1; echo "${PIPESTATUS[*]}"; $L --help | head -1; echo "${PIPESTATUS[*]}"; $L help 2>&1 > /dev/null | wc -l; $L help 2> /dev/null | wc -l
for v in CLAUDECODE CODEX_SANDBOX; do env $v=1 $L help --all 2>&1 | md5sum | cut -c1-8; done; ls -A $H/.lunafold
