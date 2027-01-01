cd internal/sync && python3 ../../zz_trace.py && cd ../..
one() { LUNAFOLD_TEST_SEED=$1 LUNAFOLD_TEST_SEEDS=1 go test -count=1 -timeout 3m -v -run '^TestStoryData$' ./internal/sync; }
echo HAND; LUNAFOLD_TRACE=1 go test -count=1 -timeout 4m -v -run "$1" ./internal/sync 2>&1 | grep -a 'TRACE\|zz_story\|^ *---\|panic' | cut -c1-420 | tail -150 || true
for s in $2; do echo "PLAY $s"; LUNAFOLD_TRACE=1 one $s 2>&1 | grep -a 'RED\|BUSY\|TRACE\|SENDS\|SAID\|^ok' | grep -a -v 'outputs' | cut -c1-360 | tail -14 || true; done
