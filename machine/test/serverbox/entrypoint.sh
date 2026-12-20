#!/bin/sh
# Start of a "server in a box" (see Dockerfile): the login key, a host key of its own, then the SSH server. Where
# Docker is installed it also starts the Docker daemon, as a server's init system would.
#
#   SERVERBOX_AUTHORIZED_KEY   the public key that may log in as owner, plain and root (required)
#   SERVERBOX_TRUSTED_CA       the certificate (PEM) of the authority that signs for the test's stand-in internet, added
#                              to the trusted roots before anything starts (optional)
set -eu

key=${SERVERBOX_AUTHORIZED_KEY:?set SERVERBOX_AUTHORIZED_KEY to the public key that may log in}
for user in root owner plain; do
  home=$(getent passwd "$user" | cut -d: -f6)
  install -d -m 0700 -o "$user" -g "$user" "$home/.ssh"
  printf '%s\n' "$key" > "$home/.ssh/authorized_keys"
  chown "$user:$user" "$home/.ssh/authorized_keys"
  chmod 0600 "$home/.ssh/authorized_keys"
done

if [ -n "${SERVERBOX_TRUSTED_CA:-}" ]; then
  printf '%s\n' "$SERVERBOX_TRUSTED_CA" > /usr/local/share/ca-certificates/serverbox.crt
  update-ca-certificates > /dev/null 2>&1
fi

rm -f /etc/ssh/ssh_host_*
ssh-keygen -A > /dev/null
mkdir -p /run/sshd

if command -v dockerd > /dev/null 2>&1; then
  # cgroup v2: move this container's processes out of its root group, so the daemon can give its containers their
  # controllers (as Docker's own docker-in-docker image does).
  if [ -f /sys/fs/cgroup/cgroup.controllers ]; then
    mkdir -p /sys/fs/cgroup/init
    xargs -rn1 < /sys/fs/cgroup/cgroup.procs > /sys/fs/cgroup/init/cgroup.procs 2> /dev/null || :
    sed -e 's/ / +/g' -e 's/^/+/' < /sys/fs/cgroup/cgroup.controllers > /sys/fs/cgroup/cgroup.subtree_control
  fi
  # Names: this container's resolver is Docker's, on a loopback address that the containers of the daemon below
  # cannot reach. dnsmasq hands their questions on to it from an address they can reach, so a container in the box
  # resolves what the box resolves, as on a real server. No cache: a name the test takes away is gone at once.
  addr=$(hostname -i | cut -d' ' -f1)
  dnsmasq --listen-address="$addr" --bind-interfaces --cache-size=0 --no-hosts
  mkdir -p /etc/docker
  printf '{"dns": ["%s"]}\n' "$addr" > /etc/docker/daemon.json
  dockerd > /var/log/dockerd.log 2>&1 &
fi

exec /usr/sbin/sshd -D -e
