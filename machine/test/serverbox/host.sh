#!/bin/sh
# Each boot of the stage `host` (see Dockerfile): what its network and the test's stand-in internet need, a boot id of
# its own (every container of a computer shows the kernel's), then systemd as the first process.
#
#   SERVERBOX_TRUSTED_CA       as in entrypoint.sh
#   SERVERBOX_AUTHORIZED_KEY   as there: with it people log in here too (optional)
set -eu

printf '%s\n' "$SERVERBOX_TRUSTED_CA" > /usr/local/share/ca-certificates/serverbox.crt
update-ca-certificates > /dev/null 2>&1
# Containers in the box ask serverbox-names.service, as entrypoint.sh says; the address can change with a boot.
addr=$(hostname -i | cut -d' ' -f1)
printf '%s\n' user=root "listen-address=$addr" bind-interfaces cache-size=0 no-hosts > /etc/serverbox-names.conf
mkdir -p /etc/docker
printf '{"dns": ["%s"]}\n' "$addr" > /etc/docker/daemon.json
control=/var/lib/lunafold/lunafold-machine/control
if [ -d "$control" ]; then cat /proc/sys/kernel/random/uuid > "$control/boot"; fi
if [ -n "${SERVERBOX_AUTHORIZED_KEY:-}" ]; then exec serverbox-entrypoint; fi
exec /sbin/init
