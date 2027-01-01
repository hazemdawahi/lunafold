set +e
S=app/internal/sync
say() {
  n=$1; p=$2; shift 2
  (cd $S && ../../../$BIN -test.v -test.timeout 9m -test.run "$p" "$@") > $n.log 2>&1
  echo "######## $n exit $?: $(tail -n 1 $n.log | cut -c1-100) at $(date +%T)"
  grep -a -E -- '--- (FAIL|PASS)' $n.log | cut -c1-170 | grep -v 'PASS: TestStormCapitals/' | head -60
  grep -a -E '_test.go:[0-9]+: ' $n.log | cut -c1-330 | head -${H:-12}
}
NEW='^(TestBothGiveAFolderOtherCapitals|TestACommitBeforeTheFolderGetsOtherCapitals|TestAProjectWithAWorktreeGetsOtherCapitals|TestABranchInOtherCapitalsOnEachComputer|TestPackedRefsBesideOtherCapitals|TestTheOldCapitalsStayUntilTheNewOnesAreHere|TestTwoNewFilesInOnePlace|TestTheNewCapitalsOfABranchWaitForGit|TestABranchGetsOtherCapitals|TestARepositoryGetsOtherCapitals|TestADeleteOfTheOldCapitals)$'
(cd $S && go test -c -o ../../../new.exe .) || exit 2
BIN=new.exe; say new "$NEW"
sed -i 's/^\tother, err := e.otherName(it.path)$/\tother, err := "", error(nil)/; s/if f := e.diskFold(); f != contract.FoldNone \&\& len(gitDeletes) > 0 {/if f := e.diskFold(); f == "never" \&\& len(gitDeletes) > 0 {/' $S/apply.go
grep -c 'f == "never"\|other, err := "", error(nil)' $S/apply.go
(cd $S && go test -c -o ../../../without.exe .) || exit 6
export LUNAFOLD_SYNC_STORM_FROM=810000 LUNAFOLD_SYNC_STORM_SEEDS=30
BIN=without.exe; H=4; say without '^TestStormCapitals$'
grep -a -o -E '(GONE|LOST|UNDONE|sides): .{0,90}' without.log | sort | uniq -c | sort -rn | head -20
sed -i 's/^\tother, err := "", error(nil)$/\tother, err := e.otherName(it.path)/; s/f == "never" \&\&/f != contract.FoldNone \&\&/' $S/apply.go
git apply -R --whitespace=nowarn app/zz_back.patch || exit 3
(cd $S && go test -c -o ../../../old.exe .) || exit 4
BIN=old.exe; H=6; say old '^TestTwoNewFilesInOnePlace$'; say old2 '^TestTwoNewFilesInOnePlace$'
exit 0
