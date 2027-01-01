#!/bin/sh
# Lunafold on your own Linux machine (contracts/machine.md §6): writes compose.yaml and machine.env (mode 0600) into a
# directory and starts the lunafold-machine container with Docker. Run it again to change the image or a setting.
#
# On the host, the printed one-liner holds only the router URL and the enrollment code. It asks nothing. Only with
# LUNAFOLD_SESSIONS=on and LUNAFOLD_TEST_HOOKS=1 in its environment, which tests set, it asks how Claude signs in: Enter
# for the owner's Claude plan, whose sign-in opens at the end, or an API key, which is not echoed:
#   curl -fsSL <url of this file> | sh -s -- --router-url https://<router> --enroll-code lfe_... --image <image>
#
# Over SSH, secrets travel on stdin, never on a command line: ssh user@host 'sh -s' reads LUNAFOLD_INSTALL_DEFER=1, this
# file, and then one line:
#   printf '%s\n' 'KEY=VALUE' 'KEY=VALUE' | lunafold_install --image <image> --env-stdin
# The secrets are in the script text because sh (dash) reads a script given on stdin ahead of the line it runs. They go
# through printf, a builtin of the shell, because a here-document can become a file in /tmp.
#
# <image> is ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest> (the release's release-digests.json).
#
# With --install-docker or --report this is an add (contracts/machine.md §6.1): it looks at the server first, installs
# Docker where it is missing, and works on when the connection is lost. --check only looks.

set -eu
umask 077
LC_ALL=C
export LC_ALL

# The numbers of contracts/config.md §9 that this file needs, once each. A test compares them.
deviceNameMaxChars=32
enrollmentCodeTtlMs=3600000
enrollAskIntervalMs=3000
serverDiskMinMb=8192
serverDiskLowMb=15360
serverMemoryLowMb=3072
serverCheckTimeoutS=10
serverClockOffMaxS=300
serverTextMaxChars=160
dockerStartWaitS=60
dockerAgainS=2
aptWaitS=900
aptAgainS=5
installFollowS=1
installLockTries=10
sudoAgainS=60
setupOwnMachineOnlineMs=120000
serverJoinWaitS=30

newline='
'
cr=$(printf '\r')
own_docker=unix:///var/run/docker.sock

# shellcheck disable=SC2016 # $HOME is meant literally in the help text
LUNAFOLD_INSTALL_USAGE='usage: install.sh [options]
  --router-url URL     https://<router host>                       (LUNAFOLD_ROUTER_URL)
  --enroll-code CODE   one-time enrollment code lfe_...            (LUNAFOLD_ENROLL_CODE)
  --image REF          <repository>:<version>@sha256:<digest>
  --env-stdin          read KEY=VALUE lines from stdin: LUNAFOLD_ROUTER_URL, LUNAFOLD_ENROLL_CODE or
                       LUNAFOLD_MACHINE_TOKEN, ANTHROPIC_API_KEY, LUNAFOLD_AGENT_CREDENTIAL_SET_AT,
                       LUNAFOLD_PATH_MODE, LUNAFOLD_LOG_LEVEL
  --dir DIR            where compose.yaml and machine.env go (default $HOME/.lunafold)
  --name NAME          container and compose project name (default lunafold-machine)
  --volume NAME        Docker volume mounted at /data (default lunafold-data); three more are named after it for what
                       the agents and your projects keep: lunafold-home at /home/luna, lunafold-users at /Users and
                       lunafold-work at /work
  --no-pull            use the image already on this host instead of pulling it
  --no-compose         start the container with docker run instead of docker compose
  --at-home            a computer of yours is in the same network as this server: it may start and stop the server
  --dry-run            write the files and print the docker commands instead of running them
  --check              look at this server, print what is here as key=value lines, and change nothing
  --install-docker     look first, install Docker or start it where that is needed, then install Lunafold
  --report             for a program that runs this: look first, tell each step as a line, ask nothing
  --sign-in AGENT      with --report: where sudo asked for its password, open the sign-in of AGENT at the end too
  -h, --help           show this text
Settings given replace those of an earlier install in DIR; settings not given are kept.'

LF_TOKEN_REFUSED='that is a token from claude setup-token, which Lunafold does not take any more: Anthropic does not let other programs collect or store one. Run this again at a terminal and press Enter to use your Claude plan, or give an Anthropic API key (sk-ant-api...)'

lf_die() {
  printf 'install.sh: %s\n' "$1" >&2
  exit 1
}

# Whether somebody can answer a question. stdin does not tell: it is often the script itself.
lf_terminal() {
  (true < /dev/tty) 2> /dev/null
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

# Says why $1 is no new API key, by the rule setup checks too (machine.md §1.4), and nothing for one that is.
lf_key_problem() {
  case $1 in
    sk-ant-oat*) printf 'that is a token from claude setup-token, and Anthropic does not let other programs collect or store one; an API key starts with sk-ant-api' ;;
    sk-ant-api*[!A-Za-z0-9_-]*) printf 'the API key has characters that no API key has' ;;
    sk-ant-api*) [ "${#1}" -ge 20 ] || printf 'the API key is too short' ;;
    *) printf 'that is not an Anthropic API key: one starts with sk-ant-api' ;;
  esac
}

# Takes a new API key, given on stdin or typed at the question. Its date comes from this server's clock, which also
# dates Claude's own sign-in here: the newer of the two counts.
lf_new_key() {
  case $1 in sk-ant-oat*) lf_die "$LF_TOKEN_REFUSED" ;; esac
  problem=$(lf_key_problem "$1")
  [ -z "$problem" ] || lf_die "$problem"
  api_key=$1
  # date knows whole seconds, and a sign-in the milliseconds: the end of this second, or the key would count as older than a sign-in in it.
  [ -n "$credential_set_at" ] || credential_set_at=$(($(date +%s) * 1000 + 999))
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
    CLAUDE_CODE_OAUTH_TOKEN) lf_die "$LF_TOKEN_REFUSED" ;;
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

# Keeps what an earlier install in the directory set and this run does not replace. A setup-token token is only ever
# kept: the server works with it until the owner has signed in to Claude there (D-355).
lf_keep_previous() {
  [ -f "$1" ] || return 0
  old_router='' old_enroll='' old_token='' old_oauth='' old_api_key='' old_set_at='' old_path_mode='' old_log_level='' host_name=''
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
      LUNAFOLD_HOST_NAME) host_name=$value ;;
    esac
  done < "$1"
  [ -n "$router_url" ] || router_url=$old_router
  if [ -z "$enroll_code$machine_token" ]; then
    enroll_code=$old_enroll
    machine_token=$old_token
  fi
  if [ -z "$api_key" ]; then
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

# Asks on the terminal how Claude signs in on this server. The echo is off before the question shows: nothing typed is
# printed. What is no API key gets the reason and the question again, as in setup. Ctrl-C ends the install here; it is
# no Enter.
lf_ask_sign_in() {
  trap 'stty echo < /dev/tty 2> /dev/null || true' EXIT
  trap 'exit 130' INT TERM
  stty -echo < /dev/tty 2> /dev/null || true
  while :; do
    printf '%s\n' 'Sign in to Claude on this server.' \
      "Press Enter to use your Claude plan: Claude's own sign-in opens at the end." > /dev/tty
    printf 'Or paste an Anthropic API key (it stays hidden): ' > /dev/tty
    typed=''
    IFS= read -r typed < /dev/tty || true
    printf '\n' > /dev/tty
    problem=$(lf_key_problem "$typed")
    if [ -z "$typed" ] || [ -z "$problem" ]; then break; fi
    printf '  %s\n' "$problem" > /dev/tty
  done
  stty echo < /dev/tty 2> /dev/null || true
  trap - EXIT INT TERM
  if [ -n "$typed" ]; then lf_new_key "$typed"; else sign_in=1; fi
}

# Opens the own sign-in of agent $1 in the container, on the terminal alone: what it shows goes into no log and no pipe.
# With --if-needed as $2 one that is signed in stays so, and 3 says that this server uses an API key. The install counts
# without the sign-in, so one that did not happen only names the command.
lf_sign_in() {
  if [ "$dry_run" = 1 ]; then
    lf_run docker exec -it "$name" lunafold agent login "$@"
    return 0
  fi
  ended=0
  lf_run docker exec -it "$name" lunafold agent login "$@" < /dev/tty > /dev/tty 2>&1 || ended=$?
  case $ended:${2:-} in 0:* | 3:--if-needed) return 0 ;; esac
  [ "$report" = 0 ] || return "$ended"
  command="${docker_sudo:+sudo }docker exec -it $name lunafold agent login $1"
  if [ "$add" = 1 ]; then
    left=1
    lf_show '!' 'That sign-in did not finish. This opens it again:'
    printf '%s\n' "$command"
  else
    printf 'Claude is not signed in on this server yet. To sign in, run: %s\n' "$command"
  fi
}

lf_env_file() {
  printf 'LUNAFOLD_ROUTER_URL=%s\n' "$router_url"
  if [ -n "$machine_token" ]; then
    printf 'LUNAFOLD_MACHINE_TOKEN=%s\n' "$machine_token"
  elif [ -n "$enroll_code" ]; then
    printf 'LUNAFOLD_ENROLL_CODE=%s\n' "$enroll_code"
  fi
  if [ -n "$oauth_token" ]; then printf 'CLAUDE_CODE_OAUTH_TOKEN=%s\n' "$oauth_token"; fi
  if [ -n "$api_key" ]; then printf 'ANTHROPIC_API_KEY=%s\n' "$api_key"; fi
  if [ -n "$credential_set_at" ]; then printf 'LUNAFOLD_AGENT_CREDENTIAL_SET_AT=%s\n' "$credential_set_at"; fi
  printf 'LUNAFOLD_PROVIDER=own\n'
  printf 'LUNAFOLD_IDLE_EXIT=0\n'
  if [ -n "$path_mode" ]; then printf 'LUNAFOLD_PATH_MODE=%s\n' "$path_mode"; fi
  if [ -n "$log_level" ]; then printf 'LUNAFOLD_LOG_LEVEL=%s\n' "$log_level"; fi
  if [ -n "$host_name" ]; then printf 'LUNAFOLD_HOST_NAME=%s\n' "$host_name"; fi
  if [ -n "$lf_env" ]; then printf '%s\n' "$lf_env"; fi
}

# deploy/compose.yaml with the image, container and volumes filled in.
lf_compose_file() {
  cat << EOF
# Lunafold on your own Linux machine (contracts/machine.md §6), written by install.sh next to machine.env.
# Anyone in this host's docker group can read the container's environment (docker inspect) and its volumes, which hold
# Claude's login. A program of this host's user with id 1000 may read what an agent holds too, because Claude runs with
# that id. Treat the host so (SEC-8).
name: $name
services:
  lunafold-machine:
    image: $image
    container_name: $name
    restart: unless-stopped
    env_file: ./machine.env
    volumes:
      - $volume:/data
      - ${volume%-data}-home:/home/luna
      - ${volume%-data}-users:/Users
      - ${volume%-data}-work:/work$lf_yaml_volumes
    stop_grace_period: 30s
    ulimits:
      core: 0$lf_yaml
    logging:
      driver: json-file
      options:
        max-size: 10m
        max-file: "5"
volumes:
  $volume:
    name: $volume
  ${volume%-data}-home:
    name: ${volume%-data}-home
  ${volume%-data}-users:
    name: ${volume%-data}-users
  ${volume%-data}-work:
    name: ${volume%-data}-work
EOF
}

# Writes a file atomically with mode 0600 from the output of a function.
lf_write() {
  tmp="$1.tmp.$$"
  if ! { "$2" > "$tmp" && chmod 600 "$tmp" && mv -f "$tmp" "$1"; }; then
    rm -f "$tmp"
    lf_die "cannot write $1"
  fi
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

# Runs docker the way it answers here: as this user, or through sudo (n: sudo -n, with no terminal to ask on; tty: sudo,
# which may ask for the password on the terminal). limit is set only while install.sh asks Docker something, and
# docker_host only where this user's docker would lead to another machine. apart is setsid in the process that works.
lf_docker() {
  # shellcheck disable=SC2086 # nothing, or a command with its words
  case $docker_sudo in
    n) $apart $limit sudo -n docker ${docker_host:+-H "$docker_host"} "$@" ;;
    tty) $limit sudo docker ${docker_host:+-H "$docker_host"} "$@" ;;
    *) $apart $limit docker ${docker_host:+-H "$docker_host"} "$@" ;;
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
  elif lf_terminal; then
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

# The look (contracts/machine.md §6.2): lf_look asks what is so on this server and changes nothing. Each fact_ is a key
# of that section, empty where nothing is known. LUNAFOLD_TEST_ROOT, for tests, takes the place of / for what it reads.
lf_look() {
  fact_arch='' fact_system='' fact_family='' fact_hostname='' fact_cpus='' fact_memory_mb='' fact_disk_free_mb=''
  fact_root='' fact_docker='' fact_hub='' fact_registry='' fact_clock_off_s='' fact_image='' fact_container=''
  fact_files='' fact_volumes='' fact_version='' fact_hub_there='' fact_who='' fact_device='' fact_busy='' fact_home_ip=''
  fact_home_gateway='' fact_at_home=''
  fact_os=$(uname -s | tr '[:upper:]' '[:lower:]')
  if [ "$fact_os" = linux ]; then
    # Folders that the PATH of a plain user or of an ssh command can lack.
    PATH=$PATH:$look_root/usr/sbin:$look_root/sbin:$look_root/snap/bin
    if timeout 1 true > /dev/null 2>&1; then ask_limit="timeout $serverCheckTimeoutS"; fi
    lf_see_system
    lf_see_root
    lf_see_docker
    lf_see_disk
    lf_see_lunafold
    lf_see_network
    lf_see_home
    if lf_at_work; then fact_busy=yes; else fact_busy=no; fi
  fi
  lf_decide_add
}

lf_print_facts() {
  printf '%s\n' check=1 "os=$(lf_clean "$fact_os")" "arch=$fact_arch" "system=$fact_system" "family=$fact_family" \
    "hostname=$fact_hostname" "cpus=$fact_cpus" "memory_mb=$fact_memory_mb" "disk_free_mb=$fact_disk_free_mb" \
    "root=$fact_root" "docker=$fact_docker" "hub=$fact_hub" "registry=$fact_registry" "clock_off_s=$fact_clock_off_s" \
    "image=$fact_image" "container=$fact_container" "files=$fact_files" "volumes=$fact_volumes" "version=$fact_version" \
    "hub_there=$fact_hub_there" "who=$fact_who" "device=$fact_device" "busy=$fact_busy" \
    "home_ip=$fact_home_ip" "home_gateway=$fact_home_gateway" "at_home=$fact_at_home" "notes=$fact_notes" \
    "outcome=$fact_outcome" end=1
}

# A text from elsewhere as a value: a few kinds of characters and a length, so that it cannot start a line, steer a
# terminal or carry a command.
lf_clean() {
  printf '%s' "$1" | tr -cd ' ._()/+:@A-Za-z0-9-' | lf_short
}

# A line that is too long loses its middle: an error names its cause at the end.
lf_short() {
  half=$(((serverTextMaxChars - 5) / 2))
  sed "s/^\(.\{$half\}\).\{6,\}\(.\{$half\}\)\$/\1 ... \2/"
}

lf_digits() {
  case $1 in '' | *[!0-9]*) ;; *) echo "$1" ;; esac
}

lf_see_system() {
  case $(uname -m) in
    x86_64 | amd64) fact_arch=amd64 ;;
    aarch64 | arm64) fact_arch=arm64 ;;
    *) fact_arch=other ;;
  esac
  if [ "$(getconf LONG_BIT 2> /dev/null)" = 32 ]; then fact_arch=other; fi

  os_id='' os_like='' os_name='' os_version=''
  for file in "$look_root/etc/os-release" "$look_root/usr/lib/os-release"; do
    [ -r "$file" ] || continue
    while IFS='=' read -r key value || [ -n "$key" ]; do
      value=${value#[\"\']}
      value=${value%[\"\']}
      case $key in
        ID) os_id=$value ;;
        ID_LIKE) os_like=$value ;;
        NAME) os_name=$value ;;
        VERSION_ID) os_version=$value ;;
      esac
    done < "$file"
    break
  done
  fact_system=$(lf_clean "${os_name% GNU/Linux}${os_version:+ $os_version}")
  fact_family=other
  if command -v apt-get > /dev/null 2>&1 && command -v dpkg > /dev/null 2>&1; then
    fact_family=apt
  else
    for key in $os_id $os_like; do
      case $key in
        fedora) fact_family=fedora ;;
        amzn) fact_family=amazon ;;
        rhel | centos | rocky | almalinux | ol) fact_family=redhat ;;
        suse | opensuse | sles) fact_family=suse ;;
        arch) fact_family=arch ;;
        alpine) fact_family=alpine ;;
        *) continue ;;
      esac
      break
    done
  fi

  value=$(uname -n)
  fact_hostname=$(printf '%s' "${value%%.*}" | tr -c 'A-Za-z0-9_-' '-' | cut -c "1-$deviceNameMaxChars")
  fact_cpus=$(lf_digits "$(nproc 2> /dev/null || getconf _NPROCESSORS_ONLN 2> /dev/null)")
  value=$(sed -n 's/^MemTotal: *\([0-9]*\) kB.*/\1/p' "$look_root/proc/meminfo" 2> /dev/null) || value=''
  if [ -n "$value" ]; then fact_memory_mb=$((value / 1024)); fi
}

lf_see_root() {
  fact_root=no
  if [ "$(id -u)" = 0 ]; then
    fact_root=yes
  elif command -v sudo > /dev/null 2>&1; then
    fact_root=password
    if $ask_limit sudo -n true > /dev/null 2>&1; then fact_root=sudo; fi
  fi
}

# Asks Docker something and keeps the answer in said. A question ends after serverCheckTimeoutS, and a Docker that left
# one open (GNU's timeout ends with 124, busybox's with 143) is asked nothing more.
lf_ask_docker() {
  said=''
  [ "$docker_open" = 0 ] || return 124
  said=$(limit=$ask_limit && lf_docker "$@" 2> /dev/null) && return 0
  asked=$?
  case $asked in 124 | 143) docker_open=1 ;; esac
  return "$asked"
}

# Whether this server's own Docker daemon answers. about is then what it says of itself: its folder, its system, its
# security, its storage. DOCKER_HOST or a context can lead this user's docker to another machine, and a question to a
# Docker that stands still would start it with all its containers where systemd holds its socket open.
lf_docker_answers() {
  about='' docker_host=''
  lf_ask_docker context inspect --format '{{.Endpoints.docker.Host}}' || said=${DOCKER_HOST:-$own_docker}
  case $said in
    unix://*) ;;
    *)
      docker_host=$own_docker said=$own_docker
      unset DOCKER_TLS DOCKER_TLS_VERIFY DOCKER_CERT_PATH
      ;;
  esac
  if [ "$said" = "$own_docker" ] && lf_docker_sleeps; then return 1; fi
  lf_ask_docker info --format '{{.DockerRootDir}}|{{.OperatingSystem}}|{{json .SecurityOptions}}|{{json .DriverStatus}}' || return 1
  case $said in /*) about=$said ;; *) return 1 ;; esac
}

lf_docker_sleeps() {
  [ -d "$look_root/run/systemd/system" ] && [ "$($ask_limit systemctl is-active docker.socket)" = active ] || return 1
  case $($ask_limit systemctl is-active docker.service) in active | activating | reloading) return 1 ;; esac
} 2> /dev/null

lf_dockerd_runs() {
  for file in "$look_root"/proc/[0-9]*/comm; do
    if read -r key < "$file" && [ "$key" = dockerd ]; then return 0; fi
  done 2> /dev/null
  return 1
}

# Whether nobody here can have CAP_SYS_ADMIN, bit 21 of the bounding set, without which Docker cannot run. A server that
# is itself a container often lacks it.
lf_without_admin() {
  value=$(sed -n 's/^CapBnd:[^0-9a-f]*//p' "$look_root/proc/self/status" 2> /dev/null) || value=''
  case $value in
    *[2367abef]?????) return 1 ;;
    *[014589cd]?????) return 0 ;;
    *) return 1 ;;
  esac
}

# How Docker answers here, and in docker_sudo how this run calls it from now on.
lf_see_docker() {
  docker_sudo='' docker_open=0 about='' fact_docker=missing
  if command -v docker > /dev/null 2>&1; then
    case "$(command -v docker) $(docker --version 2> /dev/null)" in
      /snap/*) fact_docker=snap ;;
      *[Pp]odman*) fact_docker=podman ;;
      *)
        # The command alone, as somebody has it for a Docker elsewhere, is no Docker.
        if command -v dockerd > /dev/null 2>&1 || lf_dockerd_runs; then fact_docker=stopped; fi
        if lf_docker_answers; then
          fact_docker=ok
        elif [ "$fact_root" = sudo ] || [ "$fact_root" = password ]; then
          docker_sudo=n
          if lf_docker_answers; then fact_docker=sudo; else docker_sudo=''; fi
        fi
        ;;
    esac
  fi
  case $fact_docker:$about in
    *name=rootless*) fact_docker=rootless ;;
    *'|Docker Desktop|'*) fact_docker=desktop ;;
    *:/var/snap/*) fact_docker=snap ;;
    missing: | stopped:)
      if lf_without_admin; then
        fact_docker=impossible
      elif [ "$fact_docker" = stopped ] && [ "$fact_root" != yes ] && [ "$fact_root" != sudo ] && lf_dockerd_runs; then
        fact_docker=refused
      fi
      ;;
  esac
}

# The space where Docker keeps its data, or will keep it. A new Docker has the images in the folder of containerd, which
# can be on another disk: the smaller one counts.
lf_see_disk() {
  file=${about%%|*}
  fact_disk_free_mb=$(lf_free_mb "${file:-/var/lib/docker}")
  case $about in
    '' | *io.containerd.snapshotter*)
      value=$(lf_free_mb /var/lib/containerd)
      if [ -n "$value" ] && [ "$value" -lt "${fact_disk_free_mb:-0}" ]; then fact_disk_free_mb=$value; fi
      ;;
  esac
}

# What is free in folder $1, or in the nearest one above it that is there. Nothing where nobody can tell.
lf_free_mb() {
  file=$1
  while :; do
    value=$(df -Pk "$file" 2> /dev/null | sed -n '2s/.* \([0-9][0-9]*\)  *[0-9]*%.*/\1/p')
    if [ -n "$value" ]; then echo $((value / 1024)); fi
    if [ -n "$value" ] || [ "$file" = / ]; then return 0; fi
    file=${file%/*}
    file=${file:-/}
  done
}

# The Lunafold that is here. Of machine.env and of the container's settings it takes the hub's address and nothing else.
lf_see_lunafold() {
  fact_image=unknown fact_container=unknown fact_volumes=unknown fact_version='' fact_hub_there='' fact_who=''
  fact_device='' there_image='' there_volumes=''
  lf_see_files
  case $fact_docker in ok | sudo) ;; *) return 0 ;; esac
  if lf_ask_docker image inspect --format '{{.Id}}' "$image"; then
    fact_image=yes
  elif [ "$docker_open" = 0 ]; then
    fact_image=no
  fi
  if lf_ask_docker container inspect --format \
    '{{.State.Status}}|{{.Config.Image}}|{{range .Config.Env}}{{if eq (printf "%.20s" .) "LUNAFOLD_ROUTER_URL="}}{{.}}{{end}}{{end}}' \
    "$name"; then
    fact_container=${said%%|*}
    said=${said#*|}
    there_image=${said%%|*}
    if [ -z "$fact_hub_there" ]; then lf_hub_there "${said#*LUNAFOLD_ROUTER_URL=}"; fi
    fact_version=$(lf_clean "$(lf_tag "$there_image")")
    if [ "$fact_container" != running ]; then
      fact_container=stopped
    else
      if [ "$there_image" != "$image" ] && ! lf_newer "$fact_version" "$(lf_tag "$image")"; then fact_container=older; fi
      lf_ask_runner || :
      fact_who=$who fact_device=$device
    fi
  elif [ "$docker_open" = 0 ]; then
    fact_container=none
  fi
  if lf_ask_docker volume ls -q; then
    fact_volumes=no
    for key in $said; do
      case " $volumes " in *" $key "*) fact_volumes=yes there_volumes="$there_volumes $key" ;; esac
    done
  fi
}

lf_see_files() {
  fact_files=no fact_hub_there=''
  [ -f "$dir/machine.env" ] || return 0
  fact_files=yes
  lf_hub_there "$(sed -n 's/^LUNAFOLD_ROUTER_URL=//p' "$dir/machine.env" 2> /dev/null)"
}

lf_hub_there() {
  value=${1#https://}
  fact_hub_there=$(lf_clean "${value%/}")
}

lf_tag() {
  value=${1%@*}
  echo "${value##*:}"
}

# A version such as 1.12.3 as one number, without what stands behind a "-". Fails for a tag of another form.
lf_version_number() {
  value=${1%%-*}
  major=${value%%.*} minor=${value#*.}
  patch=${minor#*.} minor=${minor%%.*}
  [ "$major.$minor.$patch" = "$value" ] || return 1
  for key in "$major" "$minor" "$patch"; do [ -n "$(lf_digits "$key")" ] || return 1; done
  echo $(((major * 100000 + minor) * 100000 + patch))
}

# Whether version $1 is newer than $2. One with a suffix, such as 2.0.0-rc.1, comes before the plain one, and of two with the
# same words in it the number at the end says it. Two with other words count as newer: then what is there stays (D-1768).
lf_newer() {
  newer=$(lf_version_number "$1") && older=$(lf_version_number "$2") || return 1
  if [ "$newer" -eq "$older" ]; then
    if [ "$1" = "$2" ] || [ "$2" = "${2%%-*}" ]; then return 1; fi
    if [ "$1" = "${1%%-*}" ]; then return 0; fi
    newer=${1##*[!0-9]} older=${2##*[!0-9]}
    if [ -z "$newer" ] || [ -z "$older" ] || [ "${1%"$newer"}" != "${2%"$older"}" ]; then return 0; fi
  fi
  [ "$newer" -gt "$older" ]
}

# What the runner says of its way into the hub (contracts/machine.md §6.5). Fails with 2 for an image from before.
lf_ask_runner() {
  who='' word='' device='' online=''
  lf_ask_docker exec "$name" lunafold runner who || return "$?"
  for key in $said; do
    case $key in
      state=connecting | state=waits | state=asks | state=connected | state=refused | state=expired) who=${key#state=} ;;
      word=*) word=$(lf_clean "${key#word=}") ;;
      device=*) device=$(lf_clean "${key#device=}") ;;
      online=yes | online=no) online=${key#online=} ;;
    esac
  done
}

lf_see_network() {
  lf_reach "$hub" /v1/health 200
  fact_hub=$reach
  # shellcheck disable=SC2086 # the words of the date
  if value=$(lf_epoch $web_date); then
    value=$(($(date +%s) - value))
    fact_clock_off_s=${value#-}
  fi
  lf_reach "$registry" /v2/ '*'
  fact_registry=$reach
}

# By these a computer sees whether it is in the same network: this server's address on the card of its default route, if it
# is a private one, and the gateway's card. at_home: an install here was told so already.
lf_see_home() {
  gateway='' card='' fact_at_home=no
  # shellcheck disable=SC2046 # the words of the route
  set -- $(ip -4 route show default 2> /dev/null | head -n 1)
  while [ "$#" -gt 1 ]; do
    case $1 in via) gateway=$2 ;; dev) card=$2 ;; esac
    shift
  done
  if [ -n "$gateway" ] && [ -n "$card" ]; then
    value=$(ip -4 -o addr show dev "$card" scope global 2> /dev/null | sed -n 's/.* inet \([0-9.]*\/[0-9]*\) .*/\1/p' | head -n 1)
    case $value in 10.* | 172.1[6-9].* | 172.2[0-9].* | 172.3[01].* | 192.168.*) fact_home_ip=$value ;; esac
    while read -r value _ _ mac _ key; do
      if [ "$value $key" = "$gateway $card" ] && [ "$mac" != 00:00:00:00:00:00 ]; then fact_home_gateway=$(lf_clean "$mac"); fi
    done 2> /dev/null < "$look_root/proc/net/arp" || :
  fi
  # Only root can enter that folder.
  if [ -d "$look_root/var/lib/lunafold" ]; then
    case $fact_root in
      yes | sudo)
        case "$(lf_as_root cat "$look_root/var/lib/lunafold/$name/options" 2> /dev/null) " in *' --at-home '*) fact_at_home=yes ;; esac
        ;;
    esac
  fi
}

# Whether host $1 answers $2 over https with a status like $3: yes; no, when it does not answer over plain http either;
# unknown, when only the secure connection fails or nothing here can ask. web_date is the date of the last answer.
lf_reach() {
  reach=unknown web_date=''
  if ! command -v curl > /dev/null 2>&1 && ! command -v wget > /dev/null 2>&1; then return 0; fi
  lf_ask_web "https://$1$2"
  # shellcheck disable=SC2254 # $3 is a pattern
  case $web_status in
    '')
      lf_ask_web "http://$1$2"
      if [ -z "$web_status" ]; then reach=no; fi
      ;;
    $3) reach=yes ;;
  esac
}

# Asks $1, with the file $2 as the body of a POST where one is given. web_status is empty where nothing answered.
lf_ask_web() {
  if command -v curl > /dev/null 2>&1; then
    said=$($ask_limit curl -s -m "$serverCheckTimeoutS" -o /dev/null -D - -w 'HTTP/ %{http_code}\n' \
      ${2:+-H Content-Type:application/json --data-binary "@$2"} "$1" 2> /dev/null) || :
  else
    said=$($ask_limit wget -S -O /dev/null -T "$serverCheckTimeoutS" -t 1 \
      ${2:+--header=Content-Type:application/json --post-file="$2"} "$1" 2>&1) || :
  fi
  web_status=''
  set -f
  # shellcheck disable=SC2086 # the words of the answer's head
  set -- $said
  set +f
  while [ "$#" -gt 1 ]; do
    case $1 in
      HTTP/*) case $2 in 000) web_status='' ;; [1-5][0-9][0-9]) web_status=$2 ;; esac ;;
      [Dd]ate:) web_date="${3:-} ${4:-} ${5:-} ${6:-}" ;;
    esac
    shift
  done
}

# The seconds since 1970 of a date such as 23 Dec 2026 18:48:15, in GMT.
lf_epoch() {
  case "$*" in
    [0-3][0-9]\ [A-Z][a-z][a-z]\ [12][0-9][0-9][0-9]\ [0-2][0-9]:[0-5][0-9]:[0-6][0-9]) ;;
    *) return 1 ;;
  esac
  # The year starts in March here, so that a leap day is its last.
  year=$3
  case $2 in
    Mar) month=0 ;; Apr) month=1 ;; May) month=2 ;; Jun) month=3 ;; Jul) month=4 ;; Aug) month=5 ;; Sep) month=6 ;;
    Oct) month=7 ;; Nov) month=8 ;; Dec) month=9 ;; Jan) month=10 year=$((year - 1)) ;; Feb) month=11 year=$((year - 1)) ;;
    *) return 1 ;;
  esac
  days=$((365 * year + year / 4 - year / 100 + year / 400 + (153 * month + 2) / 5 + ${1#0} - 719469))
  hours=${4%%:*} seconds=${4##*:} minutes=${4#*:}
  minutes=${minutes%:*}
  echo $((((days * 24 + ${hours#0}) * 60 + ${minutes#0}) * 60 + ${seconds#0}))
}

# Whether less than $1 MiB are free for a download that has yet to come.
lf_short_of_disk() {
  [ -n "$fact_disk_free_mb" ] && [ "$fact_disk_free_mb" -lt "$1" ] && [ "$fact_image" != yes ] && [ "$fact_container" != older ]
}

# The first outcome of contracts/machine.md §6.3 that applies, and the notes that do.
lf_decide() {
  fact_notes=''
  if [ "$fact_os" != linux ]; then
    fact_outcome=not_linux
    return 0
  fi
  if lf_short_of_disk "$serverDiskLowMb"; then fact_notes="$fact_notes low_disk"; fi
  if [ -n "$fact_memory_mb" ] && [ "$fact_memory_mb" -lt "$serverMemoryLowMb" ]; then fact_notes="$fact_notes low_memory"; fi
  case $fact_root:$fact_docker in password:missing | password:stopped) fact_notes="$fact_notes sudo_password" ;; esac
  case $fact_docker in
    ok | sudo | refused)
      # While power is awake its helper has Docker start with the server.
      if ! lf_awake power && [ -d "$look_root/run/systemd/system" ] &&
        [ "$($ask_limit systemctl is-enabled docker.service 2> /dev/null)" = disabled ]; then fact_notes="$fact_notes docker_at_boot"; fi
      ;;
  esac
  fact_notes=${fact_notes# }

  case $fact_root:$fact_docker in
    no:missing | no:stopped | no:refused | yes:refused | sudo:refused) fact_outcome=no_root ;;
    *:impossible | *:snap | *:rootless | *:podman | *:desktop) fact_outcome=docker_$fact_docker ;;
    *) fact_outcome='' ;;
  esac
  if [ "$fact_arch" = other ]; then
    fact_outcome=wrong_cpu
  elif [ "$fact_busy" = yes ]; then
    fact_outcome=busy
  elif [ -n "$fact_hub_there" ] && [ "$fact_hub_there" != "$hub" ]; then
    fact_outcome=other_hub
  elif [ "$fact_container:$fact_who" = running:connected ] && [ "$fact_hub" != no ]; then
    fact_outcome=connected
  elif [ -n "$fact_outcome" ]; then
    :
  elif [ "$fact_hub:$fact_registry" != yes:yes ] && [ "${fact_clock_off_s:-0}" -gt "$serverClockOffMaxS" ]; then
    fact_outcome=clock_wrong
  elif [ "$fact_hub" = no ]; then
    fact_outcome=no_hub
  elif [ "$fact_registry" = no ] && [ "$fact_image" != yes ]; then
    fact_outcome=no_registry
  elif lf_short_of_disk "$serverDiskMinMb"; then
    fact_outcome=disk_full
  else
    case $fact_docker:$fact_container:$fact_files:$fact_volumes in
      *:running:no:* | *:older:no:* | *:stopped:no:*) fact_outcome=other_user ;;
      *:none:no:yes) fact_outcome=leftover ;;
      # Nothing is installed or started on the server itself while that sleeps (contracts/launch.md).
      missing:*) if [ "$fact_family" = apt ] && lf_awake gpu_driver; then fact_outcome=docker_missing; else fact_outcome=docker_by_hand; fi ;;
      stopped:*) if lf_awake gpu_driver; then fact_outcome=docker_stopped; else fact_outcome=docker_by_hand; fi ;;
      refused:*) fact_outcome=docker_password ;;
      *:older:*) fact_outcome=older ;;
      *:stopped:*) fact_outcome=stopped ;;
      *:running:* | *:yes:*) fact_outcome=not_connected ;;
      *) fact_outcome=ready ;;
    esac
  fi
}

# The same for an add that brings another code or another key than the one that is here: only a new start hands it over.
# But another pasted line than the one that is here changes nothing when it is over, and a server that is connected stays so.
lf_decide_add() {
  lf_decide
  here=$fact_outcome
  if [ "$here" = connected ] && [ "$enroll_code $api_key" != "$old_enroll $old_api_key" ]; then fact_outcome=not_connected; fi
  # Only an install tells the pieces of the host that a computer of the owner's is in this network.
  if [ "$here $fact_at_home" = 'connected no' ]; then
    case "$lf_options " in *' --at-home '*) fact_outcome=not_connected ;; esac
  fi
  # And what the owner says of the graphics card, in an add from his computer.
  if [ "$here$report" = connected1 ]; then
    case "$lf_options " in *' --gpu '* | *' --any-gpu '* | *' --no-gpu '*) fact_outcome=not_connected ;; esac
  fi
  if [ "$add$report" = 10 ] && [ "$enroll_code" != "$old_enroll" ] && [ "$here" != docker_password ] && lf_goes_on && lf_line_over; then
    if [ "$here" = connected ]; then fact_outcome=connected; else fact_outcome=line_over; fi
  fi
}

# Whether the hub says that the code of this pasted line is over, or that it has no room for one more server
# (contracts/machine.md §6.6). It is asked once. A hub that does not know the question, or does not answer, does not hold
# the line back.
lf_line_over() {
  if [ -z "$line_status" ] && file=$(mktemp); then
    printf '{"code":"%s"}' "$enroll_code" > "$file"
    lf_ask_web "https://$hub/v1/enroll/check" "$file"
    rm -f "$file"
    line_status=${web_status:-none}
  fi
  case $line_status in 401 | 409) ;; *) return 1 ;; esac
}

# The line of an outcome or a note in words, and its command, both as in contracts/machine.md §6.3 and §6.4.
lf_words() {
  words='' command=''
  case $1 in
    not_linux) words='This is not a Linux server. Take one with Linux and a 64 bit x86 or ARM processor.' ;;
    wrong_cpu) words='This system is not a 64 bit x86 or ARM one. Put a 64 bit system on the server, or take another server.' ;;
    busy) words='A setup is still at work on this server. This one waits for it.' ;;
    other_hub)
      words="This server belongs to another hub, $fact_hub_there. To move it to yours, run this first. It deletes the Lunafold there, with its files and sign-ins:"
      command="sudo docker stop -t 30 $name; sudo docker rm $name; sudo docker volume rm -f $volumes; rm $dir/machine.env $dir/compose.yaml"
      ;;
    connected) words='Lunafold runs here and is connected to your hub.' ;;
    docker_impossible) words='This server shares its system with others, so Docker cannot run on it. Take a server with a Linux system of its own.' ;;
    docker_snap)
      words="Docker is here as a snap, which cannot read Lunafold's settings. Add the server again after this, which removes that Docker and everything in it:"
      command='sudo snap remove docker'
      ;;
    docker_rootless) words="This user's Docker runs without root and can end when the user signs out. Add the server with another user, such as root." ;;
    docker_podman) words="The docker command here is Podman's, which does not start Lunafold again after a restart. Remove the package podman-docker, then add the server again." ;;
    docker_desktop)
      words='Docker Desktop ends when its user signs out. Put Docker Engine on this server instead, then add it again:'
      command=https://docs.docker.com/engine/install/
      ;;
    no_root) words='This user may not use Docker here and cannot become root. Add the server with root, or with a user who may use sudo.' ;;
    clock_wrong)
      words="This server's clock is wrong, so its secure connections fail. Set it with this, then add the server again:"
      command='sudo timedatectl set-ntp true'
      ;;
    no_hub) words="This server cannot reach your hub, $hub. Let it open connections to port 443, then add it again." ;;
    no_registry) words="This server cannot reach $registry, where Lunafold comes from. It needs an IPv4 address and port 443." ;;
    disk_full) words="Only $((fact_disk_free_mb / 1024)) GB are free on this server, and Lunafold needs $((serverDiskMinMb / 1024)). Free some space or take a bigger disk, then add it again." ;;
    other_user) words='Another user of this server set up Lunafold here. Add the server with that user.' ;;
    leftover)
      words='This server has the files and sign-ins of an earlier Lunafold, and nothing says of which hub. Add the server again after this, which deletes them:'
      command="sudo docker volume rm -f $volumes"
      ;;
    docker_missing) words='Docker is missing.' ;;
    docker_by_hand)
      words='Docker is missing. This installs it:'
      case $fact_family in
        fedora) command='sudo dnf install -y moby-engine && sudo systemctl enable --now docker' ;;
        amazon) command='sudo yum install -y docker && sudo systemctl enable --now docker' ;;
        redhat) command='sudo dnf install -y dnf-plugins-core && sudo dnf config-manager --add-repo https://download.docker.com/linux/rhel/docker-ce.repo && sudo dnf install -y docker-ce && sudo systemctl enable --now docker' ;;
        suse) command='sudo zypper --non-interactive install docker && sudo systemctl enable --now docker' ;;
        arch) command='sudo pacman -S --noconfirm docker && sudo systemctl enable --now docker' ;;
        alpine) command='sudo setup-apkrepos -o; sudo apk add docker && sudo rc-update add docker default && sudo rc-service docker start' ;;
        *) command=https://docs.docker.com/engine/install/ ;;
      esac
      ;;
    docker_stopped) words='Docker is here but does not run.' ;;
    docker_password) words='Docker is here. sudo asks for your password to use it.' ;;
    older) words='Lunafold here is an older version.' ;;
    stopped) words='Lunafold is here but does not run.' ;;
    not_connected) words='Lunafold is here. This connects it to your hub.' ;;
    ready) words='Ready for Lunafold.' ;;
    low_disk) words="$((fact_disk_free_mb / 1024)) GB are free. That is enough to start, but little for big projects." ;;
    low_memory) words="This server has $(((fact_memory_mb + 1023) / 1024)) GB of memory. Big jobs may need more." ;;
    sudo_password) words='sudo on this server asks for your password.' ;;
    docker_at_boot) words='Docker does not start with this server, so Lunafold is away after a restart. As root, systemctl enable docker changes that.' ;;
    'done') words='Lunafold runs on this server.' ;;
    sudo_again) words='sudo on this server asks for the password each time, which this setup cannot answer. Add the server with root.' ;;
    docker_conflict)
      words='Installing Docker would change other packages here, so nothing was installed. Install Docker yourself, then add the server again:'
      command=https://docs.docker.com/engine/install/
      ;;
    docker_failed)
      words="Docker could not be installed: $reason. Try it yourself, then add the server again:"
      command='sudo apt-get install docker.io'
      ;;
    docker_dead)
      words='Docker is installed but does not start. This shows why:'
      command='sudo journalctl -u docker -n 20 --no-pager'
      ;;
    # Docker puts the image's long name and each layer of the network in front of the cause.
    image_failed) words="The download of Lunafold stopped: ${reason##*: }. Add the server again to go on." ;;
    files_failed) words="Lunafold cannot write its settings to $dir: $reason. Repair that, then add the server again." ;;
    start_failed)
      words="Lunafold did not start: $reason. This shows more:"
      command="sudo docker logs --tail 20 $name"
      ;;
    connecting)
      words='Lunafold runs here but does not reach your hub yet. This shows why:'
      command="sudo docker logs --tail 20 $name"
      ;;
    line_over)
      words='This line does not work any more. To add this server, type on your computer:'
      command='npx lunafold add user@server'
      ;;
    refused)
      words='This server was not let in. To try again, type on your computer:'
      command='npx lunafold add user@server'
      ;;
    expired)
      words='The hour of this line is over. To add this server, type on your computer:'
      command='npx lunafold add user@server'
      ;;
    job_runs)
      words='A job runs or waits on this server, and an update would end it. Add the server again when it has ended. This shows your jobs, on your computer:'
      command='lunafold jobs'
      ;;
    old_work)
      words='This server has the early version of Lunafold, and an update would delete its folder /work. Nothing changed. Add the server again after this, which saves that folder and takes the early version away:'
      command="sudo docker stop -t 30 $name && sudo docker cp $name:/work old-work && sudo docker rm $name"
      ;;
  esac
  # Who pasted a line does that again. Who runs a program of ours adds the server again.
  if [ "$report" = 0 ]; then
    words=$(printf '%s' "$words" | sed -e 's/Add the server again/Paste the same line again/' \
      -e 's/add the server again/paste the same line again/' -e 's/add it again/paste the same line again/' \
      -e 's/Add the server with /Paste the same line as /' -e 's/, or with a user/, or as a user/')
  fi
  # A command is written for a user who needs sudo.
  case $fact_root:$fact_docker in
    yes:*) command=$(printf '%s' "$command" | sed 's/sudo //g') ;;
    *:ok) command=$(printf '%s' "$command" | sed 's/sudo docker /docker /g') ;;
  esac
}

# Shows text on the server's console behind a mark (ok, ! or x), folded at blanks to 80 columns.
lf_show() {
  row=$(printf '%-3s' "$1")
  set -f
  for piece in $2; do
    if [ $((${#row} + 1 + ${#piece})) -gt 80 ]; then
      printf '%s\n' "$row"
      row='   '
    fi
    row="$row $piece"
  done
  set +f
  printf '%s\n' "$row"
}

# Shows an outcome or a note behind its mark, with its command alone under it.
lf_show_words() {
  lf_words "$2"
  lf_show "$1" "$words"
  if [ -n "$command" ]; then printf '%s\n' "$command"; fi
}

# Tells a line of contracts/machine.md §6.1: as it is to a program that reads along, in words on the server's console.
# That goes to fd 6, since the one who reads along with the work answers on stdout.
lf_tell() {
  if [ "$report" = 1 ]; then
    printf '%s\n' "$1"
    return 0
  fi
  case $1 in
    step=look) lf_show '' 'Looking at this server.' ;;
    step=docker) lf_show '' 'Setting up Docker. This takes about a minute.' ;;
    step=image) lf_show '' 'Downloading Lunafold. This can take a few minutes.' ;;
    step=start) lf_show '' 'Starting Lunafold.' ;;
    reason=*) reason=${1#reason=} ;;
    outcome=done | outcome=connected) lf_show_words ok "${1#outcome=}" ;;
    outcome=*)
      lf_show_words x "${1#outcome=}"
      if [ "$1" = outcome=docker_by_hand ]; then
        lf_show '' 'Then paste the same line again. It works until its hour is over.'
      fi
      ;;
  esac
} >&6

lf_stop() {
  lf_tell "outcome=$1"
  exit 1
}

# One run at a time (contracts/machine.md §6.1): install.lock/process has the id and the start of the process that works,
# which together name it for good. install.lock/log is there once install.log is that process's own.

# When process $1 started. Nothing for one that has ended.
lf_started() {
  if [ -d /proc/self ]; then
    value=$(cat "/proc/$1/stat" 2> /dev/null) || return 0
    # shellcheck disable=SC2086 # the words behind the program's name, its state first
    set -- ${value##*) }
    case ${1:-Z} in Z | X) ;; *) echo "${20:-}" ;; esac
  else
    # Not Linux, so this is a test.
    ps -o lstart= -p "$1" | tr -s ' '
  fi
}

# Whether a run is at work here now. holder is what its lock says.
lf_at_work() {
  holder=$(cat "$dir/install.lock/process" 2> /dev/null) || holder=''
  [ -n "${holder#* }" ] && [ "$(lf_started "${holder%% *}")" = "${holder#* }" ]
}

# Takes the lock for this process, or fails when another run is at work.
lf_take_lock() {
  me=$(exec sh -c 'echo "$PPID"')
  why=$({
    mkdir -p "$dir" && chmod 700 "$dir" && mkdir -p "$dir/install.lock" &&
      printf '%s\n' "$me $(lf_started "$me")" > "$dir/install.lock/next.$me"
  } 2>&1) || lf_fail files_failed
  tries=0
  # ln, since the file must come with its content or not at all.
  until why=$(ln "$dir/install.lock/next.$me" "$dir/install.lock/process" 2>&1); do
    if lf_at_work; then
      rm -f "$dir/install.lock/next.$me"
      return 1
    fi
    tries=$((tries + 1))
    [ "$tries" -lt "$installLockTries" ] || lf_fail files_failed
    # That process has ended, so its lock goes. One that another add took this very moment gets back to it.
    rm -f "$dir/install.lock/log"
    mv "$dir/install.lock/process" "$dir/install.lock/old.$me" 2> /dev/null || continue
    [ "$(cat "$dir/install.lock/old.$me")" = "$holder" ] || ln "$dir/install.lock/old.$me" "$dir/install.lock/process" || :
  done
  locked=1
  rm -f "$dir"/install.lock/next.* "$dir"/install.lock/old.*
  [ "$add" = 1 ] || return 0 # the log is that of the last add
  # How far the last add came: one that was cut off while it installed Docker may have left dpkg in the middle.
  last_step=$(sed -n '/^step=/h; /^outcome=/h; ${x; p;}' "$dir/install.log") || last_step=''
  rm -f "$dir/install.log"
  : > "$dir/install.log" || :
  : > "$dir/install.lock/log" || :
}

# Says a line of contracts/machine.md §6.1 in an add: into install.log, and to the run that reads along.
lf_say() {
  [ "$add" = 1 ] || return 0
  lf_log "$1"
  lf_pass "$1"
}

# Both write in a shell of their own. When nobody reads along any more, or the disk is full, bash 3.2 keeps what it could
# not write and puts it into its next output, whatever that is.
lf_log() {
  if [ "$locked" = 1 ]; then (printf '%s\n' "$1" >> "$dir/install.log") || :; fi
}

lf_pass() {
  (printf '%s\n' "$1" >&5) || :
}

lf_unlock() {
  if [ "$locked" = 1 ]; then rm -f "$dir/install.lock/log" "$dir/install.lock/process"; fi
}

# Ends the process that works. Its lock goes before the run that reads along hears of the end.
lf_end() {
  lf_log "outcome=$1"
  lf_unlock
  lf_pass "outcome=$1"
  exit 0
}

# Ends the run after a step that failed, with status $2. An add says why, in the words of the program that failed. In any
# other run that program has said it, but for the lock.
lf_fail() {
  if [ "$add" = 0 ]; then
    [ "$1" != files_failed ] || lf_die "cannot write $dir: $why"
    exit "${2:-1}"
  fi
  why=${why%%"$newline"*}
  case $why in *lfe_* | *lfd_* | *sk-ant-*) why='' ;; esac
  why=${why#E: }
  why=${why#docker: }
  why=$(lf_clean "${why#Error response from daemon: }")
  while :; do
    case $why in *[.:\ ]) why=${why%?} ;; *) break ;; esac
  done
  lf_say "reason=${why:-it did not say why}"
  lf_end "$1"
}

# Runs a program. An add tells its output line by line and keeps in why the line that says what went wrong; any other
# run leaves it alone. A line of its own ends the output, since a daemon that was started can hold the pipe open.
lf_prog() {
  if [ "$add" = 0 ]; then
    lf_run "$@"
    return
  fi
  why=$({
    ended=0
    lf_run "$@" < /dev/null 2>&1 5>&- || ended=$?
    printf '\nlunafold-ended=%s\n' "$ended"
  } | lf_program_lines)
}

lf_program_lines() {
  error='' last=''
  while IFS= read -r line; do
    # As a terminal shows it: apt-get runs dpkg on one, so its lines have returns in them.
    line=${line%"$cr"}
    line=${line##*"$cr"}
    case $line in
      lunafold-ended=*)
        printf '%s\n' "${error:-$last}"
        return "${line#*=}"
        ;;
      '' | *lfe_* | *lfd_* | *sk-ant-*) continue ;; # never a secret in a log
    esac
    case $error in
      '') case $line in 'E: '* | 'dpkg: error'* | *'Error response from daemon: '*) error=$line ;; esac ;;
      *:) error=$error$line ;; # dpkg names the cause on its next line
    esac
    last=$line
    lf_say "> $(printf '%s' "$line" | tr -cd '\40-\176' | lf_short)"
  done
  return 1
}

# Runs a command as root. What it makes is for everybody to read, as the system expects.
lf_as_root() {
  (
    umask 022
    if [ "$fact_root" = yes ]; then $apart "$@"; else $apart sudo -n "$@"; fi
  )
}

# Runs apt-get as root so that it asks nothing and restarts no other service. It waits for dpkg's lock by itself; while
# another job holds the lock of the lists or of the downloads it is run again.
lf_apt_get() {
  waited=0
  until lf_prog lf_as_root env LC_ALL=C DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 \
    apt-get -o "DPkg::Lock::Timeout=$aptWaitS" "$@"; do
    case $why in *'get lock'* | *'to lock'*) ;; *) return 1 ;; esac
    [ "$waited" -lt "$aptWaitS" ] || return 1
    sleep "$aptAgainS"
    waited=$((waited + aptAgainS))
  done
}

lf_apt_has() {
  # shellcheck disable=SC2016 # a field of dpkg-query
  [ "$(dpkg-query -W -f '${db:Status-Status}' "$1")" = installed ]
}

lf_apt_version() {
  apt-cache show --no-all-versions "$1" | sed -n 's/^Version: //p' | head -n 1
}

# Installs Docker from the system's own packages (contracts/machine.md §6.4), or ends the add before it changed one.
lf_install_docker() {
  for key in docker-ce docker-ce-cli containerd.io moby-engine; do
    if lf_apt_has "$key"; then lf_end docker_conflict; fi
  done
  if [ "$last_step" = step=docker ]; then
    lf_prog lf_as_root env DEBIAN_FRONTEND=noninteractive dpkg --force-confold --configure -a || :
  fi
  # Where the lists cannot be fetched, those that are here may do. apt-get only warns then, unless it is told to fail.
  lists_failed=''
  lf_apt_get -o APT::Update::Error-Mode=any update || lists_failed=$why

  packages=docker.io
  # Named where they are here, apt-get would renew them, and stop where the owner holds them.
  if ! lf_apt_has ca-certificates; then packages="$packages ca-certificates"; fi
  if [ -n "$(lf_apt_version docker-cli)" ]; then packages="$packages docker-cli"; fi
  for key in docker-compose-v2 docker-compose; do
    value=$(lf_apt_version "$key")
    value=${value#*:}
    value=$(lf_digits "${value%%.*}")
    if [ "${value:-0}" -ge 2 ]; then
      packages="$packages $key"
      break
    fi
  done
  if grep -q Y "$look_root/sys/module/apparmor/parameters/enabled" && ! command -v apparmor_parser > /dev/null; then
    packages="$packages apparmor"
  fi

  # shellcheck disable=SC2086 # the names of the packages
  set -- --no-install-recommends install $packages
  if ! value=$(lf_as_root env LC_ALL=C apt-get -s "$@" 2>&1); then
    why=${lists_failed:-$(printf '%s\n' "$value" | grep '^E: ' | head -n 1)}
    lf_fail docker_failed
  fi
  if printf '%s\n' "$value" | grep -q '^Remv '; then lf_end docker_conflict; fi
  lf_apt_get -y -o Dpkg::Options::=--force-confold "$@" || lf_fail docker_failed
}

# Starts Docker, now and at every boot, and waits until it answers. systemctl does not wait for it: Docker's own unit has
# no limit for its start.
lf_start_docker() {
  if [ -d "$look_root/run/systemd/system" ]; then
    lf_as_root systemctl enable --now --no-block docker
  else
    if command -v rc-update; then lf_as_root rc-update add docker default; fi
    lf_as_root service docker start
  fi > /dev/null 5>&-
  waited=0
  while :; do
    lf_see_docker
    case $fact_docker in ok | sudo) return 0 ;; esac
    [ "$waited" -lt "$dockerStartWaitS" ] || lf_end docker_dead
    sleep "$dockerAgainS"
    waited=$((waited + dockerAgainS + docker_open * serverCheckTimeoutS))
  done
}

# Whether an add goes on after this look (contracts/machine.md §6.3).
lf_goes_on() {
  case $fact_outcome in
    docker_missing | docker_stopped) [ "$install_docker" = 1 ] ;;
    docker_password | older | stopped | not_connected | ready) ;;
    *) return 1 ;;
  esac
}

# Without docker compose the container starts with docker run.
lf_see_compose() {
  if [ "$compose" = 1 ] && ! lf_docker compose version > /dev/null 2>&1; then
    compose=0
    [ "$add" = 1 ] || echo "install.sh: docker compose is not available, so the container starts with docker run" >&2
  fi
}

# The steps of contracts/machine.md §6.1 that change the server.
lf_work() {
  lf_step_docker
  if lf_old_work; then lf_keep old_work 1; fi
  lf_step_image
  # The host's own pieces (contracts/machine.md §6.9): what they find goes into both files.
  lf_pieces before
  lf_step_files
  lf_step_start
  lf_pieces after
  if [ "$lf_again" = 1 ]; then
    lf_step_files
    lf_step_start
  fi
  lf_step_join
}

# Whether the container that is here keeps /work in itself, as the early version did: a new one would delete that folder.
lf_old_work() {
  [ "$dry_run" = 0 ] || return 1
  value=$(lf_docker container inspect --format '{{range .Mounts}}{{println .Destination}}{{end}}' "$name" 2> /dev/null) || return 1
  case $newline$value$newline in *"$newline/work$newline"*) return 1 ;; esac
}

# Whether a job runs in the container, or its start waits there (contracts/machine.md §6.3): a new container would end both.
# 1 means none, and Docker says that of one that does not run. No answer from one that runs counts as a job, and so does a
# paused one, of which Docker says 1 too. [_] since the words of this question are those of a process there.
lf_job_runs() {
  [ "$dry_run" = 0 ] || return 1
  if [ "$(limit=$ask_limit && lf_docker container inspect --format '{{.State.Status}}' "$name" 2> /dev/null)" = paused ]; then return 0; fi
  asked=0
  # shellcheck disable=SC2016 # $? is for the shell in the container
  (limit=$ask_limit && lf_docker exec "$name" sh -c \
    'pgrep -f " [_]_keep "; [ $? != 1 ] || cat /data/state/starts/*.json | grep "\"state\":\"waits\""') > /dev/null 2>&1 || asked=$?
  [ "$asked" != 1 ]
}

# Ends the run before the container is touched, so that nothing in it is lost: an add with the outcome $1, and the run of
# init with the same words and the status $2.
lf_keep() {
  [ "$add" = 0 ] || lf_end "$1"
  report=1 fact_root='' fact_docker=''
  if [ -z "$docker_sudo" ]; then fact_docker=ok; fi
  lf_words "$1"
  printf '%s\n' "$words" ${command:+"$command"} >&2
  exit "$2"
}

# Compose makes a new container as <id>_<name>, takes the old one away, and gives it the name last (contracts/machine.md §6.1).
# One that a run left without it, cut in between, gets it back before anything is asked by the name. One that never ran, beside
# the old one, goes: compose makes it again.
lf_name_back() {
  [ "$dry_run" = 0 ] || return 0
  lf_docker ps -a --filter "label=com.docker.compose.project=$name" --format '{{.Names}} {{.Status}}' 2> /dev/null |
    while read -r key value; do
      case $key in *_"$name") ;; *) continue ;; esac
      if ! lf_docker container inspect "$name"; then
        lf_docker rename "$key" "$name" || :
      elif [ "$value" = Created ]; then
        lf_docker rm "$key" || :
      fi < /dev/null > /dev/null 2>&1
    done
}

# Only an add installs Docker, or starts one that stands still. Then it looks at the image and at Lunafold once more,
# since only a Docker that answers shows them.
lf_step_docker() {
  if [ "$add" = 0 ]; then
    lf_name_back
    return 0
  fi
  lf_see_docker
  case $fact_docker in
    refused) lf_end no_root ;;
    missing | stopped)
      [ "$install_docker" = 1 ] || lf_end "docker_$fact_docker"
      lf_say step=docker
      if [ "$fact_docker" = missing ]; then lf_install_docker; fi
      lf_start_docker
      ;;
  esac
  lf_name_back
  lf_see_disk
  lf_see_lunafold
  # Where sudo asks for a password, no look can tell this.
  [ -z "$fact_device" ] || lf_say "device=$fact_device"
  fact_busy=no
  lf_decide_add
  lf_goes_on || lf_end "$fact_outcome"

  if [ "$report" = 0 ]; then lf_note_made || lf_fail files_failed; fi

  # A newer version that runs here stays.
  if [ "$fact_container" = running ]; then image=$there_image fact_image=yes; fi
  host_name=${fact_hostname:-$host_name}
  lf_see_compose
}

# Notes in install.lock/made what this line makes here, after what one before it noted: a no takes that away again, also
# when the console was closed in between.
lf_note_made() {
  made=''
  if [ "$fact_container" = none ]; then made=+container; fi
  if [ "$fact_volumes" != unknown ]; then
    for key in $volumes; do
      case "$there_volumes " in *" $key "*) ;; *) made="$made $key" ;; esac
    done
  fi
  if [ "$fact_files" = no ]; then made="$made +files"; fi
  [ -n "$made" ] || return 0
  why=$({ printf '%s\n' "$made" >> "$dir/install.lock/made"; } 2>&1)
}

# The image comes before the files: after a download that stopped, an older container goes on with its old settings.
lf_step_image() {
  if [ "$pull" = 0 ]; then return 0; fi
  if [ "$add" = 1 ]; then
    if [ "$fact_image" = yes ]; then return 0; fi
    lf_say step=image
  fi
  lf_prog docker pull "$image" && return 0
  ended=$?
  # An old sign-in at the registry can keep an image away that everybody may have. The folder of these settings is not there.
  case $add:$why in
    1:*denied* | 1:*authori* | 1:*credential*) lf_prog docker --config "$dir/install.lock/none" pull "$image" && return 0 ;;
  esac
  lf_fail image_failed "$ended"
}

lf_step_files() {
  if [ "$add" = 0 ]; then
    lf_files || exit 1
    return 0
  fi
  lf_say step=files
  # What a run that was killed left half written.
  rm -f "$dir"/machine.env.tmp.* "$dir"/compose.yaml.tmp.*
  why=$(lf_files 2>&1) || lf_fail files_failed
}

lf_files() {
  mkdir -p "$dir" && chmod 700 "$dir" && lf_write "$dir/machine.env" lf_env_file &&
    lf_write "$dir/compose.yaml" lf_compose_file
}

# Whether the container runs with this image, with every line of machine.env and with every folder of the host's pieces. An
# add leaves that one alone.
lf_runs_so() {
  value=$(lf_docker container inspect --format '{{.State.Status}} {{.Config.Image}}{{range .Config.Env}}{{println}}{{.}}{{end}}{{range .Mounts}}{{println}}volume {{.Source}}:{{.Destination}}{{end}}' "$name") || return 1
  value=$value$newline
  case $value in "running $image$newline"*) ;; *) return 1 ;; esac
  while IFS= read -r line; do
    case $value in *"$newline$line$newline"*) ;; *) return 1 ;; esac
  done < "$dir/machine.env"
  while IFS= read -r line; do
    case $line:$value in volume*:*"$newline$line$newline"*) ;; volume*) return 1 ;; esac
  done << EOF
$lf_lines
EOF
}

# What every docker run of the container has in common, one word a line, and no word has a space. compose.yaml says the
# same in its own form.
lf_run_options() {
  printf '%s\n' -v "$volume:/data" -v "${volume%-data}-home:/home/luna" -v "${volume%-data}-users:/Users" -v "${volume%-data}-work:/work"
  printf '%s\n' --stop-timeout 30 --ulimit core=0
  printf '%s\n' --log-driver json-file --log-opt max-size=10m --log-opt max-file=5
}

lf_step_start() {
  if [ "$add" = 1 ]; then
    if lf_runs_so; then return 0; fi
    lf_say step=start
  fi
  if lf_job_runs; then
    # The same install once more changes nothing.
    if [ "$add" = 0 ] && lf_runs_so; then return 0; fi
    lf_keep job_runs 3
  fi
  lf_remove_existing
  if [ "$compose$add" = 11 ]; then
    # With -p, since a name in the settings of this server would win over the one in the file.
    lf_prog docker compose --project-directory "$dir" -f "$dir/compose.yaml" -p "$name" up -d
  elif [ "$compose" = 1 ]; then
    lf_prog docker compose --project-directory "$dir" -f "$dir/compose.yaml" up -d
  else
    # shellcheck disable=SC2046 # words without spaces
    lf_prog docker run -d --name "$name" --restart unless-stopped --env-file "$dir/machine.env" $(lf_run_options) $(lf_piece_options) "$image"
  fi || {
    ended=$?
    lf_pieces_bare || lf_fail start_failed "$ended"
    lf_step_files
    lf_step_start
    return 0
  }
  if [ "$add" = 1 ]; then
    # One that ends at once is started again and again: its last words say why.
    sleep "$dockerAgainS"
    if [ "$(lf_docker container inspect --format '{{.State.Status}}' "$name")" != running ]; then
      why=$(lf_docker logs --tail 20 "$name" 2>&1 | lf_log_reason)
      lf_fail start_failed
    fi
  elif [ "$dry_run" = 0 ]; then
    logs="docker logs -f $name"
    if [ -n "$docker_sudo" ]; then logs="sudo $logs"; fi
    printf 'Lunafold machine %s is starting; it appears in Lunafold once it has enrolled. Logs: %s\n' "$name" "$logs"
  fi
}

# The last reason in the log of the runner: of its own lines the error, or else the message, of one that is an error.
lf_log_reason() {
  sed -n -e '/^{/!{p;d;}' -e '/"level":"ERROR"/!d' -e 's/.*"error":"\([^"]*\)".*/\1/p;t' -e 's/.*"msg":"\([^"]*\)".*/\1/p' | sed -n '$p'
}

# Only for a program that reads along: tells what the runner says once this server is in the hub, or once it is clear that
# it will not be. Nobody else can say whether the server that the hub shows is this one.
lf_step_join() {
  [ "$report" = 1 ] || return 0
  waited=0
  while :; do
    docker_open=0 asked=0
    lf_ask_runner || asked=$?
    case $who$online:$asked in
      connectedno:*) ;;
      connected* | waits* | refused* | expired* | asks* | *:2) break ;;
    esac
    [ "$waited" -lt "$serverJoinWaitS" ] || break
    sleep "$installFollowS"
    waited=$((waited + installFollowS))
  done
  lf_say "who=$who"
  lf_say "device=$device"
}

# The settings of this run: its options, its environment and stdin, and what an earlier install in --dir has set.
lf_settings() {
  # The code leaves the environment before another program starts, and so do the settings of this user's own compose files.
  enroll_code=${LUNAFOLD_ENROLL_CODE:-}
  unset LUNAFOLD_ENROLL_CODE COMPOSE_PROJECT_NAME COMPOSE_REMOVE_ORPHANS
  router_url='' machine_token='' oauth_token='' api_key='' credential_set_at='' path_mode='' log_level='' host_name=''
  image='' dir='' name='' volume='' sign_in_agent='' env_stdin=0 pull=1 compose=1 dry_run=0 check=0 install_docker=0 report=0 add=0
  docker_sudo='' docker_host='' limit='' apart='' ask_limit='' line_status='' look_root=${LUNAFOLD_TEST_ROOT:-} sign_in=0 asked_password=0 locked=0
  old_enroll='' old_api_key='' reason='' why=''
  while [ "$#" -gt 0 ]; do
    asleep=''
    case $1 in
      --sign-in) [ -n "$(lf_agents_on)" ] || asleep=1 ;;
      --at-home) lf_awake power || asleep=1 ;;
      --install-docker) lf_awake gpu_driver || asleep=1 ;;
      # An add without --no-gpu. While no driver comes it takes back an earlier no, and is no yes for a later version.
      --gpu) lf_awake gpu_driver || { lf_options="$lf_options --any-gpu" && shift && continue; } ;;
    esac
    [ -z "$asleep" ] || lf_die "$1: Not in this version."
    case $1 in
      --router-url | --enroll-code | --image | --dir | --name | --volume | --sign-in)
        [ "$#" -ge 2 ] || lf_die "$1 needs a value"
        case $1 in
          --router-url) router_url=$2 ;;
          --enroll-code) enroll_code=$2 ;;
          --image) image=$2 ;;
          --dir) dir=$2 ;;
          --name) name=$2 && lf_check_project "$name" ;;
          --volume) volume=$2 && lf_check_name --volume "$volume" ;;
          --sign-in) sign_in_agent=$2 ;;
        esac
        shift 2
        ;;
      --env-stdin) env_stdin=1 && shift ;;
      --no-pull) pull=0 && shift ;;
      --no-compose) compose=0 && shift ;;
      --dry-run) dry_run=1 && shift ;;
      --at-home | --gpu | --no-gpu | --admin | --no-admin) lf_options="$lf_options $1" && shift ;;
      --check) check=1 && shift ;;
      --install-docker) install_docker=1 add=1 && shift ;;
      --report) report=1 add=1 && shift ;;
      -h | --help)
        words=$LUNAFOLD_INSTALL_USAGE
        lf_awake power || words=$(printf '%s\n' "$words" | sed '/^  --at-home /d')
        lf_awake gpu_driver || words=$(printf '%s\n' "$words" | sed '/^  --install-docker /d')
        [ -n "$(lf_agents_on)" ] || words=$(printf '%s\n' "$words" | sed '/^  --sign-in /d')
        printf '%s\n' "$words"
        exit 0
        ;;
      *) lf_die "unknown option $1 (see --help)" ;;
    esac
  done
  if [ "$add$dry_run" = 11 ]; then lf_die "--dry-run does not go with --install-docker or --report"; fi
  if [ "$env_stdin" = 1 ]; then lf_read_stdin; fi
  if [ -n "$api_key" ]; then lf_new_key "$api_key"; fi

  if [ -z "$dir" ]; then
    if [ -z "${HOME:-}" ] && [ "$add$check" != 00 ]; then lf_find_home; fi
    [ -n "${HOME:-}" ] || lf_die "HOME is not set: pass --dir"
    dir=$HOME/.lunafold
  fi
  # A look takes no setting from there but the names.
  if [ "$check" = 0 ]; then lf_keep_previous "$dir/machine.env"; fi
  [ -n "$oauth_token$api_key" ] || credential_set_at='' # a date counts only next to a credential
  lf_keep_previous_names "$dir/compose.yaml"
  [ -n "$name" ] || name=lunafold-machine
  [ -n "$volume" ] || volume=lunafold-data
  volumes="$volume ${volume%-data}-home ${volume%-data}-users ${volume%-data}-work"

  [ -n "$image" ] || lf_die "--image is required: <repository>:<version>@sha256:<digest>"
  lf_check_image "$image"
  registry=${image%%/*}
  case $registry in "$image") registry=docker.io ;; *.* | *:* | localhost) ;; *) registry=docker.io ;; esac
  [ -n "$router_url" ] || lf_die "the router URL is required (--router-url or LUNAFOLD_ROUTER_URL)"
  lf_safe "$router_url" || lf_die "the router URL must be https://<host>"
  lf_check_router "$router_url"
  hub=${router_url#https://}
  hub=${hub%/}
  if [ -n "$enroll_code" ] && [ -n "$machine_token" ]; then lf_die "give an enrollment code or a machine token, not both"; fi
  if [ -n "$machine_token" ]; then
    lf_check_token LUNAFOLD_MACHINE_TOKEN "$machine_token" lfd_
  elif [ -n "$enroll_code" ]; then
    lf_check_token LUNAFOLD_ENROLL_CODE "$enroll_code" lfe_
  # In an add from a computer the owner lets the server in over SSH, after this (contracts/trust.md section 17).
  elif [ "$check$report" = 00 ]; then
    lf_die "an enrollment code is required (--enroll-code or LUNAFOLD_ENROLL_CODE)"
  fi
  case $path_mode in '' | mirror | rewrite) ;; *) lf_die "LUNAFOLD_PATH_MODE must be mirror or rewrite" ;; esac
  case $log_level in '' | debug | info | warn | error) ;; *) lf_die "LUNAFOLD_LOG_LEVEL must be debug, info, warn or error" ;; esac
  lf_check_project "$name"
  lf_check_name --volume "$volume"
}

# This user's home, where HOME is not set, as in a command that the system runs.
lf_find_home() {
  value=$(id -un 2> /dev/null) || value=''
  case $value in '' | [!A-Za-z_]* | *[!A-Za-z0-9._-]*) value='' ;; esac
  eval "HOME=~$value"
  case $HOME in /*) ;; *) HOME=/nonexistent ;; esac
  export HOME
}

# Looks, and stops where contracts/machine.md §6 and, for an add, §6.3 say so. Until here nothing has changed.
lf_step_look() {
  if [ "$check" = 1 ]; then
    lf_look
    lf_print_facts
    exit 0
  fi
  if [ "$add" = 0 ]; then
    # Docker before the question: on a host that cannot run the container, nobody is asked to type a secret first.
    if [ "$dry_run" = 0 ]; then
      lf_find_docker
      lf_see_compose
    fi
    return 0
  fi
  exec 6>&1
  lf_tell step=look
  lf_look
  if [ "$report" = 0 ] && [ "$fact_os" = linux ]; then
    words=''
    if lf_goes_on || [ "$fact_outcome" = busy ] || [ "$fact_outcome" = connected ]; then lf_words "$fact_outcome"; fi
    value="$fact_cpus CPUs"
    if [ "$fact_cpus" = 1 ]; then value='1 CPU'; fi
    lf_show ok "$fact_hostname: ${fact_system:-Linux}, $value, $(((${fact_memory_mb:-0} + 1023) / 1024)) GB memory. $words"
  fi
  case $fact_outcome in
    busy) return 0 ;;
    connected)
      [ "$report" = 0 ] || lf_tell outcome=connected
      return 0
      ;;
  esac
  lf_goes_on || lf_stop "$fact_outcome"
  if [ "$report" = 0 ]; then
    for key in $fact_notes; do lf_show_words '!' "$key"; done
  fi
}

# Only a first install asks, where an agent is on and somebody can answer. Without a credential the server waits for
# Claude's own sign-in, which an add opens by itself at its end.
lf_step_question() {
  if [ "$add" = 0 ] && [ -n "$(lf_agents_on)" ] && [ -z "$oauth_token$api_key" ] && lf_terminal &&
    ! lf_docker container inspect "$name" > /dev/null 2>&1; then lf_ask_sign_in; fi
  case $credential_set_at in *[!0-9]*) lf_die "LUNAFOLD_AGENT_CREDENTIAL_SET_AT must be epoch milliseconds" ;; esac
}

# From Docker to the start. An add does that in a process of its own and reads along; where another add is at work it
# reads along with that one, and starts its own once that one ended without an outcome. Any other run waits for its turn.
lf_step_work() {
  if [ "$add" = 0 ]; then
    if [ "$dry_run" = 0 ] && ! lf_take_lock; then
      echo 'install.sh: another setup is at work on this server, so this one waits for it' >&2
      until lf_take_lock; do sleep "$installFollowS"; done
    fi
    trap lf_unlock EXIT
    lf_work
    trap - EXIT
    lf_unlock
    return 0
  fi
  if [ "$fact_outcome" = connected ]; then return 0; fi
  if [ "$fact_outcome" != busy ]; then lf_password; fi
  trap 'lf_left; exit 130' INT
  while :; do
    told=$(lf_start | lf_read_along) || :
    [ "$told" = busy ] || break
    told=$(lf_follow | lf_read_along) || :
    [ "$told" = lost ] || break
  done
  case $told in
    'done') ;;
    connected) fact_outcome=connected ;;
    lost)
      [ "$report" = 1 ] || lf_stopped
      exit 1
      ;;
    *) exit 1 ;;
  esac
  # How this user calls a Docker that came only now.
  lf_see_docker
  if [ "$fact_docker" = refused ] && [ "$report" = 0 ]; then
    lf_password
    lf_see_docker
  fi
}

# After Ctrl-C, which stands at the start of its line. Only work in the foreground ends with it.
lf_left() {
  [ "$report" = 0 ] || return 0
  echo
  if [ "$asked_password" = 1 ]; then
    lf_stopped
  else
    lf_show '' 'The setup goes on here. Paste the same line again to see how it ended.'
  fi
} >&6

lf_stopped() {
  lf_show x 'The setup stopped in the middle. Paste the same line again to go on.'
}

# sudo asks for its password itself, on the terminal and once. It remembers that for this terminal alone, so the answer
# is kept alive while this run lasts.
lf_password() {
  case $fact_root:$fact_docker in password:missing | password:stopped | password:refused) ;; *) return 0 ;; esac
  lf_tell step=password
  if ! { lf_terminal && sudo -v; }; then lf_stop no_root; fi
  sudo -n true 2> /dev/null || lf_stop sudo_again
  asked_password=1
  while sleep "$sudoAgainS" && kill -0 "$$" && sudo -n -v; do :; done < /dev/null > /dev/null 2>&1 6>&- &
  keeper=$!
  trap 'kill "$keeper" 2> /dev/null || :' EXIT
}

# Starts the process that works. No signal of the terminal ends it, so a lost connection or Ctrl-C does not. Docker's and
# apt-get's programs take Ctrl-C back for themselves, so they get no terminal at all, where setsid is there and sudo works
# without one. After a password for sudo the work stays in the foreground, where sudo knows it.
lf_start() {
  if [ "$asked_password" = 1 ]; then
    lf_worker
  else
    (
      trap '' HUP INT QUIT TERM PIPE
      if command -v setsid && { [ "$fact_root" != sudo ] || setsid sudo -n true; }; then apart=setsid; fi > /dev/null 2>&1
      lf_worker
    ) &
  fi
}

lf_worker() {
  set +e
  # It holds nothing of the connection open. With a redirection around this function instead, dash and busybox do.
  exec 5>&1 < /dev/null 2> /dev/null 6>&-
  if ! lf_take_lock; then
    echo outcome=busy
    exit 0
  fi
  lf_work
  lf_end 'done'
}

# The lines of the add that is at work, from its first one, as they come.
lf_follow() {
  lf_at_work || return 0
  leader=$holder
  until [ -e "$dir/install.lock/log" ]; do
    lf_at_work || return 0
    sleep "$installFollowS"
  done
  exec 3< "$dir/install.log"
  ended=0
  while :; do
    if IFS= read -r line <&3; then
      printf '%s\n' "$line"
      case $line in outcome=*) return 0 ;; esac
    elif [ "$ended" = 1 ]; then
      return 0
    elif lf_at_work && [ "$holder" = "$leader" ]; then
      sleep "$installFollowS"
    else
      ended=1 # one more look for its last lines
    fi
  done
}

# Tells the lines that come, up to the outcome, and answers how the work ended: done, connected, stopped, busy, or lost
# when it ended without an outcome.
lf_read_along() {
  while IFS= read -r line; do
    case $line in
      outcome=busy) echo busy && return 0 ;;
      outcome=done | outcome=connected)
        # The add that this one waited for can have been for another hub, or without this one's API key.
        ended=$line
        lf_see_files
        lf_keep_previous "$dir/machine.env"
        line=$ended
        if [ "$fact_hub_there" != "$hub" ]; then
          line=outcome=other_hub
        elif [ "$api_key" != "$old_api_key" ]; then
          break
        fi
        ;;
    esac
    lf_tell "$line"
    case $line in
      outcome=done | outcome=connected) echo "${line#outcome=}" && return 0 ;;
      outcome=*) echo stopped && return 0 ;;
    esac
  done
  echo lost
}

# Only a pasted line: shows the word that the runner made, alone on the last line, and waits for the owner's answer
# (contracts/machine.md §6.5). An image from before does not know the question, and then the sign-in opens at once.
lf_step_word() {
  if [ "$add" = 0 ] || [ "$report" = 1 ]; then return 0; fi
  if [ "$fact_outcome" = connected ]; then
    rm -f "$dir/install.lock/made"
    return 0
  fi
  asked_password=0 # nothing is at work here any more that Ctrl-C could end
  trap 'lf_left; exit 130' INT
  shown='' waited=0
  while [ "$waited" -lt "$enrollmentCodeTtlMs" ]; do
    docker_open=0 asked=0
    lf_ask_runner || asked=$?
    case $who:$asked in
      asks:*)
        if [ "$shown" != "$word" ]; then
          lf_show '' 'Now answer on your dashboard. It asks about this word:'
          printf '\n%s\n' "$word"
          shown=$word
        fi
        ;;
      connected:* | *:2)
        if [ "$who" = connected ]; then lf_tell outcome=connected; fi
        rm -f "$dir/install.lock/made"
        trap - INT
        return 0
        ;;
      refused:* | expired:*) break ;;
      *)
        if [ -z "$shown" ] && [ "$waited" -ge "$setupOwnMachineOnlineMs" ]; then
          lf_show_words '!' connecting
          shown=note
        fi
        ;;
    esac
    sleep "$((enrollAskIntervalMs / 1000))"
    waited=$((waited + enrollAskIntervalMs))
  done
  [ "$who" = refused ] || who=expired
  lf_tell "outcome=$who"
  lf_take_back
  exit 1
}

# Takes away what this line made, or one before it. Docker stays, and so does what was here before. A server with an id was
# in the hub once, so all of it stays.
lf_take_back() {
  if [ -z "$device" ] && made=$(cat "$dir/install.lock/made"); then
    for key in $made; do
      case $key in
        +container)
          lf_docker stop -t 30 "$name"
          lf_docker rm "$name"
          lf_docker network rm "${name}_default"
          lf_pieces remove
          ;;
        +files) rm -f "$dir/machine.env" "$dir/compose.yaml" "$dir/host.lines" "$dir/install.log" ;;
        *) lf_docker volume rm "$key" ;;
      esac || :
    done
  fi
  rm -f "$dir/install.lock/made"
  rmdir "$dir/install.lock" "$dir" || :
} > /dev/null 2>&1

# The agents that are on: none without sessions of our own (contracts/machine.md §1.10).
lf_agents_on() {
  if [ "${LUNAFOLD_TEST_HOOKS:-}:${LUNAFOLD_SESSIONS:-}" = 1:on ]; then echo claude; fi
}

# After Enter at the question the owner chose his plan just now, so a login that the volumes may still hold does not
# count (no --if-needed). A pasted line opens only what is missing, and a server with an API key needs none. An add from a
# computer opens the sign-ins itself, but sudo knows its password on this terminal alone: there --sign-in opens one here,
# which has the terminal to the end, and its status is the one of this run.
lf_step_sign_in() {
  if [ "$sign_in" = 1 ]; then
    for key in $(lf_agents_on); do lf_sign_in "$key"; done
  elif [ "$add" = 1 ] && [ "$report" = 0 ] && lf_terminal; then
    left=0
    if [ -z "$api_key" ]; then for key in $(lf_agents_on); do lf_sign_in "$key" --if-needed; done; fi
    if [ "$left" = 0 ]; then
      lf_show '' 'It is on your dashboard now. For your projects, type this on your computer:'
      echo 'npx lunafold add user@server'
    fi
  elif [ "$asked_password" = 1 ] && [ -n "$sign_in_agent" ] && [ -z "$oauth_token$api_key" ] && lf_ask_runner && [ "$who" = connected ]; then
    lf_tell "sign_in=$sign_in_agent"
    lf_sign_in "$sign_in_agent" --if-needed
  fi
}

# The hook for the pieces that run on the host itself (contracts/machine.md §6.9). They come out of the image, so nothing
# here knows one of them. An update without root reads <dir>/host.lines back: every accepted line as the piece said it.

# Runs a command as root: as this user when that is root, else through sudo the way install.sh found for Docker, with
# one silent try for a user who may use Docker by himself. Fails when there is no root.
lf_root() {
  if [ -z "$lf_root_way" ]; then
    if [ "$(id -u)" = 0 ]; then
      lf_root_way=root
    elif [ "$docker_sudo" = tty ]; then
      lf_root_way='tty'
    elif command -v sudo > /dev/null 2>&1 && sudo -n true < /dev/null > /dev/null 2>&1; then
      lf_root_way=sudo
    else
      lf_root_way=none
    fi
  fi
  case $lf_root_way in
    root) $apart "$@" ;;
    sudo) $apart sudo -n "$@" ;;
    tty) sudo "$@" ;;
    *) return 1 ;;
  esac
}

# The part that runs as root, a script for sh -s: VERB NAME IMAGE DOCKER, and then the options of the owner for `before`,
# or the options of docker run for `after` and `again`. It says "| LINE" for a line of a piece, "- FILE"
# for a piece that failed, "+" when there are pieces, "!" when root's Docker is not the one that install.sh uses, and
# "." at its end.
lf_piece_root() {
  cat << 'EOF'
{
  set -u
  umask 077
  hostPieceTimeoutS=900 hostPieceOutputMaxBytes=65536 hostPieceDockerTimeoutS=120 hostPiecesMax=100
  verb=$1 name=$2 image=$3 daemon=$4
  shift 4
  case $name in '' | [!a-z0-9]* | *[!a-z0-9_-]*) exit 2 ;; esac
  home=/var/lib/lunafold/$name

  # A folder that is root's own, and that nobody else can enter.
  folder() {
    [ -d "$1" ] || mkdir "$1" || return 1
    # shellcheck disable=SC3067 # -O, "mine", is not in POSIX, but every sh of a Linux server has it
    [ ! -L "$1" ] && [ -O "$1" ] && chmod 0700 "$1"
  }

  # Containers that a piece or a run that was cut off left behind.
  clean() {
    for id in $(docker ps -aq --filter "label=lunafold.piece=$name"); do docker rm -fv "$id"; done > /dev/null 2>&1 < /dev/null
  }

  # Takes the pieces out of the image, into a new folder that is renamed into place.
  take() {
    rm -rf "$home/pieces.new" "$home/pieces.raw"
    id=$(timeout "$hostPieceDockerTimeoutS" docker create --pull never --network none --label "lunafold.piece=$name" "$image" 2> /dev/null < /dev/null) || return 1
    if ! why=$(timeout "$hostPieceDockerTimeoutS" docker cp "$id:/opt/lunafold/host" "$home/pieces.raw" 2>&1 < /dev/null); then
      # An older image has none, which is no failure.
      case $why in *'ould not find'* | *'o such'*) none=1 ;; esac
      return 1
    fi
    [ -d "$home/pieces.raw" ] && [ ! -L "$home/pieces.raw" ] && mkdir "$home/pieces.new" || return 1
    count=0
    for file in "$home/pieces.raw"/*; do
      case ${file##*/} in *[!A-Za-z0-9._-]*) continue ;; esac
      if [ ! -f "$file" ] || [ -L "$file" ]; then continue; fi
      count=$((count + 1))
      [ "$count" -le "$hostPiecesMax" ] || break
      cat < "$file" > "$home/pieces.new/${file##*/}" || return 1
    done
    rm -rf "$home/pieces.raw" "$home/pieces.old"
    if [ -d "$home/pieces" ]; then mv "$home/pieces" "$home/pieces.old" || return 1; fi
    mv "$home/pieces.new" "$home/pieces" && rm -rf "$home/pieces.old"
  }

  # FILE ARGUMENTS: runs one piece, and hands its lines on when it ended well.
  piece() {
    file=$1
    shift
    rm -f "$home/out" "$home/status"
    # A session of its own, so that all of it can be ended: the timeout of busybox makes no group.
    own=''
    if command -v setsid > /dev/null 2>&1; then own=setsid; fi
    # shellcheck disable=SC2016,SC2086 # for the inner sh; own is empty or one word
    $own timeout -k 10 "$hostPieceTimeoutS" sh -c \
      '{ sh "$@"; echo "$?" > "$0/status"; } | head -c '"$((hostPieceOutputMaxBytes + 1))"' > "$0/out"' \
      "$home" "$home/pieces/$file" "$@" < /dev/null 2> /dev/null &
    group=$!
    wait "$group" 2> /dev/null || : # a shell can say there how it ended
    # timeout's last word reaches only the sh above. What ignored the first one would run on, as root: its group ends here.
    kill -KILL "-$group" 2> /dev/null || :
    if [ "$(cat "$home/status" 2> /dev/null)" = 0 ] && [ "$(($(wc -c < "$home/out")))" -le "$hostPieceOutputMaxBytes" ]; then
      while IFS= read -r line || [ -n "$line" ]; do printf '| %s\n' "$line"; done < "$home/out"
      rm -f "$home/out" "$home/status"
    else
      rm -f "$home/out" "$home/status"
      echo "- $file"
      return 1
    fi
  }

  # The names of the pieces, in the order in which they run.
  names() {
    for file in "$home/pieces"/[0-9][0-9]-*.sh; do
      if [ -f "$file" ]; then printf '%s\n' "${file##*/}"; fi
    done
  }

  # WORDS: sets options, those of the last time and over them the ones that the owner gave now, and keeps them here, where
  # only root can write. The last one said wins over its opposite.
  choose() {
    options=''
    for word in $(cat "$home/options" 2> /dev/null) "$@"; do
      case $word in
        --at-home) not='' ;;
        --gpu | --any-gpu) not=--no-gpu ;;
        --no-gpu) not=--gpu ;;
        --admin) not=--no-admin ;;
        --no-admin) not=--admin ;;
        *) continue ;;
      esac
      old=$options
      options=''
      for one in $old; do
        case $one in "$word" | "$not") ;; *) options="$options $one" ;; esac
      done
      [ "$word" = --any-gpu ] || options="$options $word"
    done
    [ "$#" = 0 ] || { echo "$options" > "$home/options.new" && mv -f "$home/options.new" "$home/options"; }
  }

  # OPTIONS OF DOCKER: writes the script that makes the container again without install.sh.
  write_again() {
    rm -f "$home/again" "$home/again.new"
    {
      cat << 'AGAIN'
#!/bin/sh
# Makes Lunafold's container again as install.sh made it last (contracts/machine.md §6.9, in the repository
# github.com/hazemdawahi/lunafold): for a piece that needs that after a start of this server. It does nothing when
# another install made the container since. Written by install.sh.
set -eu
umask 077
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
AGAIN
      printf 'name=%s image=%s home=%s\n' "$name" "$image" "$home"
      cat << 'AGAIN'
set --
while IFS= read -r word; do set -- "$@" "$word"; done << 'WORDS'
AGAIN
      printf '%s\n' run -d --name "$name" --restart unless-stopped --env-file "$home/env" --label-file "$home/labels" "$@" "$image"
      cat << 'AGAIN'
WORDS
now=$(docker container inspect --format '{{.Config.Image}}' "$name" 2> /dev/null) || now=''
# again.on: this script was cut off after it took the container away.
if [ "$now" != "$image" ] && { [ -n "$now" ] || [ ! -e "$home/again.on" ]; }; then
  echo "another install made the container $name, or took it away" >&2
  exit 1
fi
if [ -n "$now" ]; then
  # What the container was made with, and the labels by which compose knows it. No file that somebody else than root can
  # write has a say in it.
  docker container inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$name" > "$home/env"
  docker container inspect --format '{{range $k, $v := .Config.Labels}}{{printf "%s=%s\n" $k $v}}{{end}}' "$name" > "$home/labels"
  : > "$home/again.on"
  docker stop -t 30 "$name" > /dev/null
  docker rm "$name" > /dev/null
fi
if ! docker "$@"; then
  # Better a server without its graphics card than none.
  docker rm -f "$name" > /dev/null 2>&1 || :
  count=$#
  while [ "$count" -gt 0 ]; do
    case $1 in --device=* | --runtime=* | --cap-add=* | --security-opt=* | --shm-size=*) ;; *) set -- "$@" "$1" ;; esac
    shift
    count=$((count - 1))
  done
  docker "$@"
fi
rm -f "$home/again.on" "$home/env" "$home/labels"
AGAIN
    } > "$home/again.new" && chmod 0700 "$home/again.new" && mv -f "$home/again.new" "$home/again"
  }

  case $verb in
    before)
      if [ -z "$daemon" ] || [ "$(timeout "$hostPieceDockerTimeoutS" docker info --format '{{.ID}}' 2> /dev/null < /dev/null)" != "$daemon" ]; then
        echo '!'
      elif ! { folder /var/lib/lunafold && folder "$home"; } 2> /dev/null; then
        echo '- pieces'
      else
        none=0
        clean
        choose "$@"
        if take 2> /dev/null; then
          clean
          echo +
          # shellcheck disable=SC2086 # words without spaces
          for file in $(names); do piece "$file" before --name "$name" --image "$image" $options || :; done
        else
          rm -rf "$home/pieces.new" "$home/pieces.raw"
          # Made for another image than the one that comes now.
          rm -f "$home/again"
          [ "$none" = 1 ] || echo '- pieces'
        fi
        clean
      fi
      ;;
    after | again)
      write_again "$@"
      if [ "$verb" = after ]; then
        choose
        # shellcheck disable=SC2086 # words without spaces
        for file in $(names); do piece "$file" after --name "$name" --image "$image" $options || :; done
        clean
      fi
      ;;
    remove)
      if [ -d "$home" ] && folder "$home"; then
        [ -d "$home/pieces" ] || mv "$home/pieces.old" "$home/pieces" 2> /dev/null
        list='' failed=0
        for file in $(names); do list="$file $list"; done
        for file in $list; do piece "$file" remove --name "$name" || failed=1; done
        clean
        # What failed can be tried again.
        [ "$failed" = 1 ] || rm -rf "$home"
      fi
      rmdir /var/lib/lunafold 2> /dev/null
      ;;
  esac
  echo .
  exit 0
}
EOF
}

# lf_pieces before|after|remove runs the pieces of the image. Nothing here ever ends an install. before sets lf_env (lines
# for machine.env), lf_lines (every other line for the container), lf_yaml and lf_yaml_volumes; after sets lf_again to 1
# when the container has to be made once more.
lf_pieces() {
  lf_nl='
'
  case $1 in
    before)
      lf_again=0 lf_pieces_on=0 lf_env='' lf_lines=''
      lf_pieces_kept
      if [ "$dry_run" = 0 ]; then
        if lf_root true; then
          lf_pieces_again
        elif [ -z "$lf_env$lf_lines" ] || [ -n "$lf_options" ]; then
          lf_pieces_without 'without root'
        fi
      fi
      lf_lines_all=$lf_lines
      lf_piece_yaml
      ;;
    after)
      if [ "$dry_run" = 1 ] || [ "$lf_pieces_on" = 0 ]; then return 0; fi
      piece_asked=0
      lf_lines=$lf_lines_all
      lf_pieces_run after
      if [ "$piece_asked" = 1 ]; then
        piece_before=$lf_env$lf_nl$lf_nl$lf_lines_all
        lf_pieces_again
        lf_lines_all=$lf_lines
        lf_piece_yaml
        if [ "$lf_env$lf_nl$lf_nl$lf_lines" != "$piece_before" ]; then
          lf_again=1
          lf_pieces_run again
        fi
      fi
      ;;
    remove)
      if [ "$dry_run" = 1 ]; then return 0; fi
      lf_env='' lf_lines=''
      lf_pieces_kept
      if lf_root true && lf_pieces_run remove; then
        rm -f "$dir/host.lines"
      elif [ -n "$lf_env$lf_lines" ]; then
        printf 'install.sh: this needs root, so what Lunafold set up on this server itself stays in /var/lib/lunafold/%s\n' "$name" >&2
      fi
      ;;
  esac
}

# Asks the pieces for new lines, and keeps them beside machine.env. Without an answer from root the earlier ones stay.
lf_pieces_again() {
  piece_env=$lf_env piece_lines=$lf_lines
  lf_env='' lf_lines=''
  if lf_pieces_run before; then
    if [ -n "$lf_env$lf_lines" ] || [ -f "$dir/host.lines" ]; then
      # In a shell of its own: where nothing can be written, the next step says so.
      (mkdir -p "$dir" && chmod 700 "$dir" && lf_write "$dir/host.lines" lf_piece_file) || :
    fi
  else
    lf_env=$piece_env lf_lines=$piece_lines
    lf_pieces_without 'without root'
  fi
}

lf_pieces_without() {
  words='it cannot stop and start the server for you'
  lf_awake power || words='a graphics card here stays without use'
  printf 'install.sh: %s Lunafold changes nothing on this server itself, so %s; everything else works\n' "$1" "$words" >&2
}

lf_piece_file() {
  if [ -n "$lf_env" ]; then printf '%s\n' "$lf_env" | sed 's/^/env /'; fi
  if [ -n "$lf_lines" ]; then printf '%s\n' "$lf_lines"; fi
}

# Reads back what the last run kept, by the same rules as the lines of a piece.
lf_pieces_kept() {
  [ -f "$dir/host.lines" ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do lf_piece_line "$line" || :; done < "$dir/host.lines"
}

# Runs the part that needs root, and reads what it says. Fails when it did not come to its end.
lf_pieces_run() {
  piece_docker=''
  if [ "$1" = before ]; then piece_docker=$(lf_docker info --format '{{.ID}}' 2> /dev/null) || piece_docker=''; fi
  # shellcheck disable=SC2046 # words without spaces
  piece_said=$(lf_piece_root | lf_root env -i HOME=/root LC_ALL=C PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    $(lf_woken) sh -s -- "$1" "$name" "${image:-none}" "$piece_docker" \
    $(if [ "$1" = before ]; then echo "$lf_options"; elif [ "$1" != remove ]; then lf_run_options && lf_piece_options; fi)) || :
  piece_end=0 piece_left=0
  while IFS= read -r line; do
    case $line in
      '| say '*)
        case ${line#| say } in
          *[!\ -~]*) piece_left=$((piece_left + 1)) ;;
          *) if [ "${#line}" -le 206 ]; then lf_piece_says "${line#| say }"; else piece_left=$((piece_left + 1)); fi ;;
        esac
        ;;
      '| again') if [ "$1" = after ]; then piece_asked=1; else piece_left=$((piece_left + 1)); fi ;;
      '| '*) { [ "$1" = before ] && lf_piece_line "${line#| }"; } || piece_left=$((piece_left + 1)) ;;
      '- '*) printf 'install.sh: the step %s did not work on this server, so it is left out\n' "${line#- }" >&2 ;;
      +) lf_pieces_on=1 ;;
      !) lf_pieces_without "with a Docker that is not this server's own" ;;
      .) piece_end=1 ;;
    esac
  done << EOF
$piece_said
EOF
  if [ "$piece_left" != 0 ]; then
    printf 'install.sh: %s lines of the steps on this server are not known here, so they are left out\n' "$piece_left" >&2
  fi
  [ "$piece_end" = 1 ]
}

# An add has lines of one form only (contracts/machine.md §6.1).
lf_piece_says() {
  if [ "$add" = 1 ]; then lf_say "> $(printf '%s' "$1" | lf_short)"; else printf '%s\n' "$1"; fi
}

# Takes one line that a piece said, if it has one of the forms of contracts/machine.md §6.9, exactly; else it fails.
lf_piece_line() {
  case $1 in
    "volume /var/lib/lunafold/$name/control:/run/lunafold-host") ;;
    'device nvidia.com/gpu=all' | 'device /dev/kfd' | 'device /dev/dri' | 'runtime nvidia' | 'cap SYS_ADMIN') ;;
    'security seccomp=unconfined' | 'security apparmor=unconfined' | 'security label=disable') ;;
    "security seccomp=/etc/lunafold/seccomp-$name.json") ;;
    'shm-size '[1-9]*)
      case ${1#* } in *[!0-9]* | ????????????????*) return 1 ;; esac
      ;;
    'env LUNAFOLD_HOST_FACTS='*)
      case ${1#*=} in '' | *[!A-Za-z0-9_-]*) return 1 ;; esac
      [ "${#1}" -le $((24 + 8192)) ] || return 1
      ;;
    'env LUNAFOLD_HOST_POWEROFF=no' | 'env LUNAFOLD_HOST_POWEROFF=yes' | 'env LUNAFOLD_HOST_RESTART=yes') ;;
    'env LUNAFOLD_HOST_POWEROFF=wakes:'*)
      case ${1#*:} in '' | [!A-Za-z0-9]* | *[!A-Za-z0-9._-]* | ????????????????*) return 1 ;; esac
      ;;
    'env LUNAFOLD_GPU=nvidia' | 'env LUNAFOLD_GPU=amd' | 'env NVIDIA_VISIBLE_DEVICES=all' | 'env NVIDIA_VISIBLE_DEVICES=void') ;;
    'env NVIDIA_DRIVER_CAPABILITIES='*)
      case ${1#*=} in '' | *[!a-z,]* | ,* | *, | *,,*) return 1 ;; esac
      ;;
    'env LUNAFOLD_ADMIN=yes' | 'env LUNAFOLD_ADMIN=no') ;;
    *) return 1 ;;
  esac
  case $1 in
    'env '*)
      # A key has one value: the first.
      piece_key=${1#env }
      case $lf_nl$lf_env in *"$lf_nl${piece_key%%=*}="*) return 1 ;; esac
      lf_env=$lf_env${lf_env:+$lf_nl}$piece_key
      ;;
    'security '*)
      # Docker would take the last of a kind, and the piece that comes first decides.
      case $lf_nl$lf_lines in *"$lf_nl${1%%=*}="*) return 0 ;; esac
      lf_lines=$lf_lines${lf_lines:+$lf_nl}$1
      ;;
    *)
      case $lf_nl$lf_lines$lf_nl in *"$lf_nl$1$lf_nl"*) return 0 ;; esac
      lf_lines=$lf_lines${lf_lines:+$lf_nl}$1
      ;;
  esac
}

# The accepted lines as options of docker run, one a line.
lf_piece_options() {
  while IFS= read -r line; do
    case $line in
      'volume '*) printf '%s\n' "--volume=${line#* }" ;;
      'device '*) printf '%s\n' "--device=${line#* }" ;;
      'runtime '*) printf '%s\n' "--runtime=${line#* }" ;;
      'cap '*) printf '%s\n' "--cap-add=${line#* }" ;;
      'security '*) printf '%s\n' "--security-opt=${line#* }" ;;
      'shm-size '*) printf '%s\n' "--shm-size=${line#* }" ;;
    esac
  done << EOF
$lf_lines
EOF
}

# The accepted lines for compose.yaml.
lf_piece_yaml() {
  lf_yaml_volumes='' lf_yaml='' piece_devices='' piece_runtime='' piece_caps='' piece_security=''
  while IFS= read -r line; do
    piece_item="$lf_nl      - ${line#* }"
    case $line in
      'volume '*) lf_yaml_volumes=$lf_yaml_volumes$piece_item ;;
      'device '*) piece_devices=$piece_devices$piece_item ;;
      'runtime '*) piece_runtime="$lf_nl    runtime: ${line#* }$piece_runtime" ;;
      'shm-size '*) piece_runtime="$piece_runtime$lf_nl    shm_size: ${line#* }" ;;
      'cap '*) piece_caps=$piece_caps$piece_item ;;
      'security '*) piece_security=$piece_security$piece_item ;;
    esac
  done << EOF
$lf_lines
EOF
  lf_yaml=${piece_devices:+$lf_nl    devices:$piece_devices}$piece_runtime
  lf_yaml=$lf_yaml${piece_caps:+$lf_nl    cap_add:$piece_caps}${piece_security:+$lf_nl    security_opt:$piece_security}
}

# After a start that Docker refused: takes away what it may have refused. Fails when nothing of that kind was there.
lf_pieces_bare() {
  piece_lines=$lf_lines
  lf_lines=''
  while IFS= read -r line; do
    case $line in 'volume '*) lf_lines=$lf_lines${lf_lines:+$lf_nl}$line ;; esac
  done << EOF
$piece_lines
EOF
  [ "$lf_lines" != "$piece_lines" ] || return 1
  lf_piece_yaml
  printf 'install.sh: Docker did not start Lunafold with the graphics card or the admin rights of this server, so it starts without them\n' >&2
}

# Whether feature $1 of contracts/launch.md is awake: only in a test. Everywhere else what sleeps in this version sleeps.
lf_awake() {
  [ "${LUNAFOLD_TEST_HOOKS:-}" = 1 ] || return 1
  case ",${LUNAFOLD_AWAKE:-}," in *,all,* | *",$1,"*) return 0 ;; esac
  return 1
}

# The same for the pieces of the host, whose environment has nothing else of this one: words for env, none outside a test.
lf_woken() {
  if [ "${LUNAFOLD_TEST_HOOKS:-}" = 1 ]; then echo "LUNAFOLD_TEST_HOOKS=1 LUNAFOLD_AWAKE=$(printf '%s' "${LUNAFOLD_AWAKE:-}" | tr -cd 'a-z_,')"; fi
}

lunafold_install() {
  lf_options='' lf_env='' lf_lines='' lf_yaml='' lf_yaml_volumes='' lf_root_way=''
  lf_settings "$@"
  lf_step_look
  lf_step_question
  lf_step_work
  lf_step_word
  lf_step_sign_in
}

if [ "${LUNAFOLD_INSTALL_DEFER:-}" != 1 ]; then
  lunafold_install "$@"
fi
