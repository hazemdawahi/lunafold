set +e
# stories.sh <times> <seed>...: each story of TestMeetGitStory so many times, and how often it is red
T=$1; shift
cd app; for i in 1 2 3 4 5 6; do go mod download && break; sleep 15; done
go test -c -o /tmp/s.test ./internal/sync || exit 1
cd internal/sync
one() { timeout 280 /tmp/s.test -test.run '^TestMeetGitStory$' -test.v > /tmp/st-$1-$2.txt 2>&1; echo $? > /tmp/st-$1-$2.rc; }
export STORY_REFS=
n=0
for s in "$@"; do for k in $(seq 1 $T); do
  STORY_SEEDS=$s-$s one $s $k &
  n=$((n+1)); [ $((n%4)) = 0 ] && wait
done; done; wait
bad=0
for s in "$@"; do r=0; for k in $(seq 1 $T); do [ "$(cat /tmp/st-$s-$k.rc)" = 0 ] || { r=$((r+1)); last=/tmp/st-$s-$k.txt; }; done
  echo "STORY $s red $r of $T"
  for k in $(seq 1 $T); do [ "$(cat /tmp/st-$s-$k.rc)" = 0 ] || { bad=1; echo "  $s play $k:"; grep -a -v "^=== \|^SAY\|^time=\|^ZZ" /tmp/st-$s-$k.txt | head -${LINES_OF:-14} | cut -c1-260 | sed "s/^/  $s| /"; }; done
done
echo "RESULT $bad"; exit 0
