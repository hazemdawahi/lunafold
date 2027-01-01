cd app
say() { grep 'STORY\|TOTAL\|COST\|^ok\|^FAIL\|panic\|put away'; }
echo "=== the cost, now"; WAITS_COST=20000 go test -count=1 -timeout 12m -run '^TestWaitsCost$' ./internal/sync 2>&1 | say
echo "=== without the repair of point 63"; (cd .. && git apply -R zz_p63.patch) || exit 9
WAITS_MINUTES=4 WAITS_SEEDS=1-300 go test -count=1 -timeout 12m -parallel 24 -run '^TestWaitsStory$' ./internal/sync 2>&1 | say | cut -c1-330
(cd .. && git apply zz_p63.patch && git apply -R zz_d1745.patch) || exit 9
sed -i 's/ + len(e.stand.unread)//; s/e.stand.still, e.stand.unread, e.stand.barred/e.stand.still, 0, e.stand.barred/' internal/sync/waits_story_test.go
echo "=== before D-1745"; WAITS_MINUTES=4 WAITS_SEEDS=1-300 go test -count=1 -timeout 12m -parallel 24 -run '^TestWaitsStory$' ./internal/sync 2>&1 | say | cut -c1-330
echo "=== the cost, before"; WAITS_COST=20000 go test -count=1 -timeout 12m -run '^TestWaitsCost$' ./internal/sync 2>&1 | say
