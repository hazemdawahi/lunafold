# The "server in a box" of the own-server test (machine/test/imagetest/ownserver_test.go): containers that stand in for
# a rented Linux server and for the parts of the internet it talks to, so the whole own-machine path (machine.md §6)
# runs on one computer. Build one stage at a time, from this directory:
#   docker buildx build --target docker -t <name> machine/test/serverbox
#
#   bare    Ubuntu LTS with an SSH server (keys only), sudo and curl, as a provider hands a server over; no Docker.
#           Users: owner and plain, both with sudo and no password, and root, who may log in with a key.
#   docker  bare with Docker and compose from Ubuntu's own packages, and its own Docker daemon (run it privileged).
#           owner is in the docker group; plain is not, as a user is right after Docker was installed.
#   net     the tools of the stand-in internet: a registry for the machine image and TCP forwarders.
ARG UBUNTU=ubuntu:24.04@sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18

FROM ${UBUNTU} AS bare
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-server sudo curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*
RUN useradd --create-home --shell /bin/bash owner \
 && useradd --create-home --shell /bin/bash plain \
 && printf '%s\n' 'owner ALL=(ALL) NOPASSWD:ALL' 'plain ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/90-serverbox \
 && chmod 0440 /etc/sudoers.d/90-serverbox \
 && printf '%s\n' 'PasswordAuthentication no' 'KbdInteractiveAuthentication no' 'PermitRootLogin prohibit-password' \
      > /etc/ssh/sshd_config.d/10-serverbox.conf
COPY --chmod=0755 entrypoint.sh /usr/local/sbin/serverbox-entrypoint
EXPOSE 22
ENTRYPOINT ["/usr/local/sbin/serverbox-entrypoint"]

FROM bare AS docker
ARG DEBIAN_FRONTEND=noninteractive
# pigz: Docker unpacks pulled layers with it when it is there. dnsmasq: see entrypoint.sh.
RUN apt-get update \
 && apt-get install -y --no-install-recommends docker.io docker-compose-v2 pigz dnsmasq-base \
 && rm -rf /var/lib/apt/lists/* \
 && usermod -aG docker owner
# The daemon's data cannot live on the container's own overlay filesystem.
VOLUME /var/lib/docker

FROM ${UBUNTU} AS net
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends socat docker-registry \
 && rm -rf /var/lib/apt/lists/* \
 && printf '%s\n' 'version: 0.1' 'storage:' '  filesystem:' '    rootdirectory: /var/lib/registry' 'http:' '  addr: :5000' \
      > /etc/serverbox-registry.yml
COPY --chmod=0755 hub.sh /usr/local/bin/serverbox-hub
