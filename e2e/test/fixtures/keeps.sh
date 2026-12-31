#!/bin/sh
# Stands for a command that runs for long and reads its project again and again: a training over night, or a dev server
# (run-there.test.ts). It lies in the project and runs there.
#   sh keeps.sh <tag>
# starts.log and ends.log are those of train.sh. Each second it prints what note.txt says at that moment and writes
# results/metrics.json in place. It ends once end-<tag> lies in the home folder of the machine, after 15 minutes at the latest.
set -eu
tag=$1
echo "$tag $(date +%s) $$" >> "$HOME/starts.log"
trap 'code=$?; echo "$tag $(date +%s) $code" >> "$HOME/ends.log"' EXIT
trap 'exit 143' TERM INT HUP

mkdir -p results
n=0
while [ ! -e "$HOME/end-$tag" ] && [ "$n" -lt 900 ]; do
  n=$((n + 1))
  echo "reads: $(cat note.txt)"
  echo "{\"by\":\"$tag\",\"step\":$n}" > results/metrics.json
  sleep 1
done
echo "it is over"
