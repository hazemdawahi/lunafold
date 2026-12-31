# storm.sh <first seed> <minutes>
cd "$(dirname "$0")/../app/internal/sync"
go test -race -c -o /tmp/s.test . || exit 1
end=$(( $(date +%s) + $2 * 60 )); seed=$1; red=0; n=0
while [ "$(date +%s)" -lt "$end" ]; do
  LUNAFOLD_TEST_SEED=$seed LUNAFOLD_TEST_SEEDS=64 /tmp/s.test -test.run '^TestStormSigned$' -test.v -test.timeout=6m > /tmp/o.txt 2>&1 || red=1
  grep -E 'seeds from' /tmp/o.txt | cut -c1-300
  grep -v -E '^=== |^ok|^PASS' /tmp/o.txt | grep -v 'seeds from' | cut -c1-260 | head -300
  seed=$(( seed + 64 )); n=$(( n + 64 ))
done
echo "STORM from $1: $n stories, red=$red"
exit $red
