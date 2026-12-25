#!/bin/sh
# nvidia-smi of the played card (see Dockerfile, stage gpu), on the server and in a container that got the card. Without
# the card's device file it says what the real one says when the driver does not answer.
if [ ! -c /dev/nvidia0 ]; then
  echo "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver. Make sure that the latest NVIDIA driver is installed and running."
  exit 9
fi
case "$*" in
  '--query-gpu=name,memory.total,driver_version --format=csv,noheader,nounits') echo 'NVIDIA L4, 23034, 580.126.09' ;;
  '--query-gpu=name,memory.total --format=csv,noheader,nounits') echo 'NVIDIA L4, 23034' ;;
  '--query-compute-apps=pid --format=csv,noheader') ;; # no program computes on it
  -L) echo 'GPU 0: NVIDIA L4 (UUID: GPU-00000000-0000-0000-0000-000000000000)' ;;
  *)
    echo "the played nvidia-smi does not know: $*" >&2
    exit 2
    ;;
esac
