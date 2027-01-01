#!/bin/bash
# zz_close.sh <part 1-4>: what runs depends on the system
k=$1; top=$PWD; cd app/internal/sync || exit 1
near="gitnames_sync_test.go worktree_moved_sync_test.go worktree_sync_test.go worktree_branch_sync_test.go signed_git_sync_test.go signed_left_sync_test.go signed_keep_sync_test.go signed_private_sync_test.go
signed_last_sync_test.go signed_in_sync_test.go signed_lost_sync_test.go signed_waits_sync_test.go gitreach_test.go git_keep_sync_test.go git_short_lived_sync_test.go git_packed_sync_test.go git_meet_sync_test.go keep_sync_test.go signed_back_sync_test.go"
names() { for f in $near; do [ -f $f ] && grep -o '^func Test[A-Za-z0-9_]*' $f | cut -c6-; done | sort -u | awk -v n=$1 -v k=$2 'NR%n==k-1' | paste -sd'|' -; }
new='TestGitListedFilesIn|TestGitPrunesWhat|TestGitAPrivateProject|TestGitLastCommitOf|TestGitHalfAClone'
play() { STORY_SEEDS=$1 timeout 1300 $T/s.test -test.run 'TestMeetGitStory' -test.v -test.parallel 14 -test.timeout 21m > $T/one.txt 2>&1
  echo "=== $2 seeds $1 ${STORY_ONLY}: green $(grep -c '^    --- PASS' $T/one.txt) red $(grep -c '^    --- FAIL' $T/one.txt)"; grep '^STORY ' $T/one.txt | cut -c1-420; grep -q '^    --- FAIL' $T/one.txt && cut -c1-700 $T/one.txt >> $T/all.txt; }
T=$(mktemp -d); : > $T/all.txt
case $(uname)-$k in
Linux-1)
  go test -race -count=3 -timeout 20m -run "$new" . ; echo "=== small with: $?"
  (cd $top && git apply -R zz_close.patch) && go test -c -o $T/s.test . && $T/s.test -test.run "$new" > $T/w.txt 2>&1; echo "=== small WITHOUT: $?"; grep -E '^ *--- FAIL' $T/w.txt
  (cd $top && git apply zz_close.patch) && go test -c -o $T/s.test . || exit 1
  for s in 20961 21636 7093 7184 7197 7268 7124 7284 3358 20252 20351; do for i in 1 2 3; do play $s-$s play; done; done
  play 1-20 default ;;
Linux-2)
  go test -c -o $T/s.test . || exit 1
  STORY_ONLY=leave play 20001-21400 leave; STORY_ONLY=npm STORY_NOT=anew play 22251-23200 npm ;;
Linux-*) go test -race -count=1 -timeout 24m -run "^($(names 2 $((k-2))))\$" . ; exit ;;
*) go test -count=1 -timeout 24m -run "^($(names 4 $k))\$" . ; exit ;;
esac
echo "=== ALL RED LOGS"; cat $T/all.txt
