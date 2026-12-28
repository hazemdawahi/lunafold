#!/bin/sh
# Stands for the tests of a backend, run beside train.sh on another machine (run-there.test.ts), and prints as pytest does.
#   sh tests.sh <tag> <seconds>
# starts.log and ends.log are those of train.sh. At its end it writes results/junit.xml and results/same.txt.
set -eu
tag=$1 seconds=$2
echo "$tag $(date +%s) $$" >> "$HOME/starts.log"
trap 'code=$?; echo "$tag $(date +%s) $code" >> "$HOME/ends.log"' EXIT
trap 'exit 143' TERM INT HUP

echo "============================= test session starts =============================="
echo "the note says: $(cat note.txt)"
if [ -d data ]; then
  for f in data/*; do echo "$f has $(($(wc -c < "$f"))) bytes"; done
fi
echo "collected $seconds items"
echo
n=0
while [ "$n" -lt "$seconds" ]; do
  sleep 1
  n=$((n + 1))
  printf 'tests/test_backend.py::test_%d PASSED [%3d%%]\n' "$n" $((n * 100 / seconds))
done
mkdir -p results
fresh=results/.lunafold-tmp-$tag
{
  echo '<?xml version="1.0" encoding="utf-8"?>'
  echo "<testsuites><testsuite name=\"$tag\" tests=\"$seconds\" failures=\"0\" time=\"$seconds\" timestamp=\"$(date +%s)\"/></testsuites>"
} > "$fresh"
mv "$fresh" results/junit.xml
echo "from tests.sh $tag" > results/same.txt
echo "============================== $seconds passed in ${seconds}.00s =============================="
