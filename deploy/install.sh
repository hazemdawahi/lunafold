#!/bin/sh
# Lunafold on your own Linux machine (contracts/machine.md §6): writes compose.yaml and machine.env (mode 0600) into a
# directory and starts the lunafold-machine container with Docker. Run it again to change the image or a secret.
#
# On the host, the printed one-liner holds only the router URL and the enrollment code; the agent credential is typed
# at a prompt that does not echo:
#   curl -fsSL <url of this file> | sh -s -- --router-url https://<router> --enroll-code lfe_... --image <image>
#
# Over SSH, secrets travel on stdin, never on a command line. sh (dash) reads a script given on stdin ahead of the
# line it runs, so the secrets must be part of the script text: a here-document after the script.
#   { echo LUNAFOLD_INSTALL_DEFER=1; cat deploy/install.sh
#     echo "lunafold_install --image <image> --env-stdin <<'LUNAFOLD_ENV'"; cat secrets.env; echo LUNAFOLD_ENV
#   } | ssh user@host 'sh -s'
#
# <image> is ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest> (the release's release-digests.json).

set -eu
umask 077
LC_ALL=C
export LC_ALL

# shellcheck disable=SC2016 # $HOME is meant literally in the help text
LUNAFOLD_INSTALL_USAGE='usage: install.sh [options]
  --router-url URL     https://<router host>                       (LUNAFOLD_ROUTER_URL)
  --enroll-code CODE   one-time enrollment code lfe_...            (LUNAFOLD_ENROLL_CODE)
  --image REF          <repository>:<version>@sha256:<digest>
  --env-stdin          read KEY=VALUE lines from stdin: LUNAFOLD_ROUTER_URL, LUNAFOLD_ENROLL_CODE or
                       LUNAFOLD_MACHINE_TOKEN, CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY,
                       LUNAFOLD_AGENT_CREDENTIAL_SET_AT, LUNAFOLD_PATH_MODE, LUNAFOLD_LOG_LEVEL
  --dir DIR            where compose.yaml and machine.env go (default $HOME/.lunafold)
  --name NAME          container and compose project name (default lunafold-machine)
  --volume NAME        Docker volume mounted at /data (default lunafold-data)
  --no-pull            use the image already on this host instead of pulling it
  --no-compose         start the container with docker run instead of docker compose
  --dry-run            write the files and print the docker commands instead of running them
  -h, --help           show this text
Settings given replace those of an earlier install in DIR; settings not given are kept. With no agent credential on
stdin or in DIR, install.sh asks for it on the terminal.'

lf_die() {
  printf 'install.sh: %s\n' "$1" >&2
  exit 1
}

# One line of characters that need no quoting in an env file or a compose file.
lf_safe() {
  case $1 in
    '' | *[!A-Za-z0-9._~:/@+=,%-]*) return 1 ;;
  esac
}

lf_check_router() {
  host=${1#https://}
  host=${host%/}
  case $1 in https://*) ;; *) lf_die "the router URL must be https://<host>" ;; esac
  hostname=${host%%:*}
  port=${host#"$hostname"}
  case $hostname in '' | *[!A-Za-z0-9.-]* | [.-]*) lf_die "the router URL must be https://<host>" ;; esac
  case $port in '' | :[0-9] | :[0-9][0-9] | :[0-9][0-9][0-9] | :[0-9][0-9][0-9][0-9] | :[0-9][0-9][0-9][0-9][0-9]) ;;
    *) lf_die "the router URL must be https://<host>" ;;
  esac
  if [ -n "$port" ] && { [ "${port#:}" -gt 65535 ] || [ "${port#:}" -lt 1 ]; }; then lf_die "the router URL must be https://<host>"; fi
}

# NAME VALUE PREFIX: auth.md §1 tokens are the prefix and 43 base64url characters.
lf_check_token() {
  rest=${2#"$3"}
  case $2 in "$3"*) ;; *) lf_die "$1 must start with $3" ;; esac
  case $rest in '' | *[!A-Za-z0-9_-]*) lf_die "$1 is not a valid $3 value" ;; esac
  [ "${#rest}" -eq 43 ] || lf_die "$1 is not a valid $3 value"
}

lf_check_credential() {
  case $2 in '' | *[!A-Za-z0-9_-]*) lf_die "$1 has characters a Claude credential does not have" ;; esac
  [ "${#2}" -ge 20 ] || lf_die "$1 is too short for a Claude credential"
}

# (No `local` in POSIX sh: helper variables carry an img_ prefix so they cannot clobber the settings.)
lf_check_image() {
  img_ref=${1%@sha256:*}
  img_digest=${1##*@sha256:}
  [ "$img_ref" != "$1" ] || lf_die "the image must be pinned by digest: <repository>:<version>@sha256:<digest>"
  case $img_digest in *[!0-9a-f]*) lf_die "the image digest must be 64 lowercase hex digits" ;; esac
  [ "${#img_digest}" -eq 64 ] || lf_die "the image digest must be 64 lowercase hex digits"
  img_tag=${img_ref##*:}
  case $img_ref in '' | *[!A-Za-z0-9._/:-]*) lf_die "invalid image reference" ;; esac
  case $img_tag in "$img_ref" | '' | */*) lf_die "the image needs a version tag: <repository>:<version>@sha256:<digest>" ;; esac
}

lf_check_name() {
  case $2 in '' | [!A-Za-z0-9]* | *[!A-Za-z0-9_.-]*) lf_die "invalid $1: letters, digits, '.', '_' and '-' only" ;; esac
}

# The container name is also the compose project name, which compose would silently lowercase and strip of dots.
lf_check_project() {
  case $1 in '' | [!a-z0-9]* | *[!a-z0-9_-]*) lf_die "invalid --name: lowercase letters, digits, '_' and '-' only" ;; esac
}

# Sets a setting from a KEY=VALUE line; fails for keys install.sh does not accept.
lf_set() {
  case $1 in
    LUNAFOLD_ROUTER_URL) router_url=$2 ;;
    LUNAFOLD_ENROLL_CODE) enroll_code=$2 ;;
    LUNAFOLD_MACHINE_TOKEN) machine_token=$2 ;;
    CLAUDE_CODE_OAUTH_TOKEN) oauth_token=$2 ;;
    ANTHROPIC_API_KEY) api_key=$2 ;;
    LUNAFOLD_AGENT_CREDENTIAL_SET_AT) credential_set_at=$2 ;;
    LUNAFOLD_PATH_MODE) path_mode=$2 ;;
    LUNAFOLD_LOG_LEVEL) log_level=$2 ;;
    *) return 1 ;;
  esac
}

lf_read_stdin() {
  while IFS= read -r line || [ -n "$line" ]; do
    case $line in '' | '#'*) continue ;; esac
    key=${line%%=*}
    [ "$key" != "$line" ] || lf_die "stdin: expected KEY=VALUE lines"
    lf_set "$key" "${line#*=}" || lf_die "stdin: $key is not a setting install.sh accepts"
  done
}

# Keeps what an earlier install in the directory set and this run does not replace.
lf_keep_previous() {
  [ -f "$1" ] || return 0
  old_router='' old_enroll='' old_token='' old_oauth='' old_api_key='' old_set_at='' old_path_mode='' old_log_level=''
  while IFS= read -r line || [ -n "$line" ]; do
    value=${line#*=}
    case ${line%%=*} in
      LUNAFOLD_ROUTER_URL) old_router=$value ;;
      LUNAFOLD_ENROLL_CODE) old_enroll=$value ;;
      LUNAFOLD_MACHINE_TOKEN) old_token=$value ;;
      CLAUDE_CODE_OAUTH_TOKEN) old_oauth=$value ;;
      ANTHROPIC_API_KEY) old_api_key=$value ;;
      LUNAFOLD_AGENT_CREDENTIAL_SET_AT) old_set_at=$value ;;
      LUNAFOLD_PATH_MODE) old_path_mode=$value ;;
      LUNAFOLD_LOG_LEVEL) old_log_level=$value ;;
    esac
  done < "$1"
  [ -n "$router_url" ] || router_url=$old_router
  if [ -z "$enroll_code$machine_token" ]; then
    enroll_code=$old_enroll
    machine_token=$old_token
  fi
  if [ -z "$oauth_token$api_key" ]; then
    oauth_token=$old_oauth
    api_key=$old_api_key
    [ -n "$credential_set_at" ] || credential_set_at=$old_set_at
  fi
  [ -n "$path_mode" ] || path_mode=$old_path_mode
  [ -n "$log_level" ] || log_level=$old_log_level
}

# Keeps the container and volume names of an earlier install, read back from the compose.yaml it wrote, so an update
# with only --image replaces that container and keeps its data. Both are checked again like given values.
lf_keep_previous_names() {
  [ -f "$1" ] || return 0
  old_name='' old_volume=''
  while IFS= read -r line || [ -n "$line" ]; do
    case $line in
      'name: '*) old_name=${line#name: } ;;
      '      - '*':/data') old_volume=${line#      - } && old_volume=${old_volume%:/data} ;;
    esac
  done < "$1"
  [ -n "$name" ] || name=$old_name
  [ -n "$volume" ] || volume=$old_volume
}

# Asks for the agent credential on the terminal. The echo is off before the question shows: nothing typed is printed.
lf_prompt_credential() {
  if ! (true < /dev/tty) 2> /dev/null; then
    lf_die "no agent credential: give CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY on stdin (--env-stdin), or run where a terminal can ask"
  fi
  trap 'stty echo < /dev/tty 2> /dev/null || true' EXIT INT TERM
  stty -echo < /dev/tty 2> /dev/null || true
  printf 'Claude Code OAuth token (from claude setup-token) or Anthropic API key: ' > /dev/tty
  credential=''
  IFS= read -r credential < /dev/tty || true
  stty echo < /dev/tty 2> /dev/null || true
  trap - EXIT INT TERM
  printf '\n' > /dev/tty
  case $credential in
    sk-ant-api*) api_key=$credential ;;
    *) oauth_token=$credential ;;
  esac
}

lf_env_file() {
  printf 'LUNAFOLD_ROUTER_URL=%s\n' "$router_url"
  if [ -n "$machine_token" ]; then
    printf 'LUNAFOLD_MACHINE_TOKEN=%s\n' "$machine_token"
  else
    printf 'LUNAFOLD_ENROLL_CODE=%s\n' "$enroll_code"
  fi
  if [ -n "$api_key" ]; then
    printf 'ANTHROPIC_API_KEY=%s\n' "$api_key"
  else
    printf 'CLAUDE_CODE_OAUTH_TOKEN=%s\n' "$oauth_token"
  fi
  printf 'LUNAFOLD_AGENT_CREDENTIAL_SET_AT=%s\n' "$credential_set_at"
  printf 'LUNAFOLD_PROVIDER=own\n'
  printf 'LUNAFOLD_IDLE_EXIT=0\n'
  if [ -n "$path_mode" ]; then printf 'LUNAFOLD_PATH_MODE=%s\n' "$path_mode"; fi
  if [ -n "$log_level" ]; then printf 'LUNAFOLD_LOG_LEVEL=%s\n' "$log_level"; fi
}

# deploy/compose.yaml with the image, container and volume filled in.
lf_compose_file() {
  cat << EOF
# Lunafold on your own Linux machine (contracts/machine.md §6), written by install.sh next to machine.env.
# Anyone in this host's docker group can read the container's environment (docker inspect): treat the host so (SEC-8).
name: $name
services:
  lunafold-machine:
    image: $image
    container_name: $name
    restart: unless-stopped
    env_file: ./machine.env
    volumes:
      - $volume:/data
    stop_grace_period: 30s
    logging:
      driver: json-file
      options:
        max-size: 10m
        max-file: "5"
volumes:
  $volume:
    name: $volume
EOF
}

# Writes a file atomically with mode 0600 from the output of a function.
lf_write() {
  tmp="$1.tmp.$$"
  if ! "$2" > "$tmp"; then
    rm -f "$tmp"
    lf_die "cannot write $1"
  fi
  chmod 600 "$tmp"
  mv -f "$tmp" "$1"
}

lf_run() {
  if [ "$dry_run" = 1 ]; then
    printf '+'
    printf ' %s' "$@"
    printf '\n'
  elif [ "$1" = docker ]; then
    shift
    lf_docker "$@"
  else
    "$@"
  fi
}

# Runs docker the way lf_find_docker found: as this user, or through sudo (n: sudo -n, with no terminal to ask on;
# tty: sudo, which may ask for the password on the terminal).
lf_docker() {
  case $docker_sudo in
    n) sudo -n docker "$@" ;;
    tty) sudo docker "$@" ;;
    *) docker "$@" ;;
  esac
}

# Finds how this user may run docker (contracts/machine.md §6): as itself when the daemon answers, else through sudo
# when the user may use sudo, which is how the big clouds' images hand a server over. It never adds the user to the
# docker group: that group is root on this host. It says which way it goes, and what to do when neither works.
lf_find_docker() {
  command -v docker > /dev/null 2>&1 || lf_die "Docker is not installed (https://docs.docker.com/engine/install/)"
  docker_sudo=''
  why=$(docker info 2>&1 > /dev/null) && return 0
  case $why in
    *'permission denied'*) ;;
    *) lf_die "cannot reach the Docker daemon: start it (for example: sudo systemctl start docker), then run the install again" ;;
  esac
  me=$(id -un 2> /dev/null) || me='this user'
  command -v sudo > /dev/null 2>&1 ||
    lf_die "$me may not use Docker, and this server has no sudo: run the install as root, or as a user who may use Docker"
  if sudo -n docker info > /dev/null 2>&1; then
    docker_sudo=n
  elif (true < /dev/tty) 2> /dev/null; then
    printf 'install.sh: %s may not use Docker directly; sudo asks for your password to run it\n' "$me" >&2
    if sudo docker info > /dev/null; then docker_sudo=tty; fi
    [ -n "$docker_sudo" ] || lf_die "$me may not use Docker, and sudo did not run it: run the install as root, or as a user who may use sudo"
  else
    lf_die "$me may not use Docker, and sudo needs a password for it, which it cannot ask for without a terminal: run the install as root, or at a terminal on this server, where sudo can ask"
  fi
  printf 'install.sh: %s may not use Docker directly, so install.sh runs docker with sudo; it does not add %s to the docker group, which would make %s root on this host\n' \
    "$me" "$me" "$me" >&2
}

# Stops and removes an existing container of this name that the next step would clash with: any, before docker run;
# one compose does not manage (an earlier docker run install), before compose up. docker stop gives the runner its
# grace period to release its leases (machine.md §1.5); docker rm -f would kill it.
lf_remove_existing() {
  project=$(lf_docker container inspect --format '{{index .Config.Labels "com.docker.compose.project"}}' "$name" 2> /dev/null) || return 0
  if [ "$compose" = 1 ] && [ "$project" = "$name" ]; then return 0; fi
  if [ "$dry_run" = 1 ]; then
    lf_run docker stop -t 30 "$name"
    lf_run docker rm "$name"
  else
    lf_docker stop -t 30 "$name" > /dev/null
    lf_docker rm "$name" > /dev/null
  fi
}

lunafold_install() {
  router_url='' enroll_code='' machine_token='' oauth_token='' api_key='' credential_set_at='' path_mode='' log_level=''
  image='' dir='' name='' volume='' env_stdin=0 pull=1 compose=1 dry_run=0 docker_sudo=''
  while [ "$#" -gt 0 ]; do
    case $1 in
      --router-url | --enroll-code | --image | --dir | --name | --volume)
        [ "$#" -ge 2 ] || lf_die "$1 needs a value"
        case $1 in
          --router-url) router_url=$2 ;;
          --enroll-code) enroll_code=$2 ;;
          --image) image=$2 ;;
          --dir) dir=$2 ;;
          --name) name=$2 && lf_check_project "$name" ;;
          --volume) volume=$2 && lf_check_name --volume "$volume" ;;
        esac
        shift 2
        ;;
      --env-stdin) env_stdin=1 && shift ;;
      --no-pull) pull=0 && shift ;;
      --no-compose) compose=0 && shift ;;
      --dry-run) dry_run=1 && shift ;;
      -h | --help)
        printf '%s\n' "$LUNAFOLD_INSTALL_USAGE"
        return 0
        ;;
      *) lf_die "unknown option $1 (see --help)" ;;
    esac
  done
  if [ "$env_stdin" = 1 ]; then lf_read_stdin; fi

  if [ -z "$dir" ]; then
    [ -n "${HOME:-}" ] || lf_die "HOME is not set: pass --dir"
    dir=$HOME/.lunafold
  fi
  lf_keep_previous "$dir/machine.env"
  lf_keep_previous_names "$dir/compose.yaml"
  [ -n "$name" ] || name=lunafold-machine
  [ -n "$volume" ] || volume=lunafold-data

  [ -n "$image" ] || lf_die "--image is required: <repository>:<version>@sha256:<digest>"
  lf_check_image "$image"
  [ -n "$router_url" ] || lf_die "the router URL is required (--router-url or LUNAFOLD_ROUTER_URL)"
  lf_safe "$router_url" || lf_die "the router URL must be https://<host>"
  lf_check_router "$router_url"
  if [ -n "$enroll_code" ] && [ -n "$machine_token" ]; then lf_die "give an enrollment code or a machine token, not both"; fi
  if [ -n "$machine_token" ]; then
    lf_check_token LUNAFOLD_MACHINE_TOKEN "$machine_token" lfd_
  elif [ -n "$enroll_code" ]; then
    lf_check_token LUNAFOLD_ENROLL_CODE "$enroll_code" lfe_
  else
    lf_die "an enrollment code is required (--enroll-code or LUNAFOLD_ENROLL_CODE)"
  fi
  case $path_mode in '' | mirror | rewrite) ;; *) lf_die "LUNAFOLD_PATH_MODE must be mirror or rewrite" ;; esac
  case $log_level in '' | debug | info | warn | error) ;; *) lf_die "LUNAFOLD_LOG_LEVEL must be debug, info, warn or error" ;; esac
  lf_check_project "$name"
  lf_check_name --volume "$volume"

  # Docker before the credential: on a host that cannot run the container, nobody is asked to type a secret first.
  if [ "$dry_run" = 0 ]; then
    lf_find_docker
    if [ "$compose" = 1 ] && ! lf_docker compose version > /dev/null 2>&1; then
      echo "install.sh: docker compose is not available, so the container starts with docker run" >&2
      compose=0
    fi
  fi

  if [ -z "$oauth_token$api_key" ]; then lf_prompt_credential; fi
  if [ -n "$oauth_token" ] && [ -n "$api_key" ]; then lf_die "give exactly one agent credential: CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY"; fi
  if [ -n "$api_key" ]; then lf_check_credential ANTHROPIC_API_KEY "$api_key"; else lf_check_credential CLAUDE_CODE_OAUTH_TOKEN "$oauth_token"; fi
  [ -n "$credential_set_at" ] || credential_set_at=$(($(date +%s) * 1000))
  case $credential_set_at in *[!0-9]*) lf_die "LUNAFOLD_AGENT_CREDENTIAL_SET_AT must be epoch milliseconds" ;; esac

  mkdir -p "$dir"
  chmod 700 "$dir"
  lf_write "$dir/machine.env" lf_env_file
  lf_write "$dir/compose.yaml" lf_compose_file

  if [ "$pull" = 1 ]; then lf_run docker pull "$image"; fi
  lf_remove_existing
  if [ "$compose" = 1 ]; then
    lf_run docker compose --project-directory "$dir" -f "$dir/compose.yaml" up -d
  else
    lf_run docker run -d --name "$name" --restart unless-stopped --env-file "$dir/machine.env" -v "$volume:/data" \
      --stop-timeout 30 --log-driver json-file --log-opt max-size=10m --log-opt max-file=5 "$image"
  fi
  if [ "$dry_run" = 0 ]; then
    logs="docker logs -f $name"
    if [ -n "$docker_sudo" ]; then logs="sudo $logs"; fi
    printf 'Lunafold machine %s is starting; it appears in Lunafold once it has enrolled. Logs: %s\n' "$name" "$logs"
    printf 'Note: anyone in the docker group on this host can read its credentials (docker inspect).\n'
  fi
}

if [ "${LUNAFOLD_INSTALL_DEFER:-}" != 1 ]; then
  lunafold_install "$@"
fi
