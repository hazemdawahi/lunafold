# contracts, the hub, and the small packages
cd "$(dirname "$0")/.."; r=0; top=$PWD
make contracts 2>&1 | grep -vE "^✓|^ ✓" | tail -40 | cut -c1-220; [ "${PIPESTATUS[0]}" = 0 ] || { echo "RED contracts"; r=1; }
cd "$top/app" && for os in linux windows darwin; do GOOS=$os CGO_ENABLED=0 go vet ./internal/sync ./internal/contract ./internal/contract/fakes ./internal/signing ./internal/hubtest && echo "vet $os ok" || { echo "RED vet $os"; r=1; }; done
go test -race -count=1 ./internal/contract/... ./internal/signing ./internal/hubtest 2>&1 | tail -20 || r=1
cd "$top/router" && npm ci --no-audit --no-fund >/dev/null 2>&1 && npx tsc --noEmit && echo "router tsc ok" || { echo "RED tsc"; r=1; }
npx vitest run test/signed-changes.test.ts test/files.test.ts 2>&1 | tail -15 | cut -c1-200; [ "${PIPESTATUS[0]}" = 0 ] || { echo "RED router"; r=1; }
exit $r
