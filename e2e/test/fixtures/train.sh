#!/bin/sh
# Stands for a training in the tests of commands on another machine (run-there.test.ts). It lies in the project and runs there.
#   sh train.sh <tag> <steps> [<megabytes>]
# Each start writes a line into starts.log in the home folder of the machine, where nothing syncs, and each end one into
# ends.log: a tag that stands there twice was started twice. It prints what is in note.txt and how much there is in data/,
# then its steps, one each second. At the end it writes checkpoints/last.bin and results/same.txt.
set -eu
tag=$1 steps=$2 megabytes=${3:-1}
echo "$tag $(date +%s) $$" >> "$HOME/starts.log"
trap 'code=$?; echo "$tag $(date +%s) $code" >> "$HOME/ends.log"' EXIT
trap 'exit 143' TERM INT HUP

echo "the note says: $(cat note.txt)"
if [ -d data ]; then
  for f in data/*; do echo "$f has $(($(wc -c < "$f"))) bytes"; done
fi
n=0
while [ "$n" -lt "$steps" ]; do
  sleep 1
  n=$((n + 1))
  echo "$n of $steps"
done
# Other bytes at each start, a hole in the middle, and in place in one step, as a training does it.
mkdir -p checkpoints results
fresh=checkpoints/.lunafold-tmp-$tag
dd if=/dev/urandom of="$fresh" bs=65536 count=8 2> /dev/null
dd if=/dev/urandom of="$fresh" bs=1048576 seek="$megabytes" count=1 2> /dev/null
mv "$fresh" checkpoints/last.bin
echo "from train.sh $tag" > results/same.txt
echo "the training is over"
