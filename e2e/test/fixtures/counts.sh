#!/bin/sh
# Stands for a long command that somebody follows from another computer (run-elsewhere.test.ts). It lies in the project and
# runs there.
#   sh counts.sh <tag> <lines> [deaf]
# starts.log and ends.log are those of train.sh. Each second it prints one numbered line and adds the same line to a file of
# its own, results/<tag>-<pid>.txt. At its end it writes ignored/<tag>.bin, which git ignores. `deaf`: it and a program that it
# starts ignore every signal that can be ignored; both pids are in pids-<tag> in the home folder of the machine.
set -eu
tag=$1 lines=$2
echo "$tag $(date +%s) $$" >> "$HOME/starts.log"
trap 'code=$?; echo "$tag $(date +%s) $code" >> "$HOME/ends.log"' EXIT
if [ "${3:-}" = deaf ]; then
  trap '' TERM INT HUP
  (i=0; while [ "$i" -lt "$lines" ]; do i=$((i + 1)); sleep 1; done) &
  echo "$$ $!" > "$HOME/pids-$tag"
else
  trap 'exit 143' TERM INT HUP
fi

mkdir -p results ignored
n=0
while [ "$n" -lt "$lines" ]; do
  sleep 1
  n=$((n + 1))
  echo "$n of $lines" >> "results/$tag-$$.txt"
  echo "$n of $lines"
done
dd if=/dev/urandom of="ignored/$tag.bin" bs=65536 count=4 2> /dev/null
echo "all counted"
