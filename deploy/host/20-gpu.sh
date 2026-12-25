#!/bin/sh
# The host piece "graphics card" (contracts/machine.md §7.9): install.sh runs it as root on the server, out of the image
# (contracts/machine.md §6.9). It never waits for a setup: Lunafold's container starts first, and a unit of root's sets
# the card up after it (gpu-unit.sh, whose functions are used here too). An update keeps a card that works.
set -u
verb=${1:-} name='' said_yes='' said_no=''
while [ "$#" -gt 1 ]; do
  shift
  case $1 in
    --name) name=${2:-} ;;
    --gpu) said_yes=1 ;;
    --no-gpu) said_no=1 ;;
  esac
done
case $verb in before | after | remove) ;; *) exit 2 ;; esac
# The folder of a container with this name is the one where gpu.sh keeps what it did.
[ "$name" != gpu ] || exit 0
set -- "$verb" --name "$name"
# shellcheck source=deploy/host/gpu-unit.sh
. "${0%/*}/gpu-unit.sh"

units=/etc/systemd/system

has_systemd() { [ -d /run/systemd/system ] && command -v systemctl > /dev/null; }

# TEXT: for the owner, in lines as long as install.sh takes them.
say() { printf '%s\n' "$1" | fold -s -w 200 | sed -e 's/ *$//' -e 's/^/say /'; }

# The unit is no oneshot: the server's start would wait for its end. A start that comes while it runs is dropped, so the
# last line looks once more whether an install asked for it. A stop ends only the script, which lets dpkg finish; a server
# whose card is dead has to go down all the same.
unit_text() {
  cat << EOF
# Written by Lunafold (contracts/machine.md, section 7.9, in the repository github.com/hazemdawahi/lunafold).
[Unit]
Description=Graphics card for the Lunafold container $name
After=docker.service

[Service]
Type=simple
ExecStart=/bin/sh $home/pieces/gpu-unit.sh run --name $name
ExecStopPost=-/bin/sh -c '[ "\$\$EXIT_STATUS" != 0 ] || [ ! -e $home/gpu.asked ] || exec systemctl start --no-block $unit'
KillMode=process
TimeoutStopSec=$((hostPieceTimeoutS + 30))
SyslogIdentifier=lunafold

[Install]
WantedBy=multi-user.target docker.service
EOF
}

unit_on() {
  if [ "$(unit_text)" != "$(cat "$units/$unit" 2> /dev/null)" ]; then
    unit_text > "$units/$unit.new" && chmod 0644 "$units/$unit.new" && mv -f "$units/$unit.new" "$units/$unit" || return 1
    systemctl daemon-reload
  fi
  systemctl enable --quiet "$unit"
}

# A login that the install came through is no other work on the server. sudo keeps its control group.
keep_login() {
  login=$(sed -n 's/.*session-\([A-Za-z0-9]*\)\.scope.*/\1/p' /proc/self/cgroup 2> /dev/null | head -n 1)
  if [ -n "$login" ]; then echo "$login $boot" > "$home/gpu.login"; else rm -f "${home:?}/gpu.login"; fi
}

# Nobody has to say yes at a terminal of the server: the line stands there.
at_a_terminal() { (: < /dev/tty) 2> /dev/null; }

case $verb in
  before)
    # The new container's name for the server is not known yet: `after` puts it in.
    server=NAME-OF-THE-SERVER
    has_systemd && gpu look || exit 0
    [ "$state" != none ] || [ -e "$units/$unit" ] || exit 0
    [ -d "$home/control" ] || mkdir "$home/control" || exit 1
    printf '%s\n' "$said" > "$home/gpu.look"
    # A unit that is just making the container again comes to its end first. Then it leaves it alone until `after`.
    lock
    echo "$(date +%s) $boot" > "$home/gpu.hold"
    unlock
    echo "volume $home/control:/run/lunafold-host"
    if [ -n "$said_no" ] || [ "$state:$needs" != found: ]; then exit 0; fi
    was='' mode=''
    read -r was mode _ 2> /dev/null < "$home/gpu.mode"
    if [ "$was" = "$maker" ]; then lines "$mode"; fi
    ;;
  after)
    has_systemd && find_server || exit 0
    # A slow card is looked at once for each install.
    said=$(sed "s/NAME-OF-THE-SERVER/$server/g" "$home/gpu.look" 2> /dev/null)
    rm -f "${home:?}/gpu.look"
    hear || gpu look || exit 0
    if [ "$state" = none ] && [ ! -e "$units/$unit" ]; then
      rm -f "${home:?}/gpu.hold"
      exit 0
    fi
    unit_on || exit 1
    keep_login
    see
    if [ -n "$said_no" ]; then
      rm -f "${home:?}/gpu.agreed"
    elif [ "$state" != none ] && [ "$state:$needs:$card" != "found::$maker" ]; then
      say "$line"
      case $needs in
        *driver*)
          if [ -z "$said_yes" ] && ! is_agreed; then
            if at_a_terminal; then : > "$home/gpu.agreed"; else say 'Nothing is installed for it without your yes: --gpu says it.'; fi
          fi
          ;;
      esac
    fi
    : > "$home/gpu.asked"
    rm -f "${home:?}/gpu.hold"
    systemctl start --no-block "$unit"
    ;;
  remove)
    if has_systemd; then
      systemctl disable "$unit"
      systemctl stop --no-block "$unit" "${unit%.service}-later.timer"
    fi > /dev/null 2>&1
    # The container is not made again after this.
    if [ -d "$home" ]; then lock; fi
    for file in "$unit" "$unit.new" "multi-user.target.wants/$unit" "docker.service.wants/$unit"; do
      rm -f "${units:?}/${file:?}"
    done
    rm -f "${home:?}"/gpu.* "${home:?}/control/gpu"
    if has_systemd; then systemctl daemon-reload; fi
    # A driver stays: other programs may count on it by now.
    if [ -s /var/lib/lunafold/gpu/changes.txt ]; then
      say "What Lunafold installed for this server's GPU stays. How to take it away: /var/lib/lunafold/gpu/changes.txt"
    fi
    ;;
esac
exit 0
