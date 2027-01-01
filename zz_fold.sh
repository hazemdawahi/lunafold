# a disk that folds names as a Mac does, for the computers of the tale
set -e
sudo modprobe utf8data 2>/dev/null || true
for try in ext4 tmpfs; do
  sudo mkdir -p /mnt/fold
  if [ $try = ext4 ]; then
    truncate -s 6G /tmp/fold.img && mkfs.ext4 -q -O casefold -E encoding=utf8 /tmp/fold.img && sudo mount -o loop /tmp/fold.img /mnt/fold || { sudo dmesg | tail -3; continue; }
    sudo mkdir /mnt/fold/f && sudo chattr +F /mnt/fold/f || { sudo umount /mnt/fold; continue; }
  else
    sudo mount -t tmpfs -o size=4G,casefold tmpfs /mnt/fold || continue
    sudo mkdir /mnt/fold/f && sudo chattr +F /mnt/fold/f || { sudo umount /mnt/fold; continue; }
  fi
  sudo chmod 777 /mnt/fold/f; touch /mnt/fold/f/a; if [ -e /mnt/fold/f/A ]; then echo "FOLDS with $try"; rm /mnt/fold/f/a; exit 0; fi
done
echo "NO FOLDING DISK"; exit 3
