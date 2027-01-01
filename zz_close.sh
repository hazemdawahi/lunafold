#!/bin/bash
k=$1; top=$PWD; cd app/internal/sync || exit 1
T=$(mktemp -d)
play() { for s in $2; do STORY_SEEDS=$s-$s timeout 200 $T/s.test -test.run 'TestMeetGitStory' -test.v -test.timeout 3m > $T/one.txt 2>&1
  echo "=== $1 $s: green $(grep -c '^    --- PASS' $T/one.txt) $(grep '^STORY ' $T/one.txt | head -1 | cut -c1-260)"; done; }
case $(uname)-$k in
Linux-2)
  go test -c -o $T/s.test . || exit 1
  play leave "20460 23200 21011 20001 20011 20016 20025 21636 20961"
  seeds="22783 22754 23154 22750 22567 22706 23016 22351 22418"; play now "$seeds"
  (cd $top && git apply -R zz_close.patch) && go test -c -o $T/s.test . && $T/s.test -test.run 'TestGitPrunesWhat' > $T/w.txt 2>&1; echo "=== small WITHOUT: $?"; grep -E 'FAIL|not whole' $T/w.txt | cut -c1-300
  (cd $top && git apply zz_close.patch)
  sed -i 's/if baseOf(inner) == "gitdir" \&\& j.expect.Kind == kindFile {/if baseOf(inner) == "gitdir" {/' gitkeep.go
  perl -0pi -e 's/(\t\t\te\.askNoMore\(ctx, parentOf\(it\.path\)\)\n\t\t\})/$1\n\t\tif baseOf(it.path) == ".git" \&\& it.entry != nil \&\& it.entry.Kind == contract.EntryFile {\n\t\t\tif part := e.leadsIn(it.path); part != "" {\n\t\t\t\te.moved = append(e.moved, applyItem{path: part + "\/gitdir", ofServer: it.ofServer})\n\t\t\t}\n\t\t}/' apply.go
  git diff --stat; go test -c -o $T/s.test . && play experiment "$seeds" ;;
*-1) r=-race; [ "$(uname)" = Linux ] || r=; go test $r -count=2 -timeout 15m -run 'TestGitListedFilesIn|TestGitPrunesWhat|TestGitAPrivateProject' . ; exit ;;
*) go vet . ; exit ;;
esac
