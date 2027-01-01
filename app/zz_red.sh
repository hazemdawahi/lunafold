set +e
S=app/internal/sync
say() { # name, pattern, more
  n=$1; p=$2; shift 2
  (cd $S && ../../../$BIN -test.v -test.timeout 15m -test.run "$p" "$@") > $n.log 2>&1
  echo "######## $n exit $?: $(tail -n 1 $n.log | cut -c1-100) at $(date +%T)"
  grep -a -E -- '--- (FAIL|PASS)' $n.log | cut -c1-170 | head -60
  grep -a -E '_test.go:[0-9]+: ' $n.log | cut -c1-330 | head -${H:-30}
}
NEW='^(TestBothGiveAFolderOtherCapitals|TestACommitBeforeTheFolderGetsOtherCapitals|TestAProjectWithAWorktreeGetsOtherCapitals|TestABranchInOtherCapitalsOnEachComputer|TestPackedRefsBesideOtherCapitals|TestTheOldCapitalsStayUntilTheNewOnesAreHere|TestTwoNewFilesInOnePlace|TestAFolderThatIsGoneForAMoment|TestAFileThatIsBackWhileABigOneGoesUp)$'
if [ "$(uname)" = Linux ]; then
  L='^TestLoseLetters$/u015f.*one_by_one'
  (cd $S && go test -c -o ../../../new.exe .) || exit 4
  BIN=new.exe; H=12; say new "$L"
  cp $S/zz_dbg.go /tmp/zz_dbg.go; rm $S/zz_dbg.go
  git apply -R --whitespace=nowarn app/zz_back.patch || exit 3
  (cd $S && go test -c -o ../../../old.exe .) || exit 4
  BIN=old.exe; say old "$L"
  exit 0
fi
rm -f $S/lose_*.go $S/zz_dbg.go
git apply -R --whitespace=nowarn app/zz_back.patch || exit 3
(cd $S && go test -c -o ../../../old.exe .) || exit 4
BIN=old.exe; say old "$NEW"
git apply --whitespace=nowarn app/zz_back.patch || exit 5
git checkout -q -- $S/nothing 2>/dev/null
cat > $S/zz_dbg.go <<'GO'
package sync

func (e *engine) dbg(f string, a ...any) {}
func dbgBatch(batch []change) string { return "" }
GO
(cd $S && go test -c -o ../../../new.exe .) || exit 6
BIN=new.exe; H=10; say swap '^TestLossTwoFoldersThatSwapTwice$' -test.count=40 | grep -v '  --- PASS'
sed -i 's/^\tother, err := e.otherName(it.path)$/\tother, err := "", error(nil)/' $S/apply.go
grep -c 'other, err := "", error(nil)' $S/apply.go
(cd $S && go test -c -o ../../../without.exe .) || exit 6
(cd $S && git diff --stat . | tail -1)
export LUNAFOLD_SYNC_STORM_FROM=800000 LUNAFOLD_SYNC_STORM_SEEDS=30
BIN=without.exe; H=6; say without '^TestStormCapitals$'
grep -a -o -E '(GONE|LOST|UNDONE|sides): .{0,90}' without.log | sort | uniq -c | sort -rn | head -30
exit 0
