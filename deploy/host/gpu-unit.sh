#!/bin/sh
# The unit of a server's graphics card (contracts/machine.md §7.9 to §7.11). systemd runs it as root at each start of the
# server and of Docker, and the piece 20-gpu.sh asks for it at each install. It finishes the setup of the card, gives the
# card to Lunafold's container, and takes it away again when the container does not start with it. It holds nothing up.
#
#   sh gpu-unit.sh run --name NAME
#   sh gpu-unit.sh restarts --name NAME idle|any [REASON...]
#       the helper of power.md §6 asks this right before a restart: 0 when nothing speaks against it. idle: nobody tapped
#       it. With a reason of its own the helper says that such a one does not come. Then it waits for the owner.
#
# 20-gpu.sh reads this file too, for its functions. What it keeps in /var/lib/lunafold/NAME:
#   gpu.agreed    the owner read the line about NVIDIA's license at a terminal of the server
#   gpu.asked     an install wants a setup now
#   gpu.hold      "<time> <start of the server>": since then an install is at work on the container
#   gpu.lock      locked while the container is made again
#   gpu.login     "<session> <start of the server>": the login that the install came through
#   gpu.look      what an install's first look said, for its second part
#   gpu.mode      "<maker> <mode>": how a container got the card. It is there while a card that worked is not taken out
#   gpu.tried     "<time> <count> <start of the server>": the last setup, and how many in a row did not come to their end
#   gpu.failed    how many times in a row the container did not start with the card, and why
#   gpu.restarted the restart that nobody has to tap was made once
#   gpu.state     how far it is. The runner gets a copy, control/gpu, which is never read here: the container's root can
#                 write there
set -u
umask 077
LC_ALL=C
export LC_ALL

gpuUnitMinGapMs=3600000
gpuQuietEveryS=10
gpuLookAgainTimeoutS=5
gpuNewServerMaxS=3600
gpuLateMaxS=600
gpuTriesMax=2
gpuCheckTimeoutS=120
gpuSharedMemoryPercent=50
gpuTextMaxChars=160
hostPieceTimeoutS=900
hostPieceDockerTimeoutS=120

verb=${1:-} name=''
if [ "${2:-}" = --name ]; then name=${3:-}; fi
case $name in '' | [!a-z0-9]* | *[!a-z0-9_-]*) exit 2 ;; esac

home=/var/lib/lunafold/$name
unit=lunafold-gpu-$name.service
boot=$(cat /proc/sys/kernel/random/boot_id 2> /dev/null)
said='' child=''

# --- Docker -----------------------------------------------------------------------------------------------------------

ask_docker() { timeout -k 1 "$hostPieceDockerTimeoutS" docker "$@"; }

# Sets what Docker says of Lunafold's container: status (empty without one, "unknown" where Docker does not answer),
# image, execs (the commands that somebody has open in it), shared (the size of its /dev/shm), card (whose card it has,
# nvidia or amd) and refused (why Docker could not start it; empty after a stop). The runtime nvidia alone is no card:
# where it is Docker's default, every container has it.
see() {
  status='' image='' execs='' shared='' card='' refused=''
  if ! about=$(ask_docker container inspect --format \
    '{{.State.Status}}|{{.Config.Image}}|{{len .ExecIDs}}|{{.HostConfig.ShmSize}}|{{range .Config.Env}}{{if eq (printf "%.13s" .) "LUNAFOLD_GPU="}}{{.}}{{end}}{{end}} {{.HostConfig.Runtime}} {{json .HostConfig.DeviceRequests}} {{json .HostConfig.Devices}}|{{.State.Error}}' \
    "$name" 2> /dev/null); then
    case $(ask_docker container inspect --format '{{.Id}}' "$name" 2>&1) in *'o such container'*) ;; *) status=unknown ;; esac
    return 1
  fi
  status=${about%%|*} about=${about#*|}
  image=${about%%|*} about=${about#*|}
  execs=${about%%|*} about=${about#*|}
  shared=${about%%|*} about=${about#*|}
  case ${about%%|*} in
    'LUNAFOLD_GPU=nvidia nvidia '* | *nvidia.com/gpu*) card=nvidia ;;
    *'"/dev/kfd"'*) card=amd ;;
  esac
  refused=${about#*|}
}

# Docker started it, whatever its program did since.
is_up() { case $status in running | restarting | paused) ;; *) return 1 ;; esac; }

# A command that is open for a moment only, as Docker's look at the container's health, counts when it is still there a
# second later.
is_quiet() {
  [ "$status" = running ] && ask_docker exec "$name" lunafold runner quiet > /dev/null 2>&1 && see || return 1
  [ "$execs" = 0 ] || { sleep 1 && see && [ "$execs" = 0 ]; }
}

lock() { exec 8> "$home/gpu.lock" && flock -w "$hostPieceDockerTimeoutS" 8; }
unlock() { exec 8>&-; }

# Whether an install is at work on the container, or was cut off in that a moment ago.
is_held() {
  since='' by=''
  read -r since by 2> /dev/null < "$home/gpu.hold"
  [ -n "$since" ] && [ "$by" = "$boot" ] || return 1
  since=$(($(date +%s) - since))
  [ "$since" -ge 0 ] && [ "$since" -lt "$hostPieceTimeoutS" ]
}

# MODE of machine.md §7.5: the lines by which install.sh gives the container the card.
lines() {
  case $1 in
    nvidia-cdi) echo 'device nvidia.com/gpu=all' ;;
    nvidia-runtime)
      printf '%s\n' 'runtime nvidia' 'env NVIDIA_VISIBLE_DEVICES=all' \
        'env NVIDIA_DRIVER_CAPABILITIES=compute,utility,video,graphics'
      ;;
    amd-devices) printf '%s\n' 'device /dev/kfd' 'device /dev/dri' ;;
    *) return 0 ;;
  esac
  echo "env LUNAFOLD_GPU=${1%%-*}"
  # Programs that load training data share much more memory than the 64 MB that Docker gives.
  kb=$(sed -n 's/^MemTotal: *\([0-9]*\) kB$/\1/p' /proc/meminfo)
  echo "shm-size $((${kb:-131072} * 1024 * gpuSharedMemoryPercent / 100))"
}

# MODE or nothing: writes the words for the card into the script `again` of install.sh, or takes them out. They stand
# right before the image, its last word, which becomes the container's own: an update without root leaves an older one
# there. That script takes the container's own variables over; two lines more in it leave out those of the card, and have
# the rest on the disk before the container goes.
write_words() {
  words=$(lines "$1" | sed -e 's/^/--/' -e 's/ /=/')
  case $image in *[!A-Za-z0-9._:/@-]*) own='' ;; *) own=$image ;; esac
  export words own
  awk '
    / # by gpu-unit[.]sh$/ { next }
    /^--(device|runtime|env|shm-size)=(nvidia|nvidia[.]com\/gpu=all|\/dev\/kfd|\/dev\/dri|LUNAFOLD_GPU=.*|NVIDIA_[A-Z_]*=.*|[0-9]+)$/ { next }
    /^name=[^ ]* image=/ && ENVIRON["own"] != "" { sub(/ image=[^ ]*/, " image=" ENVIRON["own"]) }
    $0 == "WORDS" {
      if (ENVIRON["words"] != "") print ENVIRON["words"]
      if (ENVIRON["own"] != "") last = ENVIRON["own"]
    }
    seen { print last }
    /^  : > "\$home\/again\.on"$/ {
      print "  sed -e /^LUNAFOLD_GPU=/d -e /^NVIDIA_VISIBLE_DEVICES=/d -e /^NVIDIA_DRIVER_CAPABILITIES=/d \"$home/env\" > \"$home/env.new\" && mv -f \"$home/env.new\" \"$home/env\" # by gpu-unit.sh"
    }
    /^  docker stop / { print "  sync \"$home/env\" \"$home/labels\" \"$home\" # by gpu-unit.sh" }
    { last = $0; seen = 1 }
    END { if (seen) print last }' "$home/again" > "$home/again.new" && [ -s "$home/again.new" ] &&
    chmod 0700 "$home/again.new" && mv -f "$home/again.new" "$home/again"
}

# MODE or nothing: makes the container again with the card, or without it. The lock is held. True when it is so then, and
# else answer says what Docker said.
make_again() {
  answer='it could not be made again'
  write_words "$1" || return 1
  answer=$(sh "$home/again" 2>&1)
  finish_again
  [ "$card" = "${1%%-*}" ]
}

# `again` was cut off, or Docker started nothing. Until Docker has started a container, the marks of `again` stay, and it
# goes on from them. The lock is held.
finish_again() {
  see
  if [ ! -e "$home/again.on" ] || [ "$status" = unknown ]; then return; fi
  if ! is_up; then
    { sh "$home/again" || { write_words '' && sh "$home/again"; }; } > /dev/null 2>&1
    see
  fi
  if is_up; then rm -f "$home/again.on" "$home/env" "$home/env.new" "$home/labels"; fi
}

# The server comes first: a container that was taken away and not made again is made, and one that Docker could not start
# gets one more try, with a new list of NVIDIA's devices, and then goes without the card. The lock is held.
first_aid() {
  finish_again
  if [ -n "$refused" ] && ! is_up; then
    [ "$card" != nvidia ] || timeout -k 1 "$gpuQuietEveryS" systemctl start nvidia-cdi-refresh.service
    ask_docker start "$name"
    see
    if [ -n "$card" ] && ! is_up; then make_again ''; fi
  fi > /dev/null 2>&1
}

aid() {
  if lock && ! is_held; then first_aid; fi
  unlock
}

# While Docker can start no container at all, nothing else goes on.
rescue() {
  aid
  while [ -e "$home/again.on" ]; do
    pause "$gpuQuietEveryS"
    aid
  done
}

# --- The card ---------------------------------------------------------------------------------------------------------

# Text on one line, without a character that means something to a shell, as gpu.sh gives it.
clean() {
  printf '%s' "$1" | tr '\t\n\r' ' ' | tr -cd 'A-Za-z0-9 ._()/+:-' | tr -s ' ' | sed 's/^ //' |
    cut -c "1-$gpuTextMaxChars" | sed 's/[ .]*$//'
}

# The name of the server in the lines: the one that the hub shows, as far as gpu.sh takes it, else the host's.
find_server() {
  server=$(ask_docker container inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$name" 2> /dev/null |
    sed -n 's/^LUNAFOLD_HOST_NAME=//p' | tail -n 1)
  case $server in '' | -* | *[!A-Za-z0-9._-]*) server=$(clean "$(hostname 2> /dev/null || uname -n)") ;; esac
}

# FILE COMMAND...: gives the command this file, and sets heard to what it says. The unit can be told to stop meanwhile
# (see stopped).
listen() {
  file=$1 && shift
  "$@" < "$file" > "$home/gpu.said" &
  child=$!
  wait "$child"
  code=$? child=''
  heard=$(cat "$home/gpu.said")
  rm -f "$home/gpu.said"
  return "$code"
}

# look | setup --image REF: runs gpu.sh and sets what it says. False when it says nothing.
gpu() {
  login='' since=''
  read -r login since 2> /dev/null < "$home/gpu.login"
  if [ "$since" != "$boot" ]; then login=''; fi
  set -- "$home/pieces/gpu.sh" "$@" --container "$name" --server "$server" ${login:+--login "$login"}
  if [ "$verb" = run ]; then
    listen /dev/null sh "$@"
    said=$heard
  else
    said=$(${look_waits:+timeout -k 1 "$look_waits"} sh "$@" 2> /dev/null)
  fi
  hear
}

of() { printf '%s\n' "$said" | sed -n "s/^gpu_$1=//p"; } # KEY of gpu.sh's answer

hear() {
  state=$(of state) reason=$(of reason) needs=$(of needs) mode=$(of mode) restart=$(of restart) line=$(of line)
  [ -n "$line" ] || return 1
  maker=$(of maker) model=$(of card) count=$(of count) memory=$(of memory_mb) driver=$(of driver) cuda=$(of cuda)
}

# Whether a program of an agent's could use the card that Lunafold's container has. heard: what the small run says there.
works() {
  heard=''
  [ "$status" = running ] || return 0 # somebody stopped it
  listen "$home/pieces/gpu-check.py" timeout -k 1 "$gpuCheckTimeoutS" docker exec -i "$name" python3 -I - "$maker" light
}

cards() { if [ "${count:-1}" -gt 1 ]; then echo "$count x $model"; else echo "$model"; fi; }

reported() { sed -n "s/^$1=//p" "$home/gpu.state" 2> /dev/null; } # KEY

# STATE REASON RESTART LINE: tells the runner. What is as before keeps its time.
tell() {
  told=$(printf '%s\n' "state=$1" "reason=$2" "maker=$maker" "card=$model" "count=$count" "memory_mb=$memory" \
    "driver=$driver" "cuda=$cuda" "restart=$3" "line=$4")
  at=$(date +%s)000
  if [ "$(sed 1,3d "$home/gpu.state" 2> /dev/null)" = "$told" ]; then at=$(reported at); fi
  printf '%s\n' "server=$server" "boot=$boot" "at=$at" "$told" > "$home/gpu.new" && mv -f "$home/gpu.new" "$home/gpu.state"
  [ -d "$home/control" ] || mkdir "$home/control"
  sed 1d "$home/gpu.state" > "$home/gpu.new" && mv -fT "$home/gpu.new" "$home/control/gpu"
}

tell_owner() { # SEEN: the driver starts with a restart, and that is the owner's
  tell restart '' owner "NVIDIA's driver is installed on $server and starts at its next restart. Lunafold does not restart a server in use ($1). When it suits you, on $server: sudo reboot"
}

is_off() { grep -qs -- --no-gpu "$home/options"; }
is_agreed() { [ -e "$home/gpu.agreed" ] || grep -qs -- ' --gpu' "$home/options"; }

# --- The unit ---------------------------------------------------------------------------------------------------------

# SECONDS; a stop does not wait for its end. Where the owner has stopped Docker meanwhile, the unit ends: the next question
# would start Docker again. It runs again when he starts it.
pause() {
  sleep "$1" &
  wait "$!"
  if systemctl is-active --quiet docker.socket && ! systemctl is-active --quiet docker.service; then exit 0; fi
}

# SECONDS: runs this unit again then. Not for a card that hangs: only a restart of the server brings it back, and each look
# leaves a program there that nothing ends.
later() {
  case $line in *' did not answer within '*) return ;; esac
  systemd-run --quiet --collect --unit="${unit%.service}-later" --on-active="$1" systemctl start --no-block "$unit"
} > /dev/null 2>&1

# Whether a job holds a lock of dpkg's; with `mine`, one that this unit began. /proc/locks names the files by their number.
is_installing() {
  for file in /var/lib/dpkg/lock-frontend /var/lib/dpkg/lock; do
    file=$(stat -c %i "$file" 2> /dev/null) || continue
    # shellcheck disable=SC2013 # each line is one number
    for pid in $(sed -n "s/^.* WRITE \([0-9]*\) [^ ]*:$file .*/\1/p" /proc/locks); do
      [ "${1:-}" != mine ] || [ "$(cat "/proc/$pid/cgroup" 2> /dev/null)" = "$(cat /proc/self/cgroup)" ] || continue
      return 0
    done
  done
  return 1
}

# At a stop, as before a restart of the server. A package job of this unit's own comes to its end first; one of somebody
# else's can be waiting for this stop. A setup that ends here did not take the server down, so it does not count.
stopped() {
  waited=0
  while is_installing mine && [ "$waited" -lt "$hostPieceTimeoutS" ]; do
    sleep 1
    waited=$((waited + 1))
  done
  [ -z "$child" ] || { kill -9 "$child" && rm -f "$home/gpu.tried"; }
  exit 0
}

# MODE or nothing: makes the container again with the card or without it, as soon as it is quiet and no install is at
# work. 0: it is so. 1: it did not start with the card. 2: an install asks for a setup. 3: Lunafold is not here any more.
give() {
  given='' nothing=''
  while [ ! -e "$home/gpu.asked" ]; do
    rescue
    if lock && ! is_held; then
      if ! see && [ -z "$status" ]; then
        given=3
      elif [ "$card" = "${1%%-*}" ] && [ -z "$broken$small" ]; then
        given=0
      elif is_quiet; then
        make_again "$1"
        given=$?
        # Docker could start nothing at all: once, that says nothing about the card.
        if [ -e "$home/again.on" ] && [ -z "$nothing" ]; then given='' nothing=1; else broken='' small=''; fi
      fi
    fi
    unlock
    [ -z "$given" ] || break
    pause "$gpuQuietEveryS"
  done
  rescue
  return "${given:-2}"
}

# MAKER, or nothing for any card: the container goes on without it. Where Docker does not answer, its next start runs this
# unit again.
take_away() {
  see
  broken='' small=''
  if [ -n "$card" ] && [ "${1:-$card}" = "$card" ]; then give ''; fi
}

# A container that has the card, with a driver that runs, and a program in it can use it. Nothing was tried but that.
ready_already() {
  mode=''
  read -r _ mode 2> /dev/null < "$home/gpu.mode"
  cuda=$(printf '%s\n' "$heard" | sed -n 's/^cuda=\([0-9]\{1,3\}\)$/\1/p')
  memory=${memory:-$(printf '%s\n' "$heard" | sed -n 's/^memory_mb=\([0-9]\{1,9\}\)$/\1/p')}
  runs='' each=''
  if [ -n "$cuda" ]; then runs=", driver $driver, runs CUDA $cuda and older"; fi
  if [ "${count:-1}" -gt 1 ]; then each=' each'; fi
  line="The GPU on $server is ready: $(cards)${memory:+, $(((memory + 1023) / 1024)) GB$each}$runs."
  tell ready '' '' "$line"
}

# The outcome of a setup, or of a look where no setup may run, that is not `ready`. A card that worked gets some time, and
# after it a look each hour.
not_ready() {
  if [ "$state" = restart ]; then
    tell_restart
    return
  elif comes_late; then
    more=1
    return
  fi
  case $worked:$reason in
    1:driver_broken | 1:driver_failed | 1:check_failed)
      tell restart lost owner "The GPU on $server does not answer any more: $(cards). A restart of $server can bring it back."
      ;;
    *)
      tell "$state" "$reason" '' "$line"
      take_away "$maker"
      ;;
  esac
  if [ -e "$home/gpu.mode" ]; then later $((gpuUnitMinGapMs / 1000)); fi
}

# At a start a card that worked can be late: many cards, or a slow one. The container keeps it, and nobody hears of it,
# while the unit looks again. True when there is something new.
comes_late() {
  case $reason in next_kernel_incomplete | docker_missing) return 1 ;; esac
  if [ ! -e "$home/gpu.mode" ] || [ -n "$asked$waited" ]; then return 1; fi
  [ -n "$late" ] || late=$(($(date +%s) + gpuLateMaxS))
  kept="$state $reason" kept_line=$line
  while [ "$(date +%s)" -lt "$late" ]; do
    pause "$gpuQuietEveryS"
    rescue
    if [ -e "$home/gpu.asked" ]; then return 0; fi
    gpu look || continue
    see
    case $state:$needs:$card in
      unavailable:*) ;;
      found::"$maker") if works; then return 0; fi ;;
      *) return 0 ;;
    esac
  done
  state=${kept% *} reason=${kept#* } line=$kept_line
  return 1
}

# Lunafold restarts a server only while it is new and nothing else runs there, and only for a driver that the owner
# agreed to: it waits until the replies and package jobs are through and looks once more. After an hour the server is not
# new any more, and that look says so.
tell_restart() {
  if [ "$restart" = now ]; then
    if ! is_agreed; then
      tell_owner 'nobody agreed to it'
    elif [ -e "$home/gpu.restarted" ] || ! grep -qsx allow_restart=yes "/usr/local/sbin/lunafold-host-$name"; then
      tell_owner 'not known: whether it starts again'
    else
      while see && { ! is_quiet || is_installing; }; do
        read -r up _ < /proc/uptime
        if [ -e "$home/gpu.asked" ]; then return; fi
        if [ "${up%%.*}" -gt "$gpuNewServerMaxS" ]; then break; fi
        pause "$gpuQuietEveryS"
      done
      gpu look || return
      case $state in
        restart) tell restart '' "$restart" "$line" ;;
        unavailable) not_ready ;;
        *) more=1 ;;
      esac
    fi
  else
    tell restart '' owner "$line"
  fi
}

# Whether the unit may run a setup now. False when it must not, or not yet.
may_try() {
  last=0 cuts=0 since=''
  read -r last cuts since 2> /dev/null < "$home/gpu.tried"
  if [ -n "$asked$after_restart" ]; then
    cuts=0
    return 0
  fi
  if [ "$cuts" -ge "$gpuTriesMax" ]; then
    tell unavailable install_failed '' "Installing what the GPU on $server needs stopped: it was cut off $cuts times."
    take_away "$maker"
    return 1
  fi
  # What was cut off goes on at once, a start of the server is a new chance, and where nothing is missing it is soon done.
  if [ "$cuts" != 0 ] || [ "$was" = setting_up ] || [ "$since" != "$boot" ] || [ "$state:$needs" = found: ]; then return 0; fi
  waits=$((last + gpuUnitMinGapMs / 1000 - $(date +%s)))
  if [ "$waits" -le 0 ] || [ "$waits" -gt $((gpuUnitMinGapMs / 1000)) ]; then return 0; fi
  case $was:$state in
    unavailable:*) ;; # what the last setup said still holds
    *:unavailable)
      not_ready
      return 1
      ;;
    *) tell setting_up '' '' "$line" ;;
  esac
  later "$waits"
  return 1
}

once() {
  asked='' after_restart='' worked='' waited='' broken='' small=''
  if [ -e "$home/gpu.asked" ]; then
    rm -f "$home/gpu.asked" "$home/gpu.failed" || exit 1
    asked=1
  fi
  rescue
  find_server
  was=$(reported state)
  case $was:$(reported boot):$(reported reason) in
    ready:"$boot":*) worked=1 ;;
    restart:"$boot":lost) worked=1 waited=1 ;;
    unavailable:"$boot":*) waited=1 ;;
    restart:"$boot":* | restarting:"$boot":*) ;;
    restart:* | restarting:*) after_restart=1 ;;
  esac
  gpu look || exit 1
  if [ "$state" = none ]; then
    no_card
    return
  fi
  if is_off; then
    rm -f "$home/gpu.mode"
    tell off turned_off '' "Found on $server: $(cards). Lunafold leaves it alone, as you asked."
    take_away ''
    return
  fi
  see
  if [ -z "$status" ]; then return; fi # an install is at work, and asks later, or somebody took Lunafold away
  if [ "$state:$needs:$card" = "found::$maker" ]; then
    if works; then
      ready_already
      # An install.sh that did not know `shm-size` made it.
      if [ "$shared" = 67108864 ] && [ -n "$mode" ]; then small=1 && with_card; fi
      return
    fi
    broken=1
  fi
  if ! is_agreed; then
    case $state:$needs in
      found:*driver*)
        tell off not_agreed '' "$line"
        take_away "$maker"
        return
        ;;
      found:*) ;;
      *)
        not_ready
        return
        ;;
    esac
  fi
  if [ "$state" = restart ] && [ -z "$asked$after_restart" ]; then # it still waits for one, or that one did not come
    tell_restart
    return
  fi
  may_try || return
  if [ "$state" != unavailable ]; then tell setting_up '' '' "$line"; fi
  echo "$(date +%s) $((cuts + 1)) $boot" > "$home/gpu.tried"
  see
  gpu setup --image "${image:-none}" || {
    state=unavailable reason=install_failed line="Installing what the GPU on $server needs stopped: gpu.sh gave no answer."
  }
  if [ "$reason" = docker_missing ]; then rm -f "$home/gpu.tried"; else echo "$(date +%s) 0 $boot" > "$home/gpu.tried"; fi
  rescue
  case $state in
    none) no_card ;;
    ready) with_card ;;
    *) not_ready ;;
  esac
}

no_card() {
  rm -f "$home/gpu.mode" "$home/gpu.state" "$home/control/gpu"
  take_away ''
}

# The card works in a container, so Lunafold's gets it.
with_card() {
  ready=$line failed=0 why=''
  read -r failed why 2> /dev/null < "$home/gpu.failed"
  if [ "${failed:-0}" -lt "$gpuTriesMax" ]; then
    echo "$maker $mode" > "$home/gpu.mode"
    see
    if [ "$card" != "$maker" ] || [ -n "$broken" ]; then
      tell setting_up waits_for_quiet '' "The GPU on $server works: $(cards). Sessions get it as soon as nothing runs there."
    fi
    give "$mode"
    case $? in
      0)
        if works; then
          rm -f "$home/gpu.failed"
          tell ready "$reason" '' "$ready"
          return
        fi
        answer=$(printf '%s\n' "$heard" | sed -n 's/^detail=//p')
        ;;
      1) ;;
      *) return ;;
    esac
    # Docker says the container's number before it says why it did not start it.
    why=$(clean "$(printf '%s\n' "$answer" | sed -n -e '/^[0-9a-f]\{64\}$/d' -e 's/^docker: //' -e 's/^Error response from daemon: //' -e '/./{p;q;}')")
    echo "$((${failed:-0} + 1)) $why" > "$home/gpu.failed"
    write_words '' # what makes the container again next time leaves the card out
  fi
  rm -f "$home/gpu.mode"
  take_away ''
  tell unavailable start_failed '' "Lunafold did not start on $server with the GPU, so it runs without it: $why."
  # Once can be Docker's own trouble of that moment.
  if [ "${failed:-0}" = 0 ]; then later $((gpuUnitMinGapMs / 1000)); fi
}

# --- The helper's question -------------------------------------------------------------------------------------------

# idle|any [REASON...]. It has little time: the helper answers the runner within hostAnswerMs. The owner's own restart is
# held back only by a kernel that is not whole.
restarts() {
  when=${1:-idle}
  [ "$#" = 0 ] || shift
  case $when:$(reported boot):$(reported state):$(reported restart)$(reported reason) in
    any:"$boot":restart:* | any:"$boot":unavailable:next_kernel_incomplete | idle:"$boot":restart:now) ;;
    idle:"$boot":restarting:) [ "$#" != 0 ] || return 1 ;; # it comes no more, although this said yes
    any:*) return 0 ;;
    *) return 1 ;;
  esac
  maker=$(reported maker) model=$(reported card) count=$(reported count) memory=$(reported memory_mb)
  driver=$(reported driver) cuda=$(reported cuda) server=$(reported server) look_waits=$gpuLookAgainTimeoutS seen=''
  if [ "$#" != 0 ]; then
    case " $* " in *' shutdown_lock '*) seen='package job' ;; *) seen='not known: what runs there' ;; esac
  elif ! gpu look; then
    seen='not known: what runs there'
  elif [ "$reason" = next_kernel_incomplete ]; then
    tell "$state" "$reason" '' "$line"
    return 1
  elif [ "$state" != restart ]; then
    seen='not known: what runs there'
  elif [ "$restart" != now ]; then
    seen=$(of seen)
  elif is_installing; then
    seen='package job'
  elif ! systemctl is-enabled --quiet docker.service || ! systemctl is-enabled --quiet "$unit"; then
    seen='not known: whether it starts again'
  fi
  [ "$when" = idle ] || return 0
  if [ -n "$seen" ]; then
    tell_owner "$seen"
    return 1
  fi
  : > "$home/gpu.restarted"
  tell restarting '' '' "$line"
}

case $verb in
  run)
    trap stopped TERM
    rm -f "$home/gpu.said" # of a run that was cut off
    late=''
    while :; do
      more=''
      once
      [ -n "$more" ] || [ -e "$home/gpu.asked" ] || break
    done
    exit 0
    ;;
  restarts)
    shift 3
    restarts "$@"
    exit
    ;;
esac
