# the directed tests with -race, then every named story once
cd "$(dirname "$0")/.."; r=0
T='TestSigned.*|TestHub.*|TestTheHub.*|TestDB.*|TestA.*Wal.*|TestAPair.*|TestTwo.*|TestOnlyTheDatabase.*|TestKilled.*|TestA409.*|TestADatabase.*|TestAWaiting.*|TestAServer.*|TestAComputer.*|TestAFile.*|TestARow.*|TestTakenOver.*|TestTheLa.*|TestTheFirst.*|TestAPermission.*|TestANew.*|TestAForged.*|TestAHub.*|TestAStop.*|TestNoRoom.*|TestALate.*|TestAHalf.*|TestABroken.*|TestAClock.*|TestAClosed.*|TestADelete.*|TestHeldDeletes.*|TestDeletesOf.*|TestANumber.*|TestAnOldState.*|TestHacked.*|TestTheLine.*|TestKept.*|TestAProject.*|TestReadChanges.*|TestWhatAn.*'
(cd app && go test -race -count=1 -timeout 25m -run "^($T)\$" ./internal/sync 2>&1 | grep -vE '^(time=|=== )' | cut -c1-500 | tail -80; exit ${PIPESTATUS[0]}) || r=1
bash srpmut/seeds.sh 1 1300323 1300286 1500603 1501443 1500574 1100343 1501046 1300915 1196 1160 1150 1518 1262 1549 1714 1809 50270 50786 130493 1219 1222 1277 1098 500502 301154 301607 50151 701808 701959 700161 1504 1395 3601 2366 3743 2197 || r=1
exit $r
