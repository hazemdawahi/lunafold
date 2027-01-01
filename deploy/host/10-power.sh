#!/bin/sh
# The host piece "power" (contracts/power.md §6.4): install.sh runs it as root on the server, out of the image
# (contracts/machine.md §6.9). It asks the image where this server runs, puts Lunafold's helper here, which powers the
# server off when the container asks for it, and at home arms the network card, so that a packet can start the server.
set -u
umask 077
LC_ALL=C
export LC_ALL
hostPieceDockerTimeoutS=120

verb=${1:-} name='' image='' at_home=''
while [ "$#" -gt 1 ]; do
  shift
  case $1 in
    --name) name=${2:-} ;;
    --image) image=${2:-} ;;
    --at-home) at_home=--at-home ;;
  esac
done
case $name in '' | [!a-z0-9]* | *[!a-z0-9_-]*) exit 2 ;; esac

home=/var/lib/lunafold/$name
unit=lunafold-host-$name
script=/usr/local/sbin/$unit
units=/etc/systemd/system
links=/etc/systemd/network
link=$links/00-lunafold-$name.link

# Whether this version has it (contracts/launch.md): only in a test.
is_awake() {
  [ "${LUNAFOLD_TEST_HOOKS:-}" = 1 ] || return 1
  case ",${LUNAFOLD_AWAKE:-}," in *,all,* | *,power,*) return 0 ;; esac
  return 1
}

has_systemd() { [ -d /run/systemd/system ] && command -v systemctl > /dev/null; }

# A folder that is root's own, and that nobody else can enter.
folder() {
  [ -d "$1" ] || mkdir -p "$1" || return 1
  # shellcheck disable=SC3067 # -O, "mine", is not in POSIX, but every sh of a Linux server has it
  [ ! -L "$1" ] && [ -O "$1" ] && chmod 0700 "$1"
}

# Asks lunafold in the image. The label is for install.sh, which takes away what a run that was cut off left behind.
ask() { timeout "$hostPieceDockerTimeoutS" docker run --rm --label "lunafold.piece=$name" --entrypoint lunafold "$@"; }

helper_off() {
  if has_systemd; then
    systemctl disable --now "$unit.path"
    systemctl stop "$unit.service"
  fi
  rm -f "$units/paths.target.wants/$unit.path"
  for file in "$units/$unit.path" "$units/$unit.service" "$script"; do rm -f "$file" "$file.new"; done
  if has_systemd; then
    systemctl daemon-reload
    systemctl reset-failed "$unit.path" "$unit.service"
  fi
  rm -rf "$home/control" "$home/request" "$home/result"
} > /dev/null 2>&1

# KIND FILE MODE: writes a file of the helper beside its place and renames it.
put() {
  ask --network none "$image" runner helper "$1" --name "$name" --poweroff "$poweroff" --restart "$restart" > "$2.new" &&
    [ -s "$2.new" ] && chmod "$3" "$2.new" && mv -f "$2.new" "$2"
}

helper_on() {
  has_systemd && folder "$home/control" || return 1
  [ -d "${script%/*}" ] || mkdir -m 0755 "${script%/*}" || return 1
  put script "$script" 0755 && put service "$units/$unit.service" 0644 && put path "$units/$unit.path" 0644 || return 1
  systemctl daemon-reload && systemctl enable --quiet "$unit.path" && systemctl restart "$unit.path" &&
    systemctl is-active --quiet "$unit.path"
}

# Docker's socket starts nothing at a boot, so its service has to. One that the owner masked stays so.
docker_at_boot() {
  has_systemd || return 0
  for service in containerd docker; do
    case $(systemctl is-enabled "$service.service" 2> /dev/null) in
      disabled | enabled-runtime) systemctl enable --quiet "$service.service" && : > "$home/docker" ;;
    esac
  done
  if [ "$(systemctl is-enabled docker.service 2> /dev/null)" = enabled ]; then echo --docker-at-boot; fi
}

# Sets facts, poweroff, restart, and of a server at home card, mac and wake.
look() {
  # shellcheck disable=SC2086 # each is one word or nothing
  said=$(ask --network host --cap-add NET_ADMIN "$image" runner facts --env $at_boot $at_home) || return 1
  facts=$(printf '%s\n' "$said" | sed -n 's/^LUNAFOLD_HOST_FACTS=//p')
  poweroff=$(printf '%s\n' "$said" | sed -n 's/^LUNAFOLD_HOST_POWEROFF=//p')
  [ -n "$facts" ] && [ -n "$poweroff" ] || return 1
  case $((${#facts} % 4)) in 2) end='==' ;; 3) end='=' ;; *) end='' ;; esac
  json=$(printf '%s%s' "$facts" "$end" | tr '_-' '/+' | base64 -d) || return 1
  case $json in *'"comesBack":true'*) restart=yes ;; *) restart=no ;; esac
  card=$(printf '%s\n' "$json" | sed -n 's/.*"card":{"name":"\([A-Za-z0-9][A-Za-z0-9._-]*\)","mac":"[0-9a-f:]*".*/\1/p')
  mac=$(printf '%s\n' "$json" | sed -n 's/.*"card":{"name":"[^"]*","mac":"\([0-9a-f:]*\)".*/\1/p')
  wake=$(printf '%s\n' "$json" | sed -n 's/.*"card":{.*"wake":"\([a-z]*\)".*/\1/p')
}

# What systemd-udevd would do with the card now: its .link file, and the name that the card gets.
udev_says() { udevadm test-builtin net_setup_link "/sys/class/net/$card" 2> /dev/null | sed -n "s/^.*$1=//p" | tail -n 1; }

# Arms the card for each later boot. A card gets one .link file only, so this one takes over the settings of the file that
# applies now: without them the card could have another name after the next boot, and the server no network.
keep_awake() {
  command -v udevadm > /dev/null || return 1
  now=$(udev_says ID_NET_LINK_FILE) was=$(udev_says ID_NET_NAME)
  if [ "$now" = "$link" ] && grep -qx "MACAddress=$mac" "$link"; then return 0; fi
  [ -f "$now" ] && [ "$now" != "$link" ] || return 1
  # Settings that stand somewhere else, or that not everybody may read, are not copied.
  if grep -qi '^[[:space:]]*WakeOnLanPassword' "$now"; then return 1; fi
  for part in /etc /run /usr/local/lib /usr/lib /lib; do
    if [ -e "$part/systemd/network/${now##*/}.d" ]; then return 1; fi
  done
  [ -d "$links" ] || mkdir -m 0755 "$links" || return 1
  # Type=ether leaves out a bridge or a VLAN on the card, which has the same address.
  awk -v mac="$mac" -v from="$now" '
    BEGIN { print "# Written by Lunafold (contracts/power.md, section 6.4): " from " with the card armed to wake this server."
      print "[Match]\nMACAddress=" mac "\nType=ether\n" }
    /^[ \t]*[#;]/ { next }
    /^[ \t]*\[/ { match_part = /^[ \t]*\[Match\]/; if (match_part) next; print
      if (/^[ \t]*\[Link\]/ && !done) { print "WakeOnLan=magic"; done = 1 }
      next }
    match_part || /^[ \t]*WakeOnLan[ \t]*=/ { next }
    { print }
    END { if (!done) print "[Link]\nWakeOnLan=magic" }' "$now" > "$link.new" &&
    chmod 0644 "$link.new" && mv -f "$link.new" "$link"
  if [ "$(udev_says ID_NET_LINK_FILE)" = "$link" ] && [ "$(udev_says ID_NET_NAME)" = "$was" ]; then
    udevadm control --reload
  else
    rm -f "$link" "$link.new"
  fi
}

# While it sleeps nothing of it comes here, and what an earlier version put here goes. Only then: a container that stays has
# the control folder mounted, and the piece of the graphics card uses it too.
if [ "$verb" = before ] && ! is_awake; then
  [ -e "$script" ] || [ -e "$units/$unit.path" ] || [ -e "$link" ] || [ -e "$home/facts" ] || exit 0
  verb=remove
fi

case $verb in
  before)
    [ -n "$image" ] && folder "$home" || exit 1
    at_boot=$(docker_at_boot)
    look || exit 1
    if [ -n "$at_home" ] && [ -n "$card" ]; then
      if [ "$wake" = no ]; then
        # Said once.
        [ -e "$home/told" ] || echo 'say The network card of this server cannot wake it, so Lunafold cannot start it once it is off.'
        : > "$home/told"
      else
        # In this order: when it is asked, udevadm can give the card the settings of the old file once more.
        keep_awake
        if command -v ethtool > /dev/null; then ethtool -s "$card" wol g; fi
        [ "$wake" = on ] || look || exit 1
      fi
    fi
    if helper_on; then
      echo "volume $home/control:/run/lunafold-host"
      if [ "$restart" = yes ]; then echo 'env LUNAFOLD_HOST_RESTART=yes'; fi
    else
      helper_off
      poweroff=no
    fi
    # Facts that are the same keep their time, so that an install that changes nothing leaves the container as it is.
    bare=$(printf '%s\n' "$json" | sed 's/"at":[0-9]*//')
    if [ "$(sed 1d "$home/facts" 2> /dev/null)" = "$bare" ]; then
      facts=$(head -n 1 "$home/facts")
    else
      printf '%s\n' "$facts" "$bare" > "$home/facts"
    fi
    echo "env LUNAFOLD_HOST_FACTS=$facts"
    echo "env LUNAFOLD_HOST_POWEROFF=$poweroff"
    ;;
  after) ;;
  remove)
    helper_off
    if [ -e "$link" ] || [ -e "$link.new" ]; then
      rm -f "$link" "$link.new"
      if command -v udevadm > /dev/null; then udevadm control --reload; fi
    fi
    # It stays so: something else of the owner's may count on it by now.
    if [ -e "$home/docker" ]; then echo 'say Docker still starts with this server, as Lunafold set it up.'; fi
    rm -f "$home/told" "$home/docker" "$home/facts"
    ;;
  *) exit 2 ;;
esac
exit 0
