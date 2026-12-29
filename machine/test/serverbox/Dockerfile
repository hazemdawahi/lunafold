# The "server in a box" of the own-server tests (ownserver_test.go and addserver_test.go in machine/test/imagetest):
# containers that stand in for a rented Linux server and for the parts of the internet it talks to, so the whole
# own-machine path (machine.md §6) runs on one computer. Build one stage at a time, from this directory:
#   docker buildx build --target docker -t <name> machine/test/serverbox
#
#   bare    Ubuntu LTS with an SSH server, sudo and curl, as a provider hands a server over; no Docker.
#           Users: owner and plain, both with sudo and no password, and root, who log in with a key; asks, who logs in
#           with a key and whose sudo wants a password; typed, who logs in with a password alone and whose sudo wants
#           none. The password of both is "correct horse".
#   server  bare with systemd, which Ubuntu's own Docker package needs for its start (run it privileged): a server that
#           gets Docker from the test.
#   docker  bare with Docker and compose from Ubuntu's own packages, and its own Docker daemon (run it privileged).
#           owner is in the docker group; plain is not, as a user is right after Docker was installed.
#   host    docker with Ubuntu's real systemd as the first process, for the power tests (power_test.go): a power-off
#           that the server asks of itself ends the container, and `docker start` is its power button.
#   gpu     host with a played NVIDIA L4 whose driver works, for the test of a server's GPU (servergpu_test.go). It is built with
#           the folder of the played driver's library:
#             --build-context gpu-stubs=deploy/test/testdata/gpu
#   net     the tools of the stand-in internet: a registry for the machine image and TCP forwarders.
#   source  net with a package source: Ubuntu's own packages of Docker and what they need, for a box that gets Docker
#           with apt-get and has no way out.
#   toolkit net with NVIDIA's own package source, signed by NVIDIA: the four packages of the version in the build
#           argument TOOLKIT.
ARG UBUNTU=ubuntu:24.04@sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18

FROM ${UBUNTU} AS bare
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-server sudo curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*
RUN useradd --create-home --shell /bin/bash owner \
 && useradd --create-home --shell /bin/bash plain \
 && useradd --create-home --shell /bin/bash asks \
 && useradd --create-home --shell /bin/bash typed \
 && printf '%s\n' 'asks:correct horse' 'typed:correct horse' | chpasswd \
 && printf '%s\n' 'owner ALL=(ALL) NOPASSWD:ALL' 'plain ALL=(ALL) NOPASSWD:ALL' 'typed ALL=(ALL) NOPASSWD:ALL' 'asks ALL=(ALL) ALL' \
      > /etc/sudoers.d/90-serverbox \
 && chmod 0440 /etc/sudoers.d/90-serverbox \
 && printf '%s\n' 'PasswordAuthentication no' 'KbdInteractiveAuthentication no' 'PermitRootLogin prohibit-password' \
      > /etc/ssh/sshd_config.d/10-serverbox.conf \
 && printf '%s\n' 'Match User typed' '  PasswordAuthentication yes' '  PubkeyAuthentication no' \
      > /etc/ssh/sshd_config.d/20-typed.conf
COPY --chmod=0755 entrypoint.sh /usr/local/sbin/serverbox-entrypoint
EXPOSE 22
ENTRYPOINT ["/usr/local/sbin/serverbox-entrypoint"]

FROM bare AS server
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends systemd systemd-sysv dbus
# Docker's data cannot live on the container's own overlay filesystem, so both of its folders are volumes.
VOLUME /var/lib/docker /var/lib/containerd

FROM bare AS docker
ARG DEBIAN_FRONTEND=noninteractive
# pigz: Docker unpacks pulled layers with it when it is there. dnsmasq: see entrypoint.sh.
RUN apt-get update \
 && apt-get install -y --no-install-recommends docker.io docker-compose-v2 pigz dnsmasq-base \
 && rm -rf /var/lib/apt/lists/* \
 && usermod -aG docker owner
# The daemon's data cannot live on the container's own overlay filesystem.
VOLUME /var/lib/docker

FROM docker AS host
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends systemd systemd-sysv dbus libpam-systemd \
 && rm -rf /var/lib/apt/lists/*
# Nothing here sets a device, a clock or a kernel setting: they are the computer's that runs the test.
RUN systemctl mask systemd-udevd.service systemd-udev-trigger.service systemd-udevd-control.socket systemd-udevd-kernel.socket \
      systemd-sysctl.service systemd-modules-load.service systemd-resolved.service systemd-networkd.service \
      systemd-timesyncd.service systemd-firstboot.service systemd-remount-fs.service getty.target console-getty.service \
      sys-kernel-debug.mount sys-kernel-tracing.mount dev-hugepages.mount dev-mqueue.mount
RUN printf '%s\n' '[Unit]' 'Before=docker.service' '[Service]' 'ExecStart=/usr/sbin/dnsmasq --keep-in-foreground --conf-file=/etc/serverbox-names.conf' \
      '[Install]' 'WantedBy=multi-user.target' > /etc/systemd/system/serverbox-names.service \
 && systemctl enable serverbox-names.service docker.service
COPY --chmod=0755 host.sh /usr/local/sbin/serverbox-host
# Here Ubuntu's own containerd runs, with its data outside of Docker's.
VOLUME /var/lib/containerd
ENV container=docker
STOPSIGNAL SIGRTMIN+3
ENTRYPOINT ["/usr/local/sbin/serverbox-host"]

FROM ${UBUNTU} AS card
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev
COPY --from=gpu-stubs cuda_stub.c /
RUN gcc -shared -fPIC -Wall -Wextra -Werror -o /libcuda.so.1 /cuda_stub.c

FROM host AS gpu
COPY --from=card /libcuda.so.1 /usr/local/lib/
COPY --chmod=0755 nvidia-smi.sh /usr/bin/nvidia-smi
COPY --chmod=0755 card.sh /usr/local/sbin/serverbox-card
# NVIDIA's toolkit asks the driver's own libraries for the list of what a container gets, and this driver has none: the
# service that it brings writes the list of the played card instead. All else of it stays as NVIDIA ships it.
RUN mkdir -p /etc/systemd/system/nvidia-cdi-refresh.service.d \
 && printf '%s\n' '[Service]' 'ExecCondition=' 'ExecStart=' 'ExecStart=/usr/bin/nvidia-smi -L' 'ExecStart=/usr/local/sbin/serverbox-card list' \
      > /etc/systemd/system/nvidia-cdi-refresh.service.d/90-serverbox.conf
ENTRYPOINT ["/usr/local/sbin/serverbox-card"]

FROM ${UBUNTU} AS net
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends socat docker-registry \
 && rm -rf /var/lib/apt/lists/* \
 && printf '%s\n' 'version: 0.1' 'storage:' '  filesystem:' '    rootdirectory: /var/lib/registry' 'http:' '  addr: :5000' \
      > /etc/serverbox-registry.yml
COPY --chmod=0755 hub.sh /usr/local/bin/serverbox-hub

# What apt-get takes for Docker on the stage server, as Ubuntu has it on the day of the build. apparmor: install.sh asks for
# it where the kernel uses it, which is the kernel of the computer that runs the test.
FROM server AS packages
ARG DEBIAN_FRONTEND=noninteractive
RUN mkdir -p /srv/packages/partial \
 && apt-get update \
 && apt-get install -y --download-only --no-install-recommends -o Dir::Cache::archives=/srv/packages docker.io docker-compose-v2 apparmor \
 && apt-get install -y --no-install-recommends dpkg-dev \
 && cd /srv/packages \
 && dpkg-scanpackages . > Packages

FROM net AS source
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends busybox-static dnsmasq-base
COPY --from=packages /srv/packages /srv/packages
COPY --chmod=0755 door.sh /usr/local/bin/serverbox-door

FROM net AS toolkit
ARG DEBIAN_FRONTEND=noninteractive
ARG TARGETARCH
ARG TOOLKIT
RUN apt-get update && apt-get install -y --no-install-recommends busybox-static curl ca-certificates
RUN folder=libnvidia-container/stable/deb/$TARGETARCH \
 && mkdir -p "/srv/nvidia/$folder" \
 && cd "/srv/nvidia/$folder" \
 && for file in InRelease Packages Packages.xz nvidia-container-toolkit_${TOOLKIT}_$TARGETARCH.deb \
      nvidia-container-toolkit-base_${TOOLKIT}_$TARGETARCH.deb libnvidia-container-tools_${TOOLKIT}_$TARGETARCH.deb \
      libnvidia-container1_${TOOLKIT}_$TARGETARCH.deb; do \
      curl -fsSLO "https://nvidia.github.io/$folder/$file" || exit 1; \
    done
COPY --chmod=0755 toolkit.sh /usr/local/bin/serverbox-toolkit
