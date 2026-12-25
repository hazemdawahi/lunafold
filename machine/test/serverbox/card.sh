#!/bin/sh
# Each boot of the stage `gpu` (see Dockerfile): a played NVIDIA L4 on the PCI bus with its device file, then the start of
# the stage `host`. With the file /etc/serverbox-card-broken the card is on the bus, and its driver does not answer.
# The setup of the GPU and Lunafold's container both read the kernel's boot id here, which a restart of the box keeps.
#
#   serverbox-card list   writes the list of what a container gets of the card, for the service of NVIDIA's toolkit
set -eu

if [ "${1:-}" = list ]; then
  mkdir -p /var/run/cdi
  cat > /var/run/cdi/nvidia.yaml.new << LIST
cdiVersion: "0.5.0"
kind: nvidia.com/gpu
devices:
  - name: all
    containerEdits:
      deviceNodes:
        - path: /dev/nvidia0
containerEdits:
  mounts:
    - hostPath: /usr/local/lib/libcuda.so.1
      containerPath: /usr/lib/$(uname -m)-linux-gnu/libcuda.so.1
      options: [ro, nosuid, nodev, rbind, rprivate]
    - hostPath: /usr/bin/nvidia-smi
      containerPath: /usr/bin/nvidia-smi
      options: [ro, nosuid, nodev, rbind, rprivate]
LIST
  mv /var/run/cdi/nvidia.yaml.new /var/run/cdi/nvidia.yaml
  exit
fi

bus=/sys/bus/pci/devices
mount -t tmpfs -o mode=0755 serverbox-card "$bus"
card=$bus/0000:00:1e.0
mkdir "$card"
echo 0x10de > "$card/vendor"
echo 0x030200 > "$card/class"
echo 0x27b8 > "$card/device"
ln -s ../../../../bus/pci/drivers/nvidia "$card/driver"
# The null device, which only root may open, as the files of some drivers.
if [ ! -e /etc/serverbox-card-broken ]; then mknod -m 0600 /dev/nvidia0 c 1 3; fi

exec serverbox-host
