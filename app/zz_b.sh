set +e
git apply app/zz_trace.patch || exit 9
cd app/internal/sync && go test -race -c -o /tmp/m.test . || exit 1
mkdir /tmp/p; seq 200 | xargs -P 8 -n 1 bash -c '/tmp/m.test -test.run "^TestAHubThatGoesBackAgainAndAgain\$/^4\$" -test.v -test.timeout=6m > /tmp/p/$0.txt 2>&1 || mv /tmp/p/$0.txt /tmp/p/$0.red'
echo "STORY 4 base: red $(ls /tmp/p | grep -c red) of 200"
for f in $(ls /tmp/p/*.red | head -2) $(grep -L xxx /tmp/p/*.txt | head -1); do echo "== $f"; grep -a "TR \(dev_\)\?alpha\|TR dev_alpha\|STUCK" $f | cut -c1-420 | head -34; done
echo "what the 409 says of the -wal, red and green:"
for f in /tmp/p/*.red; do grep -a "TR dev_alpha 409 delete shop/app.db-wal" $f | head -1 | sed 's/^[0-9.]* //' | cut -c1-90; done | sort | uniq -c
for f in /tmp/p/*.txt; do grep -a "TR dev_alpha 409 delete shop/app.db-wal" $f | head -1 | sed 's/^[0-9.]* //' | cut -c1-90; done | sort | uniq -c
