cd "$(dirname "$0")/.."; r=0
bash srpmut/seeds.sh 10 20107 || r=1
(cd app && go vet ./internal/sync && go test -race -count=1 -timeout 25m -run '^(TestStormSigned|TestHackedHub.*|TestHackedServer.*|TestTheHub.*|TestSignedPairs|TestAWaiting.*|TestKept.*)$' ./internal/sync 2>&1 | grep -vE '^(time=|=== )' | cut -c1-300 | tail -40; exit ${PIPESTATUS[0]}) || r=1
bash srpmut/seeds.sh 1 1500574 1196 1160 1150 1518 1262 1714 50270 50786 130493 1219 1222 1277 1098 500502 301154 301607 701808 701959 1504 3601 2366 || r=1
exit $r
