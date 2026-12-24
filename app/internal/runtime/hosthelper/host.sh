#!/bin/sh
# Lunafold's helper on this server, for the container @NAME@ (contracts/power.md, section 6, in the repository
# github.com/hazemdawahi/lunafold). It does three things and nothing else: it says whether something keeps this server
# busy, it powers the server off, but never when the line "allow_poweroff=" below says no, and it restarts the server, but
# only when "allow_restart=" says yes. "wakes:" and a network card stand there for a server at home: it goes down only
# while that card is armed to wake it. systemd starts this script when a request lies in the container's folder, which
# only root can enter. What it did: journalctl -t lunafold
set -u
LC_ALL=C
export LC_ALL
name=@NAME@
allow_poweroff=@POWEROFF@
allow_restart=@RESTART@
home=/var/lib/lunafold/$name

# Moved out of the container's folder, a request runs once and nobody can change it any more. No request: the runner
# took it back. (The pause is for a disk that takes no change: systemd starts this again while the request is there.)
rm -rf -- "$home/request" "$home/result"
mv -T -- "$home/control/request" "$home/request" || { sleep 1; exit 0; }
line=''
# shellcheck disable=SC3067 # -O, "mine", is not in POSIX, but every sh of a Linux server has it
if [ -f "$home/request" ] && [ ! -L "$home/request" ] && [ -O "$home/request" ]; then
  line=$(head -c 128 "$home/request" | head -n 1)
fi
rm -rf -- "$home/request"
if ! printf '%s\n' "$line" | grep -Eqx '(check|poweroff|restart) [1-9][0-9]{0,11} [A-Za-z0-9_-]{1,40} (idle|any)'; then
  echo "ignored something that is not a request of root's"
  exit 0
fi
# shellcheck disable=SC2086 # four plain words, as just checked
set -- $line
# "any" is the owner's own word; "idle" is for a server that has nothing else to do.
verb=$1 at=$2 id=$3 when=$4

# The runner waits a little longer than this for its answer. Once it has given up, nothing may happen any more.
fresh() {
  age=$(($(date +%s) - at))
  [ "$age" -ge 0 ] && [ "$age" -le @MAX_AGE_S@ ]
}
if ! fresh; then
  echo "ignored request $id: its age is $age s"
  exit 0
fi

# Written where only this server's root can reach and then moved: a link at its place is replaced, never followed.
answer() {
  echo "$verb $when: $*"
  echo "$*" > "$home/result" && mv -fT -- "$home/result" "$home/control/result"
}
case $verb:$allow_poweroff:$allow_restart in
  poweroff:no:* | restart:*:no)
    answer refused "$id"
    exit 0
    ;;
esac

busy=''
add() { case "$busy " in *" $1 "*) ;; *) busy="$busy $1" ;; esac; }
failed() {
  echo "request $id: $1 failed, so this server counts as busy"
  add check_failed
}
# numbers TEXT LIMIT REASON CHECK: whole numbers, one a line. One of them above the limit is a reason.
numbers() {
  case $(printf '%s\n' "$1" | awk -v max="$2" '!/^[0-9]+$/ { bad = 1 } $1 > max { over = 1 }
    END { print bad ? "bad" : over ? "over" : "fine" }') in
    fine) ;;
    over) add "$3" ;;
    *) failed "$4" ;;
  esac
}

if [ "$when" = idle ]; then
  # Logins, and programs they left running. A display manager's own session and the manager of a user's services are no
  # logins. Without logind: who.
  if list=$(loginctl list-sessions --no-legend 2> /dev/null); then
    for session in $(printf '%s\n' "$list" | awk '{ print $1 }'); do
      case $(loginctl show-session "$session" -p Class 2> /dev/null) in
        Class=greeter | Class=manager*) ;;
        *) add login_session ;;
      esac
    done
  elif list=$(who 2> /dev/null); then
    [ -z "$list" ] || add login_session
  else
    failed "the check for logins"
  fi

  if list=$(docker ps --format '{{.Names}}' 2> /dev/null); then
    for container in $list; do [ "$container" = "$name" ] || add other_container; done
  else
    failed "the check for containers"
  fi
  # Virtual machines, however quiet: of libvirt, Proxmox, VirtualBox and VMware. A name here has at most 15 characters.
  if cat /proc/[0-9]*/comm 2> /dev/null | grep -Eqx 'qemu-(system-.*|kvm)|kvm|VBoxHeadless|VirtualBoxVM|vmware-vmx'; then
    add virtual_machine
  fi

  # The load averages of 1 and of 15 minutes, in hundredths.
  numbers "$(awk '{ print $1; print $3 }' /proc/loadavg 2> /dev/null | tr -d .)" $((@BUSY_LOAD_HUNDREDTHS@ - 1)) \
    cpu_load "the check of the load"

  if command -v nvidia-smi > /dev/null; then
    use=$(nvidia-smi --query-gpu=utilization.gpu --format=csv,noheader,nounits 2> /dev/null) || use=failed
    numbers "$use" @BUSY_GPU_PERCENT@ gpu_use "the check of the NVIDIA GPU"
  fi
  # AMD's cards. One that sleeps does nothing, and gives no number.
  for card in /sys/class/drm/card*/device; do
    [ -e "$card/gpu_busy_percent" ] || continue
    [ "$(cat "$card/power/runtime_status" 2> /dev/null)" = suspended ] && continue
    numbers "$(cat "$card/gpu_busy_percent" 2> /dev/null)" @BUSY_GPU_PERCENT@ gpu_use "the check of the AMD GPU"
  done
fi

# What comes now also stops the owner's own power-off, because the server might not start again.
# apt, and rpm with its systemd plugin, hold systemd's shutdown lock while they install. (Before version 257 systemd lets
# root pass by it.)
case $(loginctl show-session -p BlockInhibited 2> /dev/null) in *shutdown*) add shutdown_lock ;; esac
# At home only a packet to the network card starts it, and a boot can take the card's setting back. "g" is that packet;
# without ethtool the kernel says only whether the card may wake the server at all. A restart needs no packet.
case $verb:$allow_poweroff in
  restart:*) ;;
  *:wakes:*)
    card=${allow_poweroff#wakes:}
    if command -v ethtool > /dev/null; then
      ethtool "$card" 2> /dev/null | grep -Eq '^[[:space:]]*Wake-on: [a-z]*g'
    else
      [ "$(cat "/sys/class/net/$card/device/power/wakeup" 2> /dev/null)" = enabled ]
    fi || add wake_off
    ;;
esac

fresh || failed "an answer in time"
if [ -n "$busy" ]; then
  # shellcheck disable=SC2086 # one word for each reason
  answer busy "$id" $busy
elif [ "$verb" = check ]; then
  answer idle "$id"
elif [ "$verb" = restart ]; then
  if answer restarting "$id"; then exec systemctl reboot; fi
elif answer off "$id"; then
  exec systemctl poweroff
fi
