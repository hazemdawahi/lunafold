# from the top of the repository
set +e
(cd app && go test -race -count=3 -run '^TestAPairComesBetweenTwoTries$' ./internal/sync > /tmp/base.txt 2>&1; echo "BASE exit $?"; grep -a "STUCK\|LOST\|does not have\|^ok\|^FAIL\|hub: \|: db " /tmp/base.txt | cut -c1-400 | head -14)
git apply app/zz_fix.patch || exit 9
cd app/internal/sync && go vet . ; go test -race -c -o /tmp/m.test . || exit 1
/tmp/m.test -test.run '^TestAPairComesBetweenTwoTries$' -test.count=20 -test.v > /tmp/fix.txt 2>&1; a=$?; echo "FIX exit $a"; grep -a "STUCK\|LOST\|does not have\|^FAIL\|^PASS\|hub: \|: db " /tmp/fix.txt | cut -c1-500 | tail -8
mkdir /tmp/p; seq 400 | xargs -P 8 -n 1 bash -c '/tmp/m.test -test.run "^TestAHubThatGoesBackAgainAndAgain\$/^4\$" -test.v -test.timeout=6m > /tmp/p/$0.txt 2>&1 || mv /tmp/p/$0.txt /tmp/p/$0.red'
echo "STORY 4 with the repair: red $(ls /tmp/p | grep -c red) of 400"
for f in $(ls /tmp/p/*.red 2>/dev/null | head -2); do echo "== $f"; grep -a -v "^===" $f | cut -c1-600 | tail -30; done
[ $a = 0 ] && [ $(ls /tmp/p | grep -c red) = 0 ]
