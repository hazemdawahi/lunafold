#!/bin/sh
# A pretended training for a server (runs 5 and 8 of docs/integration/real-machines.md). e2e/real/training.ts and hour.ts put
# it into a folder of their own in the linked folder, and `lunafold run` starts it there. training.ps1 is the same for Windows.
#
#   sh training.sh 180
#
# For so many minutes it writes beside itself, and shows: every 3 seconds a line with the time, the step and its own process.
# Every 10 minutes it adds a file of 8 MB with its checksum. It needs no graphics card. Where it sees an NVIDIA card, it notes
# once a minute what the card does. Of a file input.bin it notes the checksum at its start: that is what the command read. It
# deletes nothing: a second start shows in the log. The second number is the seconds between two lines, to try it quickly.
set -eu
steps=$((${1:-180} * 20))
every=${2:-${LUNAFOLD_TRAINING_EVERY:-3}}
cd "$(dirname "$0")"

checksum() {
  if command -v sha256sum > /dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d ' ' -f 1
}

if [ -f input.bin ]; then checksum input.bin >> read.txt; fi
step=0
while [ "$step" -lt "$steps" ]; do
  step=$((step + 1))
  echo "$(date +%s) $step $$" | tee -a log.txt
  if [ $((step % 20)) -eq 0 ] && command -v nvidia-smi > /dev/null; then
    nvidia-smi --query-gpu=name,utilization.gpu,memory.used --format=csv,noheader >> card.txt || true
  fi
  if [ $((step % 200)) -eq 0 ]; then
    file=checkpoint-$((step / 200)).bin
    head -c 8388608 /dev/urandom > "$file.part"
    sum=$(checksum "$file.part")
    mv "$file.part" "$file"
    echo "$sum $file" >> checksums.txt
  fi
  sleep "$every"
done
echo "$(date +%s) end $$" | tee -a log.txt
