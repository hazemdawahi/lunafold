#!/bin/sh
# The hook for the pieces that run on the host (contracts/machine.md §6.9). install.sh does not call it yet: the
# functions below stand there word for word one day. They read install.sh's name, image, dir, volume, dry_run and
# docker_sudo, and use its lf_docker and lf_write.
#
# What install.sh needs besides them:
#   its variables            lf_options='' lf_env='' lf_lines='' lf_yaml='' lf_yaml_volumes='' lf_root_way=''
#   its options              --at-home | --gpu | --no-gpu | --admin | --no-admin) lf_options="$lf_options $1" && shift ;;
#   the end of lf_env_file   if [ -n "$lf_env" ]; then printf '%s\n' "$lf_env"; fi
#   lf_compose_file          $lf_yaml_volumes at the end of the last line under "volumes:" of the service, and $lf_yaml
#                            at the end of its line "core: 0": empty, or lines that begin with a line break
#   docker run               $(lf_piece_options), without quotes, before the image: no word has a space in it
# Its calls, in this order:
#   lf_pieces before         after the pull, before machine.env and compose.yaml are written
#   the start                || { lf_pieces_bare && <write the two files> && <the start again>; } || <the end of today>:
#                            without the last part set -e does not see that Docker refused the start
#   lf_pieces after          once the container runs; then, once:
#                            if [ "$lf_again" = 1 ]; then <write the two files>, <the start>; fi
#   lf_pieces remove         at an uninstall, after the container is gone
# An update without root reads <dir>/host.lines back: every accepted line as the piece said it.
#
# shellcheck disable=SC2154,SC2034 # variables of install.sh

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
    root) "$@" ;;
    sudo) sudo -n "$@" ;;
    tty) sudo "$@" ;;
    *) return 1 ;;
  esac
}

# The part that runs as root, a script for sh -s: VERB NAME IMAGE DOCKER VOLUME, and then the options of the owner for
# `before`, or the options of docker run for `after` and `again`. It says "| LINE" for a line of a piece, "- FILE" for a
# piece that failed, "+" when there are pieces, "!" when root's Docker is not the one that install.sh uses, and "." at
# its end.
lf_piece_root() {
  cat << 'EOF'
{
  set -u
  umask 077
  hostPieceTimeoutS=900 hostPieceOutputMaxBytes=65536 hostPieceDockerTimeoutS=120 hostPiecesMax=100
  verb=$1 name=$2 image=$3 daemon=$4 volume=$5
  shift 5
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
    # shellcheck disable=SC2016 # for the inner sh
    timeout -k 10 "$hostPieceTimeoutS" sh -c \
      '{ sh "$@"; echo "$?" > "$0/status"; } | head -c '"$((hostPieceOutputMaxBytes + 1))"' > "$0/out"' \
      "$home" "$home/pieces/$file" "$@" < /dev/null 2> /dev/null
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
        --gpu) not=--no-gpu ;;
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
      options="$options $word"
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
      printf '%s\n' run -d --name "$name" --restart unless-stopped --env-file "$home/env" --label-file "$home/labels" -v "$volume:/data" \
        -v "${volume%-data}-home:/home/luna" -v "${volume%-data}-users:/Users" --stop-timeout 30 --ulimit core=0 \
        --log-driver json-file --log-opt max-size=10m --log-opt max-file=5 "$@" "$image"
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
    case $1 in --device=* | --runtime=* | --cap-add=* | --security-opt=*) ;; *) set -- "$@" "$1" ;; esac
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
      mkdir -p "$dir"
      chmod 700 "$dir"
      lf_write "$dir/host.lines" lf_piece_file
    fi
  else
    lf_env=$piece_env lf_lines=$piece_lines
    lf_pieces_without 'without root'
  fi
}

lf_pieces_without() {
  printf 'install.sh: %s Lunafold changes nothing on this server itself, so it cannot stop and start the server for you; everything else works\n' "$1" >&2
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
    sh -s -- "$1" "$name" "${image:-none}" "$piece_docker" "${volume:-none}" \
    $(if [ "$1" = before ]; then echo "$lf_options"; else lf_piece_options; fi)) || :
  piece_end=0 piece_left=0
  while IFS= read -r line; do
    case $line in
      '| say '*)
        case ${line#| say } in
          *[!\ -~]*) piece_left=$((piece_left + 1)) ;;
          *) if [ "${#line}" -le 206 ]; then printf '%s\n' "${line#| say }"; else piece_left=$((piece_left + 1)); fi ;;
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

# Takes one line that a piece said, if it has one of the forms of contracts/machine.md §6.9, exactly; else it fails.
lf_piece_line() {
  case $1 in
    "volume /var/lib/lunafold/$name/control:/run/lunafold-host") ;;
    'device nvidia.com/gpu=all' | 'device /dev/kfd' | 'device /dev/dri' | 'runtime nvidia' | 'cap SYS_ADMIN') ;;
    'security seccomp=unconfined' | 'security apparmor=unconfined' | 'security label=disable') ;;
    "security seccomp=/etc/lunafold/seccomp-$name.json") ;;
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
      'runtime '*) piece_runtime="$lf_nl    runtime: ${line#* }" ;;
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
