set -e
[ "$1" = none ] || git apply -R "$1"
cd app; go test -c -o "$RUNNER_TEMP/t" ./internal/sync; cd internal/sync
LUNAFOLD_TALE_FROM=$2 LUNAFOLD_TALE_SEEDS=1400 LUNAFOLD_TALE_SHORT=0 LUNAFOLD_TALE_RED=500 "$RUNNER_TEMP/t" -test.run '^TestTaleOfFiles$' -test.timeout 24m
