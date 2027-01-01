set +e
# seven.sh <times> <seed>: the whole text of the first two red plays and of one green play of a Git story
T=$1; s=$2
cd app; for i in 1 2 3 4 5 6; do go mod download && break; sleep 15; done
go test -c -o /tmp/s.test ./internal/sync || exit 1
cd internal/sync
export STORY_REFS=1 STORY_SAY=1
for k in $(seq 1 $T); do
  ( STORY_SEEDS=$s-$s timeout 280 /tmp/s.test -test.run '^TestMeetGitStory$' -test.v > /tmp/st-$k.txt 2>&1; echo $? > /tmp/st-$k.rc ) &
  [ $((k%4)) = 0 ] && wait
done; wait
r=0; shown=0; green=
for k in $(seq 1 $T); do
  if [ "$(cat /tmp/st-$k.rc)" = 0 ]; then green=/tmp/st-$k.txt; else r=$((r+1)); if [ $shown -lt 2 ]; then shown=$((shown+1)); echo "=== RED PLAY $k"; cut -c1-900 /tmp/st-$k.txt | head -700; fi; fi
done
echo "=== A GREEN PLAY"; cut -c1-900 $green | head -500
echo "STORY $s red $r of $T"; exit 0
