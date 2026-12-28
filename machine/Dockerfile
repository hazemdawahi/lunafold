# Lunafold cloud machine image, ghcr.io/hazemdawahi/lunafold-machine (contracts/machine.md §1).
#
# Build from the repository root (the build context):
#   docker buildx build -f machine/Dockerfile --platform linux/amd64,linux/arm64 .
#
# The lunafold binary (machine.md §1.1):
#   LUNAFOLD_BINARY=context (default): taken from the build context, ${LUNAFOLD_BINARY_DIR}/linux-<arch>/lunafold
#     (default directory machine/dist), a static linux build of app/cmd/lunafold.
#   LUNAFOLD_BINARY=source: compiled from app/ in a Go stage on the build platform (release builds, image.yml).
#   LUNAFOLD_GO_LDFLAGS: linker flags of the source build (e.g. a -X version stamp).
# LUNAFOLD_VERSION and LUNAFOLD_REVISION fill the OCI version and revision labels.

ARG LUNAFOLD_BINARY=context

FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c AS lunafold-source
ARG TARGETARCH
ARG LUNAFOLD_GO_LDFLAGS="-s -w"
WORKDIR /src/app
COPY app/go.mod app/go.sum ./
RUN go mod download
COPY app/ ./
# The daemon and runner are wired only with the build tag lunafold_wire while cmd/lunafold keeps a stub: like the
# Makefile's binaries and release.yml, pass it while a file there carries that constraint, and no tag once none does.
RUN tags=; if grep -q '^//go:build lunafold_wire$' cmd/lunafold/*.go; then tags=lunafold_wire; fi; \
    CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH \
    go build -trimpath -tags="$tags" -ldflags="$LUNAFOLD_GO_LDFLAGS" -o /out/linux-$TARGETARCH/lunafold ./cmd/lunafold

FROM scratch AS lunafold-context
ARG LUNAFOLD_BINARY_DIR=machine/dist
COPY ${LUNAFOLD_BINARY_DIR}/ /out/

FROM lunafold-${LUNAFOLD_BINARY} AS lunafold

FROM node:24-trixie-slim@sha256:dba4ec110a0d6a2f5c030319586a231e634325e344b80577e25f9cbf303aa6f7

SHELL ["/bin/bash", "-o", "pipefail", "-c"]
ARG DEBIAN_FRONTEND=noninteractive

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      git ripgrep jq curl ca-certificates openssh-client zip unzip procps less tini \
      python3 python3-venv libdrm-common pci.ids poppler-utils qpdf pandoc \
      libreoffice-calc-nogui libreoffice-writer-nogui libreoffice-impress-nogui \
      fonts-liberation2 fonts-dejavu-core \
 && rm -rf /var/lib/apt/lists/*

# For the projects of a session (contracts/environment.md): a compiler for packages without a ready build, with the headers
# of Postgres' client, which psycopg2 needs. Left out are lto-dump, a tool for work on gcc itself, and the libraries of
# -fsanitize, which only tests of a C program use.
RUN printf 'path-exclude=%s\n' '/usr/bin/*lto-dump*' '/usr/lib/gcc/*/lib*san.*' '/usr/lib/*/lib*san.so*' \
      > /etc/dpkg/dpkg.cfg.d/small-gcc \
 && apt-get update \
 && apt-get install -y --no-install-recommends build-essential pkg-config libpq-dev \
 && rm -rf /var/lib/apt/lists/*

# Their databases: only the programs. Without create_main_cluster Debian would make a database of its own. LLVM, 60 MB
# that only long queries use, is left out: Postgres goes on without it by itself. Debian also makes a key and a
# certificate, which would be the same on every server.
RUN mkdir -p /etc/postgresql-common \
 && echo "create_main_cluster = false" > /etc/postgresql-common/createcluster.conf \
 && printf 'path-exclude=%s\n' '/usr/lib/*/libLLVM*' '/usr/lib/llvm-*' '/usr/lib/*/libz3.so*' \
      '/usr/lib/postgresql/*/lib/bitcode/*' '/usr/lib/postgresql/*/lib/llvmjit*' > /etc/dpkg/dpkg.cfg.d/no-llvm \
 && apt-get update \
 && apt-get install -y --no-install-recommends postgresql-17 postgresql-17-pgvector redis-server \
 && rm -rf /var/lib/apt/lists/* /etc/ssl/private/ssl-cert-snakeoil.key /etc/ssl/certs/ssl-cert-snakeoil.pem

# Python tools and uv in a root-owned venv, first on PATH, from a hashed lock (SEC-13).
COPY machine/requirements.txt /opt/lunafold/requirements.txt
RUN python3 -m venv /opt/lunafold/venv \
 && /opt/lunafold/venv/bin/pip install --no-cache-dir --disable-pip-version-check --require-hashes --only-binary=:all: \
      -r /opt/lunafold/requirements.txt

# Every npm install uses a committed lockfile and npm ci, ignores npm user and global config, makes no request for
# npm's own version (as every npm on the machine, machine.md §1.2) and runs no install scripts (SEC-13). npm refuses
# /dev/null for both --userconfig and --globalconfig ("double-loading config"), so the global one is an empty
# root-owned file that root processes on the machine can use too.
RUN install -d -m 0755 /opt/lunafold && install -m 0444 /dev/null /opt/lunafold/empty.npmrc
ARG NPM_CI="npm ci --omit=dev --no-audit --no-fund --no-update-notifier --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc --ignore-scripts"

# No Anthropic software in the image (DECISIONS.md D-110): only the lockfiles from which the runner installs Claude
# Code 2.1.347 (the version paired with the adapter's SDK) and the ACP adapter onto /data at the machine's first
# start, with the same npm ci (machine.md §1.7). An agent that the owner adds comes the same way: Gemini CLI by its
# lockfile, every other one by a pin that the runner has.
COPY machine/claude-code/package.json machine/claude-code/package-lock.json /opt/lunafold/claude-code/
COPY machine/acp/package.json machine/acp/package-lock.json /opt/lunafold/acp/
COPY machine/gemini/package.json machine/gemini/package-lock.json /opt/lunafold/gemini/
RUN chmod -R u=rwX,go=rX /opt/lunafold/claude-code /opt/lunafold/acp /opt/lunafold/gemini

# docx and pptxgenjs for the document skills; /usr/local/lib/node is one of Node's global folders, so require()
# finds them from any directory without NODE_PATH (which the agent environment allowlist drops).
COPY machine/npm-globals/package.json machine/npm-globals/package-lock.json /opt/lunafold/npm-globals/
RUN $NPM_CI --prefix /opt/lunafold/npm-globals \
 && ln -s /opt/lunafold/npm-globals/node_modules /usr/local/lib/node \
 && rm -rf /root/.npm

# Explicit modes: COPY --chmod would also give the new /etc/claude-code directory 0644, which luna cannot traverse.
COPY machine/managed-settings.json /etc/claude-code/managed-settings.json
# What Claude should know of a server; it reads this file in every session (environment.md §10.6).
COPY machine/claude-note.md /etc/claude-code/CLAUDE.md
RUN chmod 0755 /etc/claude-code && chmod 0644 /etc/claude-code/managed-settings.json /etc/claude-code/CLAUDE.md

# git's ignore list for the whole machine: a project's environment files stay out of a commit (values.md §6.8).
COPY machine/gitconfig /etc/gitconfig
COPY machine/gitignore /etc/lunafold/gitignore
RUN chmod 0755 /etc/lunafold && chmod 0644 /etc/gitconfig /etc/lunafold/gitignore

# Users and paths (machine.md §1.2): the runner runs as root, agents as luna (1000:1000). The node image's own
# uid-1000 user is removed. /data is root-owned with root-only state and logs; on Fly it is a volume, so the runner
# re-creates this layout at start. /work and /Users are root's: the runner makes the space roots (and a mirror HOME)
# in them for luna, so an agent cannot rename a space root and put a symlink in its place (sec-device F1).
RUN userdel --remove node \
 && groupadd --gid 1000 luna \
 && useradd --uid 1000 --gid 1000 --create-home --home-dir /home/luna --shell /bin/bash luna \
 && install -d -m 0755 /data /data/claude /data/acp /private /work /Users \
 && install -d -m 0700 /data/state /data/logs /data/cache \
 && install -d -m 1777 /private/tmp \
 && install -d -o luna -g luna -m 0755 /data/npm-global /data/tools \
 && install -d -o luna -g luna -m 0700 /data/services

# PATH holds only root-owned directories: the runner runs as root (it adds /data/npm-global/bin for agents only).
ENV PATH=/opt/lunafold/venv/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    LANG=C.UTF-8 \
    DISABLE_UPDATES=1 \
    DISABLE_AUTOUPDATER=1

WORKDIR /home/luna

ARG LUNAFOLD_VERSION=0.0.0-dev
ARG LUNAFOLD_REVISION=unknown
LABEL org.opencontainers.image.source="https://github.com/hazemdawahi/lunafold" \
      org.opencontainers.image.title="lunafold-machine" \
      org.opencontainers.image.description="Lunafold cloud machine: lunafold runner and document tools; it installs Claude Code and the ACP adapter from npm at its first start" \
      org.opencontainers.image.version="${LUNAFOLD_VERSION}" \
      org.opencontainers.image.revision="${LUNAFOLD_REVISION}" \
      dev.lunafold.claude-code-version="2.1.347" \
      dev.lunafold.acp-adapter-version="0.118.1" \
      dev.lunafold.npm-globals="docx@9.17.0 pptxgenjs@4.0.1" \
      dev.lunafold.python-packages="openpyxl==3.1.5 pandas==3.1.2 markitdown==0.1.10 pypdf==7.4.0 pdfplumber==0.11.11 reportlab==5.1.3 pypdfium2==5.15.2 python-pptx==1.0.2 pillow==13.0.0 defusedxml==0.7.1 lxml==6.2.1 xlsxwriter==3.3.6 python-docx==1.2.0"

# Health (machine.md §1.8): interval = runnerHealthIntervalMs, start period = machineStartTimeoutMs.
HEALTHCHECK --interval=10s --start-period=90s CMD ["lunafold", "runner", "health"]

# tini: -s because Fly's init is PID 1 there, -g so a stop signal reaches the runner's process group (machine.md §1.5).
ENTRYPOINT ["/usr/bin/tini", "-s", "-g", "--", "lunafold", "runner"]

# What install.sh runs as root on the server itself (machine.md §6.9). The folder first: --chmod counts for a new one too.
RUN install -d -m 0755 /opt/lunafold/host
COPY --chmod=0644 deploy/host/ deploy/gpu.sh deploy/gpu-check.py /opt/lunafold/host/

# Under this name it is the keeper of a job (jobs.md §3).
RUN ln -s lunafold /usr/local/bin/lunafold-sh

ARG TARGETARCH
COPY --from=lunafold --chmod=0755 /out/linux-${TARGETARCH}/lunafold /usr/local/bin/lunafold
