#!/bin/sh
# Start of a "server in a box" (see Dockerfile): the login key, a host key of its own, then the SSH server. Where
# Docker is installed it also starts the Docker daemon, as a server's init system would.
#
#   SERVERBOX_AUTHORIZED_KEY   the public keys, a line each, that may log in as root, owner, plain and asks (required)
#   SERVERBOX_TRUSTED_CA       the certificate (PEM) of the authority that signs for the test's stand-in internet, added
#                              to the trusted roots before anything starts (optional)
#   SERVERBOX_PACKAGES         the package source that stands in for Ubuntu's (optional)
#   SERVERBOX_DNS              the resolver for the containers of a Docker that is installed later (optional)
set -eu

key=${SERVERBOX_AUTHORIZED_KEY:?set SERVERBOX_AUTHORIZED_KEY to the public key that may log in}
for user in root owner plain asks; do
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

# A server that starts again keeps its key.
if [ ! -e /etc/serverbox-has-key ]; then
  rm -f /etc/ssh/ssh_host_*
  ssh-keygen -A > /dev/null
  : > /etc/serverbox-has-key
fi
mkdir -p /run/sshd

if [ -n "${SERVERBOX_PACKAGES:-}" ]; then
  printf 'Types: deb\nURIs: %s\nSuites: ./\nTrusted: yes\n' "$SERVERBOX_PACKAGES" > /etc/apt/sources.list.d/ubuntu.sources
fi

if [ -n "${SERVERBOX_DNS:-}" ]; then
  mkdir -p /etc/docker
  printf '{"dns": ["%s"]}\n' "$SERVERBOX_DNS" > /etc/docker/daemon.json
fi

# For a test in which something is awake (contracts/launch.md §2): every login and every unit has the switches.
if [ -n "${SERVERBOX_SWITCHES:-}" ]; then
  printf 'SetEnv %s\n' "$SERVERBOX_SWITCHES" > /etc/ssh/sshd_config.d/05-switches.conf
  mkdir -p /etc/systemd/system.conf.d
  printf '[Manager]\nDefaultEnvironment=%s\n' "$SERVERBOX_SWITCHES" > /etc/systemd/system.conf.d/switches.conf
fi

# The stage server: its init system starts the SSH server, and Docker once that is installed.
if [ -x /sbin/init ]; then exec /sbin/init; fi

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
