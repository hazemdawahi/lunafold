# bash app/zz_d.sh <from> <to>: the stories of TestAHubThatGoesBackAgainAndAgain with these seeds, with the repair
set +e
git apply app/zz_fix.patch || exit 9
cd app/internal/sync && sed -i "s/for seed := range int64(48) {/for seed := int64($1); seed < $2; seed++ {/" signed_back_sync_test.go && grep -c "seed < $2" signed_back_sync_test.go
go test -race -c -o /tmp/m.test . || exit 1
/tmp/m.test -test.run '^TestAHubThatGoesBackAgainAndAgain$' -test.v -test.parallel 8 -test.timeout 25m > /tmp/d.txt 2>&1; echo "exit $?"
echo "GREEN $(grep -ac '^ *--- PASS: TestAHubThatGoesBackAgainAndAgain/' /tmp/d.txt) RED $(grep -ac '^ *--- FAIL: TestAHubThatGoesBackAgainAndAgain/' /tmp/d.txt)"
red=$(grep -a '^ *--- FAIL: TestAHubThatGoesBackAgainAndAgain/' /tmp/d.txt | sed 's/.*Again\///;s/ .*//'); echo "RED SEEDS" $red
for s in $(echo $red | cut -d' ' -f1-6); do
  r=0; for k in 1 2 3 4 5 6 7 8 9 10; do /tmp/m.test -test.run "^TestAHubThatGoesBackAgainAndAgain\$/^$s\$" -test.v -test.timeout 5m > /tmp/one-$s.txt 2>&1 || { r=$((r+1)); cp /tmp/one-$s.txt /tmp/red-$s.txt; }; done; echo "ALONE $s red $r of 10"
done
grep -a "DATA RACE\|^panic" /tmp/d.txt | head -3
grep -a "STUCK\|LOST\|DIFFERENT\|noMixture\|mixture" /tmp/d.txt | cut -c1-700 | head -20
for s in $(echo $red | cut -d' ' -f1-4); do [ -f /tmp/red-$s.txt ] && { echo "== $s"; grep -a -v "^===" /tmp/red-$s.txt | cut -c1-500 | head -50; }; done
