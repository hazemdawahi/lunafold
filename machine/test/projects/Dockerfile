# The server image as far as a project's environment needs it, with what the image gets later, each in a layer of its own
# so that run.sh --sizes can say what it adds. The base, the PATH, the user and the folders are those of machine/Dockerfile.
FROM node:24-trixie-slim@sha256:dba4ec110a0d6a2f5c030319586a231e634325e344b80577e25f9cbf303aa6f7

SHELL ["/bin/bash", "-o", "pipefail", "-c"]
ARG DEBIAN_FRONTEND=noninteractive

# In the image already; the last three come with its other packages there.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      git ripgrep jq curl ca-certificates openssh-client zip unzip procps less tini python3 python3-venv \
      libicu76 libxslt1.1 openssl \
 && rm -rf /var/lib/apt/lists/* \
 && python3 -m venv /opt/lunafold/venv \
 && install -m 0444 /dev/null /opt/lunafold/empty.npmrc

# New: uv.
COPY requirements.txt /opt/lunafold/requirements.txt
RUN /opt/lunafold/venv/bin/pip install --no-cache-dir --disable-pip-version-check --require-hashes --only-binary=:all: \
      -r /opt/lunafold/requirements.txt

# New: a compiler, for the packages that have no ready build, with the headers of Postgres' client, which psycopg2 needs.
# Without lto-dump, a tool for work on gcc itself, and without the libraries of -fsanitize, which only tests of a C
# program use.
RUN printf 'path-exclude=%s\n' '/usr/bin/*lto-dump*' '/usr/lib/gcc/*/lib*san.*' '/usr/lib/*/lib*san.so*' \
      > /etc/dpkg/dpkg.cfg.d/small-gcc \
 && apt-get update \
 && apt-get install -y --no-install-recommends build-essential pkg-config libpq-dev \
 && rm -rf /var/lib/apt/lists/*

# New: Postgres with pgvector. Without the first line Debian makes a database and starts it at every boot. The second one
# leaves out LLVM, 60 MB of the image that only long queries use: Postgres goes on without it by itself.
RUN mkdir -p /etc/postgresql-common \
 && echo "create_main_cluster = false" > /etc/postgresql-common/createcluster.conf \
 && printf 'path-exclude=%s\n' '/usr/lib/*/libLLVM*' '/usr/lib/llvm-*' '/usr/lib/*/libz3.so*' \
      '/usr/lib/postgresql/*/lib/bitcode/*' '/usr/lib/postgresql/*/lib/llvmjit*' > /etc/dpkg/dpkg.cfg.d/no-llvm \
 && apt-get update \
 && apt-get install -y --no-install-recommends postgresql-17 postgresql-17-pgvector \
 && rm -rf /var/lib/apt/lists/*

# New: Redis.
RUN apt-get update \
 && apt-get install -y --no-install-recommends redis-server \
 && rm -rf /var/lib/apt/lists/*

RUN userdel --remove node \
 && groupadd --gid 1000 luna \
 && useradd --uid 1000 --gid 1000 --create-home --home-dir /home/luna --shell /bin/bash luna \
 && install -d -m 0755 /data /Users \
 && install -d -m 0700 /data/state /data/logs \
 && install -d -o luna -g luna -m 0755 /data/npm-global

ENV PATH=/opt/lunafold/venv/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    LANG=C.UTF-8

ENTRYPOINT ["/usr/bin/tini", "-s", "-g", "--"]
CMD ["sleep", "infinity"]
