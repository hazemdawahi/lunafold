#!/bin/sh
# A pretended training for a server (run 5 of docs/integration/real-machines.md). e2e/real/training.ts puts it into a
# folder of its own in the linked folder, and the agent on the server starts it there:
#
#   sh lunafold-training-test/training.sh 180
#
# For so many minutes it writes beside itself: every 3 seconds a line with the time, the step and its own process, and
# every 10 minutes a file of 8 MB with its checksum. It needs no graphics card. Where it sees an NVIDIA card, it notes
# once a minute what the card does. It deletes nothing: a second start shows in the log.
set -eu
steps=$((${1:-180} * 20))
every=${LUNAFOLD_TRAINING_EVERY:-3}
cd "$(dirname "$0")"

checksum() {
  if command -v sha256sum > /dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d ' ' -f 1
}

step=0
while [ "$step" -lt "$steps" ]; do
  step=$((step + 1))
  echo "$(date +%s) $step $$" >> log.txt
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
echo "$(date +%s) end $$" >> log.txt
