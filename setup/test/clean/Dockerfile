# The clean computers of run.mjs: Ubuntu, Node 22 and a person without root. Nothing of Lunafold is in them.
#   plain    no systemd, no git; a person at its own screen
#   server   the bare server of machine/test/serverbox with systemd and git; the person comes over SSH
# The world around it has one thing in /opt/hub, where nobody looks: the wrangler that runs the hub. `setup` is that folder of
# the repository (run.mjs), whose lockfile names the same version as router's.
ARG BARE=ubuntu:24.04@sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18

FROM node:22.22.1-bookworm-slim@sha256:4f77a690f2f8946ab16fe1e791a3ac0667ae1c3575c3e4d0d4589e9ed5bfaf3d AS node
RUN cd /usr/local/bin && ls | grep -vxE 'node|npm|npx' | xargs rm

FROM node AS hub
WORKDIR /opt/hub
COPY --from=setup package.json package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund && rm -rf /root/.npm

FROM ubuntu:24.04@sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18 AS plain
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates \
 && rm -rf /var/lib/apt/lists/*
COPY --from=node /usr/local/bin /usr/local/bin
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
COPY --from=hub /opt/hub /opt/hub
RUN useradd --create-home --shell /bin/bash sam
ENTRYPOINT ["sleep", "infinity"]

FROM ${BARE} AS server
ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends systemd systemd-sysv dbus dbus-user-session libpam-systemd git \
 && rm -rf /var/lib/apt/lists/* \
 && systemctl enable ssh.service
COPY --from=node /usr/local/bin /usr/local/bin
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
COPY --from=hub /opt/hub /opt/hub
RUN useradd --create-home --shell /bin/bash sam
ENTRYPOINT ["/sbin/init"]
