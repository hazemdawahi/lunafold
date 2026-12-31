#!/bin/sh
# Finds the GPU of a server, sets up what is missing and proves it with a small run in a container. The contract is
# contracts/machine.md, section 7.
#
#   sh gpu.sh look [--server NAME] [--container NAME] [--login ID]
#       any user; changes nothing and says what setup would do
#   sh gpu.sh setup --image REF [--check FILE] [--server NAME] [--container NAME] [--login ID]
#       root; safe to run again at any time, because it goes on from what the server shows
#
# It asks nothing. At the end it prints key=value lines, and gpu_line is the one line for the owner. The exit status is
# 0 whatever the GPU does, and 2 for wrong arguments. It never restarts the server or Docker. What it changed, and how
# to undo it, is in /var/lib/lunafold/gpu/changes.txt.
#
# shellcheck disable=SC2016 # ${...} and $(ARCH) in single quotes are words of dpkg and apt

set -u
umask 022
LC_ALL=C DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
export LC_ALL DEBIAN_FRONTEND NEEDRESTART_SUSPEND
PATH=$PATH:/usr/sbin:/sbin:/usr/lib/wsl/lib

# The numbers of contracts/config.md, section 9.
gpuDriverBranches='580 620'
gpuPciIdMin=7680
gpuFabricMinCount=8
gpuToolkitVersion=1.20.3-1
gpuDiskMinMb=2048
gpuBootDiskMinMb=300
gpuAptLockWaitS=1800
gpuQueryTimeoutS=60
gpuDockerWaitS=60
gpuCheckTimeoutS=120
gpuNewServerMaxS=3600
gpuTextMaxChars=160

R=${LUNAFOLD_TEST_ROOT:-} # tests only: a folder that stands in for /
own=$R/var/lib/lunafold/gpu
NL='
'

gpu_maker='' gpu_card='' gpu_count='' gpu_memory_mb='' gpu_driver='' gpu_cuda='' gpu_needs='' gpu_mode='' gpu_kernel=''
gpu_restart='' gpu_seen='' busy='' cut='' kernel='' coming='' brings='' unasked=''

# --- Helpers --------------------------------------------------------------------------------------------------------

have() { command -v "$1" > /dev/null 2>&1; }

# One line of progress. In a subshell: a reader that is gone (a lost connection) must not end a setup.
say() { (printf 'gpu.sh: %s\n' "$1") >&2 || :; }

now() { date -u '+%Y-%m-%d %H:%M UTC'; }

# Text that the server or a tool gave, on one line and without a character that means something to a shell.
clean() {
  printf '%s' "$1" | tr '\t\n\r' ' ' | tr -cd 'A-Za-z0-9 ._()/+:-' | tr -s ' ' | sed 's/^ //' |
    cut -c "1-$gpuTextMaxChars" | sed 's/ $//'
}

number() { printf '%s' "$1" | tr -cd 0-9 | sed 's/^0*\([0-9]\)/\1/' | cut -c 1-15; }

# The telling line of what a tool said: dpkg's error with the reason below it, a failed download, an error of apt or
# nvidia-ctk, else the first line.
words() {
  telling=$(printf '%s\n' "$1" | sed -n '/^dpkg: error processing/{N;p;q;}')
  for pattern in '^[EW]: Failed to fetch' '^E: ' 'level=error msg=' .; do
    [ -n "$telling" ] || telling=$(printf '%s\n' "$1" | grep "$pattern" | head -n 1)
  done
  telling=${telling#[EW]: }
  telling=$(clean "${telling##*level=error msg=}")
  printf '%s\n' "${telling%.}"
}

# SECONDS COMMAND...: ends a command that hangs, and kills it a second later. The status is then 124 or 137.
limit() { timeout -k 1 "$@"; }

# COMMAND...: once a second for as long as its status is 1, for at most gpuDockerWaitS. True when it was 0 in the end.
wait_for() {
  tries=0
  while :; do
    "$@"
    case $? in 0) return 0 ;; 1) ;; *) return 1 ;; esac
    [ "$tries" -lt "$gpuDockerWaitS" ] || return 1
    sleep 1
    tries=$((tries + 1))
  done
}

# Whether this version installs a driver or the toolkit, or changes Docker's settings (contracts/launch.md): only in a test. A
# card that works in containers already needs none of it.
driver_awake() {
  [ "${LUNAFOLD_TEST_HOOKS:-}" = 1 ] || return 1
  case ",${LUNAFOLD_AWAKE:-}," in *,all,* | *,gpu_driver,*) return 0 ;; esac
  return 1
}

# --- The end: one state and its line --------------------------------------------------------------------------------

# STATE [REASON [DETAIL]]: every run ends here.
finish() {
  trap - EXIT
  gpu_state=$1 gpu_reason=${2-} gpu_detail=${3-}
  if [ -n "$gpu_maker" ] && [ "$gpu_reason" != in_container ]; then
    gpu_kernel=$(clean "$(next_kernel)")
    [ "$gpu_kernel" != "$running" ] || [ "$gpu_reason" = next_kernel_incomplete ] || gpu_kernel=''
  fi
  [ -z "$unasked" ] || [ "$gpu_state" = restart ] || forget_restart
  printf 'gpu_state=%s\ngpu_reason=%s\ngpu_maker=%s\ngpu_card=%s\ngpu_count=%s\ngpu_memory_mb=%s\ngpu_driver=%s\n' \
    "$gpu_state" "$gpu_reason" "$gpu_maker" "$gpu_card" "$gpu_count" "$gpu_memory_mb" "$gpu_driver"
  printf 'gpu_cuda=%s\ngpu_needs=%s\ngpu_mode=%s\ngpu_kernel=%s\ngpu_restart=%s\ngpu_seen=%s\ngpu_detail=%s\n' \
    "$gpu_cuda" "$gpu_needs" "$gpu_mode" "$gpu_kernel" "$gpu_restart" "$gpu_seen" "$gpu_detail"
  printf 'gpu_line=%s\n' "$(line)"
  exit 0
}

# Ubuntu asks for a restart of the server after a driver's module too, not only after a new kernel, and some servers
# then restart by themselves at night. A request for the kernel that runs already goes again, and so does one for a
# kernel that must not start. What another package asks for stays. In a request, linux-base stands for any kernel.
forget_restart() {
  request=$R/var/run/reboot-required useless=$running
  if [ "$gpu_reason" = next_kernel_incomplete ]; then useless='.*'; elif [ -n "$kernel" ]; then return; fi
  grep -qsvx -e "linux-image-$useless" -e linux-base "$request.pkgs" || rm -f "$request" "$request.pkgs"
}

# The line of the outcome. The table has the words of machine.md 7.2 behind a state or a reason; no value that is filled
# in has a character that sed would take for its own.
line() {
  key=${gpu_reason:-$gpu_state}
  case $key:$gpu_needs in
    found:driver*) key=found_driver ;;
    found:toolkit) if driver_awake; then key=found_toolkit; fi ;;
  esac
  case $key in restart) key=restart_$gpu_restart ;; in_use) key=ready ;; esac
  cards=$gpu_card each='' and='' runs=''
  if [ "${gpu_count:-1}" -gt 1 ]; then cards="$gpu_count x $gpu_card" each=' each'; fi
  if [ "$gpu_needs" = 'driver toolkit' ]; then and=" and NVIDIA's Container Toolkit"; fi
  if [ -n "$gpu_cuda" ]; then runs=", driver $gpu_driver, runs CUDA $gpu_cuda and older"; fi
  if [ "$key" = system_unsupported ] && ! driver_awake; then
    echo "Found on $server: $cards, without a driver that works. Lunafold uses a card once its driver works, and this version installs none."
    return
  fi
  if [ "$key" = toolkit_unsupported ] && ! driver_awake; then
    echo "Found on $server: $cards. Its driver works, but containers cannot use it yet, and this version changes nothing for that. NVIDIA's guide does: https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html"
    return
  fi
  sed -n "s|^$key: ||p" << 'LINES' | sed -e "s|{name}|$server|g" -e "s|{card}|$cards|" -e "s|{toolkit}|$and|" \
    -e "s|{memory}|${gpu_memory_mb:+, $(((gpu_memory_mb + 1023) / 1024)) GB$each}|" -e "s|{runs}|$runs|" \
    -e "s|{busy}|${busy:+ Other programs use it now.}|" -e "s|{seen}|$gpu_seen|" -e "s|{kernel}|$gpu_kernel|" \
    -e "s|{detail}|$gpu_detail|"
none: {name} has no NVIDIA or AMD GPU.
found_driver: Found on {name}: {card}. Lunafold installs NVIDIA's driver from Ubuntu{toolkit}, with a newer Ubuntu kernel and one restart if the driver needs them. Using NVIDIA's driver means you accept NVIDIA's license for it.
found_toolkit: Found on {name}: {card}. Its driver works. Lunafold adds NVIDIA's Container Toolkit, so that containers can use it.
found: Found on {name}: {card}. Its driver works. Lunafold tries it in a container.
ready: The GPU on {name} is ready: {card}{memory}{runs}.{busy}
restart_now: NVIDIA's driver is installed on {name} and starts with a restart. {name} is new and nothing else runs there, so Lunafold can restart it now.
restart_owner: NVIDIA's driver is installed on {name} and starts at its next restart. Lunafold does not restart a server in use ({seen}). When it suits you, on {name}: sudo reboot
needs_root: Setting up the GPU on {name} needs root: run it as root or with sudo.
in_container: Found on {name}: {card}. {name} runs inside another system, and a GPU's driver belongs on that one.
system_unsupported: Found on {name}: {card}, without a driver. Lunafold installs NVIDIA's driver on Ubuntu 22.04, 24.04 and 26.04 with one of Ubuntu's kernels. Elsewhere follow NVIDIA's guide: https://docs.nvidia.com/datacenter/tesla/driver-installation-guide/
passed_through: Found on {name}: {card}, set aside for a virtual machine. Lunafold leaves it alone.
shared_gpu: Found on {name}: {card}, shared with others. A shared GPU needs the driver of your provider (NVIDIA GRID or vGPU), which Lunafold does not install.
needs_fabric_manager: Found on {name}: {card}, without a driver. So many GPUs, or GPUs linked by a switch, can also need NVIDIA's Fabric Manager, which Lunafold does not set up: start {name} from your provider's image for GPUs, which has both.
card_unsupported: Found on {name}: {card}. The drivers that Lunafold installs do not support it.
has_desktop: Found on {name}: {card}, without NVIDIA's driver. {name} has a desktop, which a new driver would change, so Lunafold leaves it alone. On {name}: sudo ubuntu-drivers install
low_disk: Found on {name}: {card}, without a driver. There is too little free disk space to install it: {detail}.
packages_conflict: Ubuntu cannot install what the GPU on {name} needs without changing something that Lunafold leaves alone: {detail}.
no_network: {name} could not download what its GPU needs: {detail}.
install_failed: Installing what the GPU on {name} needs stopped: {detail}.
driver_broken: {name} has an NVIDIA driver that does not answer, and Lunafold never changes a driver that is there: {detail}.
driver_failed: NVIDIA's driver is installed on {name} and does not start: {detail}.
next_kernel_incomplete: Do not restart {name} yet: Linux {kernel}, which starts next, lacks {detail}. Until that is repaired, the GPU waits.
toolkit_unsupported: Found on {name}: {card}. Its driver works, but containers need NVIDIA's Container Toolkit too, which Lunafold installs on Ubuntu 22.04, 24.04 and 26.04. Elsewhere follow NVIDIA's guide: https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html
docker_missing: Docker on {name} does not answer, so no container can use the GPU: {detail}.
docker_unsupported: Docker on {name} cannot use the GPU as it is, and Lunafold does not change this kind of Docker: {detail}.
docker_failed: Docker on {name} did not take the GPU's settings, so its old ones are back: {detail}.
check_failed: A small run in a container on {name} could not use the GPU: {detail}.
amd_driver_missing: Found on {name}: {card}. Linux's driver for it, amdgpu, does not run: {detail}.
amd_no_compute: Found on {name}: {card}. Linux drives it for pictures only, so programs cannot compute on it.
LINES
}

# --- What the server shows. Nothing in this part changes it ---------------------------------------------------------

# The graphics cards on the PCI bus. gpus has a line "ADDRESS ID DRIVER" for each of gpu_maker; with both makers,
# NVIDIA's count. switched: NVIDIA's switch between GPUs is there. shared: a GPU is a part of one, which NVIDIA marks
# with "VF" in a vendor's own entry (09) of the card's PCI settings, for root to read. Where the bus shows no card
# (WSL2), a GPU that nvidia-smi lists counts.
find_gpu() {
  nvidia='' amd='' switched='' shared=''
  for device in "$R"/sys/bus/pci/devices/*; do
    vendor='' class='' id=''
    { read -r vendor < "$device/vendor"; read -r class < "$device/class"; read -r id < "$device/device"; } 2> /dev/null
    case $vendor:$class:$id in
      0x10de:0x0680*) [ -L "$device/driver" ] || switched=1 ;; # another driver's is an old board's network chip
      0x1002:0x03*:0x164e | 0x1002:0x03*:0x13c0) ;; # the small graphics inside a Ryzen 7000 or 9000 are no card
      0x10de:0x03* | 0x1002:0x03* | 0x1002:0x1200*)
        case $id in 0x[0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f]) ;; *) id=0x0000 ;; esac
        holder=$(readlink "$device/driver" 2> /dev/null)
        gpu="${device##*/} $id ${holder##*/}$NL"
        case $vendor:${holder##*/} in
          0x10de:*)
            nvidia=$nvidia$gpu
            settings=$(od -An -v -tx1 -N 256 "$device/config" 2> /dev/null | tr -d ' \n')
            if printf '%s\n' "$settings" | grep -q '^\(..\)*09....5646'; then shared=1; fi
            ;;
          0x1002:radeon) ;; # a chip from before amdgpu, as for an old server's screen
          *) amd=$amd$gpu ;;
        esac
        ;;
    esac
  done
  if [ -n "$nvidia" ]; then
    gpu_maker=nvidia gpus=$nvidia name=NVIDIA
  elif [ -n "$amd" ]; then
    gpu_maker=amd gpus=$amd name=AMD
  else
    gpus=''
    if driver_works; then gpu_maker=nvidia; fi
    return
  fi
  gpu_count=$(printf '%s' "$gpus" | grep -c .)
  first=${gpus%% *}
  # lspci: "00:1e.0 3D controller: NVIDIA Corporation AD104GL [L4] (rev a1)", or "Device 2c3a" for a card new to it
  card=$(lspci -s "$first" 2> /dev/null | grep -F "${first#0000:} " | head -n 1 | sed -e 's/ (rev [^)]*)$//' \
    -e 's/.*\[\([^]]*\)\]$/\1/' -e 's/^.* Corporation //' -e 's/^.*\[AMD\/ATI\] //' -e '/^Device /d')
  gpu_card=$(clean "$name ${card:-GPU}")
}

# ARGUMENTS: what nvidia-smi says. On a card that is dead nothing ends it, and it keeps its output open for ever. So that
# goes to a cat, which ends with the time limit.
ask_smi() { limit "$gpuQueryTimeoutS" sh -c 'nvidia-smi "$@" 2>&1 | cat' sh "$@"; }

# NVIDIA's driver works when nvidia-smi lists a GPU. said has its answer.
driver_works() {
  said=''
  have nvidia-smi || return 1
  said=$(ask_smi --query-gpu=name,memory.total,driver_version --format=csv,noheader,nounits)
  case $? in 124 | 137) said="nvidia-smi did not answer within $gpuQueryTimeoutS seconds" ;; esac
  rows=$(printf '%s\n' "$said" | grep '^[^,][^,]*,[^,]*, *[0-9][0-9.]*$') || return 1
  gpu_count=$(printf '%s\n' "$rows" | grep -c .)
  row=$(printf '%s\n' "$rows" | head -n 1)
  gpu_card=$(clean "${row%%,*}")
  gpu_card=${gpu_card:-NVIDIA GPU}
  row=${row#*,}
  gpu_memory_mb=$(number "${row%%,*}")
  gpu_driver=$(clean "${row#*,}")
}

# The packages that are installed, half installed ones too, as lines "STATUS NAME".
packages() {
  dpkg-query -W -f '${db:Status-Status} ${Package}\n' 2> /dev/null | grep -v -e '^not-installed ' -e '^config-files '
}

# What shows that a driver of NVIDIA's is there, or nothing. NVIDIA's Container Toolkit is no driver.
driver_trace() {
  names='nvidia-(driver|headless|utils|kernel|dkms|open)|libnvidia-compute|linux-(modules|objects)-nvidia|cuda-drivers'
  trace=$(packages | grep -E "^[^ ]+ ($names)" | head -n 1)
  if [ -n "$trace" ]; then
    trace="the package ${trace#* }"
  else
    trace=$(find "$R/lib/modules/" -name 'nvidia.ko*' 2> /dev/null | head -n 1)
    trace=${trace#"$R"}
  fi
  if [ -z "$trace" ] && [ -e "$R/proc/driver/nvidia/version" ]; then trace='a loaded module nvidia'; fi
  for program in nvidia-smi nvidia-installer nvidia-uninstall; do
    if [ -z "$trace" ] && have "$program"; then trace="the program $program"; fi
  done
  clean "$trace"
}

in_container() {
  case $running in *[Mm]icrosoft*) return 0 ;; esac # WSL2
  outer=$(systemd-detect-virt --container 2> /dev/null) && [ "${outer:-none}" != none ]
}

os_release() { sed -n "s/^$1=//p" "$R/etc/os-release" 2> /dev/null | tr -d '"' | head -n 1; }

# Ubuntu 22.04, 24.04 or 26.04 on amd64 or arm64.
ubuntu() {
  case "$(os_release ID) $(os_release VERSION_ID)" in
    'ubuntu 22.04' | 'ubuntu 24.04' | 'ubuntu 26.04') ;;
    *) return 1 ;;
  esac
  case $(dpkg --print-architecture 2> /dev/null) in amd64 | arm64) ;; *) return 1 ;; esac
}

# Ubuntu's kernel images and what each depends on, as lines "STATUS NAME DEPENDS".
kernel_images() { dpkg-query -W -f '${db:Status-Status} ${Package} ${Depends}\n' 'linux-image-*' 2> /dev/null; }

# flavour: the kind of Ubuntu's kernel here, such as aws or virtual: the package linux-image-<flavour> brings the newest
# installed kernel of the running one's kind. False where none of Ubuntu's packages brought the running kernel. A
# mainline build calls itself generic too; its package is linux-image-unsigned-<version>.
find_flavour() {
  kind=${running##*-}
  images=$(kernel_images)
  case $NL$images in *"${NL}installed linux-image-unsigned-$running "*) return 1 ;; esac
  flavour=$(printf '%s\n' "$images" |
    sed -n "s/^installed linux-image-\([a-z][^ ]*\) .*linux-image-\([0-9][^ ,]*-$kind\)\([ ,].*\)*\$/\2 \1/p" |
    sort -V | tail -n 1)
  flavour=${flavour#* }
  [ -n "$flavour" ]
}

# The newest kernel of the server, which GRUB starts by default.
next_kernel() {
  newest=$({
    kernel_images | sed -n -e 's/^installed linux-image-unsigned-/installed linux-image-/' \
      -e 's/^installed linux-image-\([0-9][^ ]*\) .*/\1/p'
    for file in "$R"/boot/vmlinuz-[0-9]*; do [ ! -e "$file" ] || printf '%s\n' "${file#"$R"/boot/vmlinuz-}"; done
  } | sort -V | tail -n 1)
  printf '%s\n' "${newest:-$running}"
}

loaded() { grep -q "^$1 " "$R/proc/modules" 2> /dev/null; }

# KERNEL MODULE: whether the kernel has it. For coming, a kernel that is downloaded and not installed yet, brings has
# the names of its modules.
has_module() {
  if [ "$1" != "$coming" ]; then
    modinfo -k "$1" "$2" > /dev/null 2>&1
    return
  fi
  case $NL$brings$NL in *"$NL$2$NL"*) ;; *) return 1 ;; esac
}

# KERNEL: the first thing it lacks to start this server and keep it going, or nothing: a file or a needed module.
kernel_lacks() {
  for file in vmlinuz initrd.img; do
    if [ ! -e "$R/boot/$file-$1" ]; then echo "its file $file in /boot" && return; fi
  done
  missing_module "$1"
}

# KERNEL: the first module that the server needs now and this kernel does not have, or nothing. Needed is one that a
# program or a device uses, or that comes from outside Linux. Not needed: a helper of other modules, which bring their
# own in a newer kernel; those under arch, crypto and lib, which newer kernels have under other names; the drivers of
# the server's own screen (nouveau is one) and floppy disk; and nft_counter, a part of nf_tables by now. For coming, the
# modules that dkms built here count too: where it cannot build one again, the kernel's packages stay half installed.
missing_module() {
  {
    cat "$R/proc/modules"
    [ "$1" != "$coming" ] || find "$R/lib/modules/$running/updates" -name '*.ko*' 2> /dev/null |
      sed 's|.*/||; s|\.ko.*||' | tr - _ | sed 's/$/ 0 1 - Live 0 (O)/'
  } | while read -r module _ uses users _ _ taint; do
    case $module:$users in
      nft_counter:* | floppy:*) continue ;;
      *:- | *:'[permanent],') ;;
      *) continue ;;
    esac
    case $uses:$taint in 0:*O*) ;; 0:*) has_device "$module" || continue ;; esac
    if [ -d "$R/sys/kernel/livepatch/$module" ] || has_module "$1" "$module"; then continue; fi
    case $(modinfo -k "$running" "$module" 2> /dev/null) in
      */kernel/arch/* | */kernel/crypto/* | */kernel/lib/* | */kernel/drivers/gpu/* | */kernel/drivers/video/*) ;;
      *) clean "the module $module" && break ;;
    esac
  done
}

has_device() { # MODULE: it drives a device of the server
  for link in "$R/sys/module/$1/drivers"/*/*; do
    case $link in */module) ;; *) [ ! -L "$link" ] || return 0 ;; esac
  done
  return 1
}

# --- Who may restart the server (machine.md 7.3) --------------------------------------------------------------------

see() { case ", $gpu_seen, " in *", $1, "*) ;; *) gpu_seen=$gpu_seen${gpu_seen:+, }$1 ;; esac; } # each thing once

# The running containers but Lunafold's own.
see_containers() {
  if running_now=$(limit "$gpuDockerWaitS" docker ps --format '{{.Names}}' 2> /dev/null); then
    while IFS= read -r name; do
      case $name in '' | "$container" | lunafold-gpu-check) ;; *) see "container $(clean "$name")" ;; esac
    done << LIST
$running_now
LIST
  elif have docker; then
    see 'not known: containers'
  fi
}

# gpu_restart: now for a server that is new and that nothing else uses, else owner. gpu_seen: what speaks against now.
who_may_restart() {
  gpu_restart=owner gpu_seen=''
  if [ "$(id -u)" != 0 ]; then
    gpu_seen='not known without root'
    return
  fi
  up=''
  read -r up _ 2> /dev/null < "$R/proc/uptime"
  up=$(number "${up%%.*}")
  if [ -z "$up" ]; then
    see 'not known: how long it is up'
  elif [ "$up" -ge 172800 ]; then
    see "up $((up / 86400)) days"
  elif [ "$up" -ge 7200 ]; then
    see "up $((up / 3600)) hours"
  elif [ "$up" -gt "$gpuNewServerMaxS" ]; then
    see "up $((up / 60)) minutes"
  fi
  starts=$(journalctl --list-boots --no-pager -q 2> /dev/null | grep -c .)
  if [ ! -d "$R/var/log/journal" ] || [ "$starts" = 0 ]; then
    see 'not known: earlier starts'
  elif [ "$starts" -gt 1 ]; then
    see 'restarted before'
  fi
  see_containers
  # the login that this run came through does not count, nor the one of --login; sudo keeps its control group
  own_login=$(sed -n 's/.*session-\([^/]*\)\.scope.*/\1/p' "$R/proc/self/cgroup" 2> /dev/null | head -n 1)
  if logins=$(loginctl list-sessions --no-legend 2> /dev/null); then
    while read -r login _; do
      [ -n "$login" ] && [ "$login" != "$own_login" ] && [ "$login" != "$install_login" ] || continue
      about=$(loginctl show-session "$login" -p Class -p Name 2> /dev/null) || see 'not known: logins'
      case $about in
        *Class=user*) see "login $(clean "$(printf '%s\n' "$about" | sed -n 's/^Name=//p')")" ;;
      esac
    done << LIST
$logins
LIST
  else
    see 'not known: logins'
  fi
  if ports=$(ss -Hltnp 2> /dev/null); then
    while read -r _ _ _ at _ program; do
      [ -n "$at" ] || continue
      program=${program#*\"}
      program=${program%%\"*}
      case $program in sshd* | systemd* | init | containerd* | dockerd | docker-proxy) continue ;; esac
      see "$(clean "${program:-a program} on port ${at##*:}")"
    done << LIST
$ports
LIST
  else
    see 'not known: open ports'
  fi
  for unit in cloud-final.service cloud-init-main.service google-startup-scripts.service; do
    if grep -qs . "$R/sys/fs/cgroup/system.slice/$unit/cgroup.procs"; then see 'startup script'; fi
  done
  [ -n "$gpu_seen" ] || gpu_restart=now
}

# --- What setup did here before, and what it writes down ------------------------------------------------------------

# own_set: the driver's packages that setup asked apt for. own_in: whether they are in and setup has started them, yes
# or no. own_asked, until the driver runs: the start of the server at which setup asked for a restart, or at which
# nouveau let go of the card. own_toolkit: "no" from the install of the toolkit until it is in. own_docker: "changed"
# from the change of Docker's settings until Docker took them.
recall() {
  own_set=$(sed -n 's/^packages=//p' "$own/state" 2> /dev/null)
  own_in=$(sed -n 's/^in=//p' "$own/state" 2> /dev/null)
  own_asked=$(sed -n 's/^asked=//p' "$own/state" 2> /dev/null)
  own_toolkit=$(sed -n 's/^toolkit=//p' "$own/state" 2> /dev/null)
  own_docker=$(sed -n 's/^docker=//p' "$own/state" 2> /dev/null)
}

note() {
  mkdir -p "$own" && printf 'packages=%s\nin=%s\nasked=%s\ntoolkit=%s\ndocker=%s\n' "$own_set" "$own_in" "$own_asked" \
    "$own_toolkit" "$own_docker" > "$own/state.new" && mv -f "$own/state.new" "$own/state"
}

# Notes the start of the server for own_asked.
note_start() {
  [ "$own_asked" != "$boot" ] || return 0
  own_asked=$boot
  note
}

# WHAT UNDO: writes a change down before it is made, so that a cut never leaves one that is not listed.
change() {
  mkdir -p "$own"
  [ -s "$own/changes.txt" ] ||
    echo 'What Lunafold changed on this server for its GPU. To undo it, run the commands as root, the last one first.' \
      > "$own/changes.txt"
  grep -qxF "  $2" "$own/changes.txt" || printf '\n%s: %s\n  %s\n' "$(now)" "$1" "$2" >> "$own/changes.txt"
}

log() { mkdir -p "$own" && printf '\n== %s: %s\n%s\n' "$(now)" "$1" "$2" >> "$own/setup.log"; }

# --- apt ------------------------------------------------------------------------------------------------------------

apt_get() {
  apt-get -o DPkg::Lock::Timeout="$gpuAptLockWaitS" -o Dpkg::Options::=--force-confdef \
    -o Dpkg::Options::=--force-confold "$@"
}

# COMMAND...: a package job. Another one can hold a lock that it needs, as a new server's own does at its first start.
# The wait above covers only one of them, and not that of apt's lists, of its downloads, or of dpkg alone. For these the
# job is tried again each second. said: what it said in the end.
in_turn() {
  tries=0
  while :; do
    said=$("$@" 2>&1) && return 0
    # "E: " because apt also says these words of the lock that it waits for by itself
    case $said in *'E: Could not get lock'* | *'lock was locked by'*) ;; *) return 1 ;; esac
    [ "$tries" -lt "$gpuAptLockWaitS" ] || return 1
    [ "$tries" -gt 0 ] || say 'Another package job runs. Waiting for it.'
    sleep 1
    tries=$((tries + 1))
  done
}

# OPTIONS...: reads apt's package lists. missed: what could not be read, or nothing.
read_lists() {
  say 'Reading the package lists.'
  in_turn apt_get "$@" update
  log 'apt-get update' "$said"
  missed=''
  if printf '%s\n' "$said" | grep -q -e '^E: ' -e '^W: Failed to fetch'; then missed=$(words "$said"); fi
}

# PACKAGES: asks apt what installing them would do; nothing changes. True when it only adds or updates signed packages
# of Ubuntu's, else why says what is in the way. It may remove one thing, and then keep is empty: this driver's module
# for a kernel that is neither running nor next. Such a one can take no newer driver, and then it holds back the driver
# that a new kernel needs. kernel: the kernel that would come, or nothing.
plan() {
  # shellcheck disable=SC2086 # one word for each package
  said=$(apt_get -s -y install --no-install-recommends $1 2>&1)
  code=$?
  log "apt-get -s install $1" "$said"
  planned=$said
  kernel=$(printf '%s\n' "$said" | sed -n 's/^Inst linux-image-\([0-9][^ ]*\) .*/\1/p' | sort -V | tail -n 1)
  why='' keep=--no-remove
  for gone in $(printf '%s\n' "$said" | sed -n 's/^Remv \([^ ]*\).*/\1/p'); do
    case $gone in
      "$driver-$running" | "$driver-$next") ;;
      "$driver"-[0-9]*) keep='' && continue ;;
    esac
    why="it would remove $gone" && break
  done
  [ -n "$why" ] || why=$(printf '%s\n' "$said" |
    sed -n 's/^Inst \(linux-image-unsigned-[^ ]*\).*/\1 is not signed/p' | head -n 1)
  [ -n "$why" ] || why=$(printf '%s\n' "$said" | grep '^Inst ' | grep -v -e ' Ubuntu:' -e ' UbuntuESM' |
    sed -n 's/^Inst \([^ ]*\).*/\1 does not come from Ubuntu/p' | head -n 1)
  if [ -z "$why" ] && [ "$code" -ne 0 ]; then
    why=$(printf '%s\n' "$said" | sed -n '/^The following held packages/{n;s/^ */Held packages would change: /p;}')
    [ -n "$why" ] || why=$(printf '%s\n' "$said" | sed -n 's/^ \([^ ]* : Depends: .*\)/\1/p' | head -n 1)
    [ -n "$why" ] || why=$(words "$said")
  fi
  why=$(clean "$why")
  [ -z "$why" ]
}

# PACKAGES OPTIONS...: installs them in one transaction. There is no time limit, because a job that is cut half way is
# worse than a slow one, and apt writes to the log itself, so that nothing that ends this script ends it. But one that
# still waits for dpkg's lock when this script has ended begins nothing any more.
apt_install() {
  adds=$1 && shift
  log "apt-get install $adds" ''
  in_turn install_logged "$@"
}

install_logged() {
  before=$(wc -l < "$own/setup.log")
  # shellcheck disable=SC2086 # one word for each package
  apt_get -y install --no-install-recommends -o "DPkg::Pre-Invoke::=kill -0 $$" "$@" $adds >> "$own/setup.log" 2>&1
  code=$?
  tail -n "+$((before + 1))" "$own/setup.log"
  return "$code"
}

unpacked() { case $said in *"${NL}Unpacking "*) ;; *) return 1 ;; esac; } # did the job that failed change anything?

# Ends the run where a package of somebody else's is only half installed: apt would finish it too, and that can restart
# his service. After a job of Lunafold's own that was cut off, such packages are its own.
leave_half_installed() {
  half=$(packages | grep -E '^(half|unpacked)' | head -n 1)
  [ -z "$half" ] || [ -n "$cut" ] || finish unavailable packages_conflict "${half#* } is only half installed"
}

# Ends the run after a package job that failed.
install_failed() {
  why=$(words "$said")
  case $said in *'Failed to fetch'* | *'Unable to fetch'*) finish unavailable no_network "$why" ;; esac
  finish unavailable install_failed "${why:-see ${own#"$R"}/setup.log}"
}

# --- NVIDIA's driver (machine.md 7.4) -------------------------------------------------------------------------------

need_room() { # PATH MB
  free=$(number "$(df -Pm "$R$1" 2> /dev/null | awk 'END { print $4 }')")
  [ -z "$free" ] || [ "$free" -ge "$2" ] || finish unavailable low_disk "$free MB free on $1 and $2 MB needed"
}

# Ends the run where Lunafold installs no driver.
refuse() {
  if in_container; then finish unavailable in_container; fi
  if ! ubuntu || ! find_flavour; then finish unavailable system_unsupported; fi
  # one of these drivers holds the card of a virtual machine, or only while that one runs: then settings name the card
  while read -r at _ holder; do
    bus=${at#*:} slot=${at##*:}
    case $holder in *vfio* | pci-stub | *pciback) finish unavailable passed_through ;; esac
    if grep -qs "<address domain='[^']*' bus='0x${bus%%:*}' slot='0x${slot%.*}'" "$R"/etc/libvirt/qemu/*.xml; then
      finish unavailable passed_through
    fi
  done << LIST
$gpus
LIST
  if grep -qs '^[^#]*vfio.*ids=.*10de:' "$R"/etc/modprobe.d/* "$R/proc/cmdline"; then
    finish unavailable passed_through
  fi
  if [ -n "$shared" ]; then finish unavailable shared_gpu; fi
  if [ -n "$switched" ] || [ "$gpu_count" -ge "$gpuFabricMinCount" ]; then finish unavailable needs_fabric_manager; fi
  while read -r _ id _; do
    [ -z "$id" ] || [ "$((id))" -ge "$gpuPciIdMin" ] || finish unavailable card_unsupported
  done << LIST
$gpus
LIST
  for file in /etc/X11/default-display-manager /etc/systemd/system/display-manager.service; do
    if [ -e "$R$file" ] || [ -L "$R$file" ]; then finish unavailable has_desktop; fi
  done
  need_room / "$gpuDiskMinMb"
  need_room /boot "$gpuBootDiskMinMb"
}

lists_every_card() { # MODALIASES
  while read -r _ id _; do
    id=$(printf '%s' "${id#0x}" | tr a-f A-F)
    [ "$id" != 1EB4 ] || id=1EB8 # the T4G is a T4 on ARM, and NVIDIA's list forgets it
    case $1 in *"d0000${id}sv"*) ;; *) return 1 ;; esac
  done << LIST
${gpus%"$NL"}
LIST
}

# branch: the first one whose driver package lists every NVIDIA card of the server.
find_branch() {
  known=''
  for branch in $gpuDriverBranches; do
    listed=$(apt-cache show --no-all-versions "nvidia-driver-$branch-server-open" 2> /dev/null |
      grep '^Modaliases: ') || continue
    known=1
    if lists_every_card "$listed"; then return; fi
  done
  [ -z "$known" ] || finish unavailable card_unsupported
  [ -z "$missed" ] || finish unavailable no_network "$missed"
  finish unavailable packages_conflict "apt knows no package nvidia-driver-${gpuDriverBranches%% *}-server-open"
}

# own_set: the packages that give this server the driver, planned and safe to install.
choose_packages() {
  find_flavour || finish unavailable system_unsupported
  find_branch
  driver=linux-modules-nvidia-$branch-server-open next=$(next_kernel)
  tools="nvidia-headless-no-dkms-$branch-server-open nvidia-utils-$branch-server"
  case $flavour in virtual*) modules=$driver-generic${flavour#virtual} ;; *) modules=$driver-$flavour ;; esac
  # This package follows the kernel, and its newest version can bring one that the server does not have. So its version
  # for the newest kernel that is here comes first; an old one can ask for an old driver, and then apt says no. With a
  # module for the running kernel too, the driver starts without a restart.
  fits=$(apt-cache show "$modules" 2> /dev/null | awk -v module=" $driver-$next " \
    '$1 == "Version:" { version = $2 } $1 == "Depends:" && index($0 " ", module) { print version; exit }')
  for own_set in ${fits:+"$modules=$fits $driver-$running" "$modules=$fits"} "$modules $driver-$running" "$modules"; do
    own_set="$own_set $tools"
    if plan "$own_set"; then break; fi
  done
  [ -z "$why" ] || finish unavailable packages_conflict "$why"
  [ -n "$kernel" ] || return 0
  [ "$(printf '%s\n' "$kernel" "$next" | sort -V | tail -n 1)" = "$kernel" ] ||
    finish unavailable packages_conflict "Ubuntu has no driver for Linux $next yet"
  here=$(packages) # it comes as in an update of the system, with the packages that belong to it
  for package in "linux-$flavour" "linux-image-$flavour" "linux-headers-$flavour"; do
    if printf '%s\n' "$here" | grep -qxF "installed $package"; then own_set="$own_set $package"; fi
  done
  plan "$own_set" || finish unavailable packages_conflict "$why"
  try_kernel
}

# Downloads the kernel that the plan brings and looks into its packages. One that lacks a driver in use now, such as the
# network card's, is not installed: after the next restart, whoever makes it, nobody could reach the server.
try_kernel() {
  say "Downloading Linux $kernel."
  # shellcheck disable=SC2086 # keep is one option or none
  apt_install "$own_set" --download-only $keep || install_failed
  archives=$(apt-config shell archives Dir::Cache::archives/d | cut -d "'" -f 2)
  brings=$(for package in $(printf '%s\n' "$planned" | sed -n "s/^Inst \([^ ]*-$kernel\) .*/\1/p"); do
    for file in "$archives${package}_"*.deb; do
      dpkg-deb -c "$file"
      dpkg-deb --fsys-tarfile "$file" | # and what is a part of the kernel itself
        tar -xOf - "./lib/modules/$kernel/modules.builtin" "./usr/lib/modules/$kernel/modules.builtin"
    done
  done 2> /dev/null | sed -n 's|.*/\([^/]*\)\.ko.*|\1|p' | tr - _)
  coming=$kernel
  lacks=$(missing_module "$coming")
  coming=''
  [ -z "$lacks" ] || finish unavailable packages_conflict "it needs Linux $kernel, which lacks $lacks"
}

# Starts over where another job of the server brought a driver while this one waited: that one counts.
other_driver() {
  if [ -z "$ours" ] && [ -n "$(driver_trace)" ]; then
    own_set=''
    nvidia
  fi
}

install_driver() {
  old_set=$own_set old_in=$own_in
  read_lists
  other_driver
  driver=linux-modules-nvidia-$branch-server-open next=$(next_kernel)
  if [ -z "$ours" ] || [ "$own_in" != no ] || ! plan "$own_set"; then # else an earlier setup was cut off in these
    leave_half_installed
    choose_packages
  fi
  own_in=no
  [ "$own_asked" = "$boot" ] || own_asked='' # an earlier setup of this start can have taken the card from nouveau
  note || finish unavailable install_failed "cannot write ${own#"$R"}"
  new=$(printf '%s\n' "$planned" | sed -n 's/^Inst \([^ ]*nvidia[^ ]*\) (.*/\1/p' | tr '\n' ' ')
  [ -z "$new" ] || change \
    "installed NVIDIA's driver $branch from Ubuntu${kernel:+, with Linux $kernel, an update of the system that stays}" \
    "apt-get remove ${new% }"
  say "Installing NVIDIA's driver $branch from Ubuntu${kernel:+ and Linux $kernel}. This can take some minutes."
  guard='! command -v nvidia-smi' # runs once apt has dpkg's lock, for which it can wait as long
  [ -z "$ours" ] || guard=true
  # shellcheck disable=SC2086 # keep is one option or none
  if ! apt_install "$own_set" $keep -o "DPkg::Pre-Invoke::=$guard"; then
    if ! unpacked; then
      own_set=$old_set own_in=$old_in
      note
      other_driver
    elif next=$(next_kernel) && [ "$next" != "$running" ]; then # a kernel that came by half must not start
      lacks=$(kernel_lacks "$next")
      [ -z "$lacks" ] || finish unavailable next_kernel_incomplete "$lacks"
    fi
    install_failed
  fi
  ours=1
  # apt takes a package that was named for one to keep. The running kernel's module goes when its kernel goes.
  apt-mark auto "$driver-$running" > /dev/null 2>&1
}

# Starts the installed driver. 1: only a restart of the server can. 2: that would not help either. why says what is in
# the way.
start_driver() {
  why="Linux $running has no module nvidia"
  has_module "$running" nvidia || return 1
  if loaded nouveau || loaded nova_core; then
    [ -n "$own_asked" ] || note_start # nouveau can leave the card in a state that only a restart ends
    # without modprobe's settings: Ubuntu's driver package names both "off" there, and then -r says yes and does nothing
    modprobe -C /dev/null -r nouveau nova_core > /dev/null 2>&1
    why='nouveau does not let go of the GPU'
    if loaded nouveau || loaded nova_core; then return 1; fi
  fi
  loading=$(modprobe nvidia 2>&1)
  modprobe nvidia_uvm > /dev/null 2>&1
  if driver_works; then return 0; fi
  why=$(words "${loading:-${said:-there is no nvidia-smi}}")
  case $why in *'Key was rejected'*) own_asked='' && note ;; esac
  [ "$own_asked" = "$boot" ] || return 2
  return 1
}

# The installed driver starts with a restart. Before that is said, whoever installed it, the kernel that starts next must
# have all it needs. Other systems name a kernel's files otherwise, so there the owner decides.
restart() {
  who_may_restart
  if ubuntu; then
    next=$(next_kernel)
    lacks=$(kernel_lacks "$next")
    [ -n "$lacks" ] || has_module "$next" nvidia || lacks='the module nvidia'
    if [ -n "$lacks" ]; then
      gpu_restart='' gpu_seen=''
      finish unavailable next_kernel_incomplete "$lacks"
    fi
  else
    gpu_restart=owner
    see 'not known: what starts next'
  fi
  [ -z "$ours" ] || [ "$command" = look ] || note_start
  finish restart
}

# DRIVER: what setup would add, for look: the driver or nothing, and the toolkit where it is missing.
promise() {
  gpu_needs=$1
  if ! have nvidia-ctk; then
    if [ -z "$gpu_needs" ] && ! ubuntu; then finish unavailable toolkit_unsupported; fi
    gpu_needs=$gpu_needs${gpu_needs:+ }toolkit
  fi
  who_may_restart
  finish found
}

nvidia() {
  if driver_works; then
    [ "$command" = setup ] || promise ''
    give_to_docker
  fi
  trace=$(driver_trace)
  answer=$(words "$said")
  answer=${answer:-there is ${trace:-nothing of it} and no nvidia-smi}
  ours='' # is it the driver that an earlier setup installed, all of it or a part?
  branch=${own_set##*nvidia-utils-}
  branch=${branch%%-*}
  if [ -n "$branch" ] && packages | grep -q -- "-$branch-server"; then ours=1; fi
  case $said in
    *'version mismatch'*) # an older version of the driver still runs
      if in_container; then finish unavailable in_container; fi
      # a restart does not help where the module that starts next is the same as the one that runs
      starts=$(modinfo -k "$(next_kernel)" -F version nvidia 2> /dev/null)
      if [ -z "$starts" ] || [ "$starts" != "$(cat "$R/sys/module/nvidia/version" 2> /dev/null)" ]; then restart; fi
      ;;
  esac
  if [ -z "$ours" ] && [ -n "$trace" ]; then finish unavailable driver_broken "$answer"; fi
  if [ -z "$ours" ]; then
    driver_awake || finish unavailable system_unsupported
    refuse
  fi
  # an update of Ubuntu's can bring and start a kernel without Lunafold's driver: then it is installed again
  lost=''
  if [ "$own_in" = yes ] && [ "$own_asked" != "$boot" ] && ! has_module "$running" nvidia; then
    has_module "$(next_kernel)" nvidia || lost=1
  fi
  if [ -z "$ours" ] || [ "$own_in" != yes ] || [ -n "$lost" ]; then
    driver_awake || finish unavailable system_unsupported
    [ "$command" = setup ] || promise driver
    install_driver
  elif [ "$command" = look ]; then
    if [ "$own_asked" = "$boot" ]; then restart; fi
    if [ -z "$own_asked" ] && ! has_module "$running" nvidia; then restart; fi # setup was cut off before it said so
    finish unavailable driver_failed "$answer"
  fi
  start_driver
  started=$?
  if [ "$own_in" != yes ]; then
    own_in=yes
    note
  fi
  if [ "$started" = 0 ]; then give_to_docker; fi
  if [ "$started" = 2 ] || { [ -n "$own_asked" ] && [ "$own_asked" != "$boot" ]; }; then
    finish unavailable driver_failed "$why"
  fi
  ! driver_awake || toolkit # its packages now, so that the restart brings up all of it; if they do not come, the next setup tries again
  restart
}

# --- The toolkit and Docker (machine.md 7.5) ------------------------------------------------------------------------

# Installs NVIDIA's Container Toolkit where it is missing, or where an earlier setup was cut off in its packages. False
# when it does not come.
toolkit() {
  [ "$own_toolkit" = no ] || ! have nvidia-ctk || return 0
  leave_half_installed
  sources=$R/etc/apt/sources.list.d
  list=$sources/nvidia-container-toolkit.list
  key=$R/usr/share/keyrings/nvidia-container-toolkit-keyring.gpg
  added=''
  from=$(grep -ls '^[^#]*nvidia\.github\.io/libnvidia-container/stable/deb' "$R/etc/apt/sources.list" \
    "$sources"/*.list "$sources"/*.sources | head -n 1)
  # a file of that name that names another place is the owner's, and so is a key that is there: they stay as they are
  if [ -z "$from" ] && [ -e "$list" ]; then from=$list; fi
  if [ -z "$from" ]; then
    from=$list added=$list
    [ -e "$key" ] || added="$list $key"
    change "added NVIDIA's package source for its Container Toolkit" "rm -f $added"
    mkdir -p "$sources" "${key%/*}"
    if [ ! -e "$key" ]; then
      nvidia_key | sed -n '/^$/,/^=/p' | sed '1d;$d' | base64 -d > "$key.lunafold" && mv -f "$key.lunafold" "$key"
    fi
    printf 'deb [signed-by=%s] https://nvidia.github.io/libnvidia-container/stable/deb/$(ARCH) /\n' \
      "${key#"$R"}" > "$list"
  fi
  read_lists -o Dir::Etc::sourcelist="$from" -o Dir::Etc::sourceparts=- -o APT::Get::List-Cleanup=0
  names='nvidia-container-toolkit nvidia-container-toolkit-base libnvidia-container-tools libnvidia-container1'
  change "installed NVIDIA's Container Toolkit $gpuToolkitVersion" "apt-get remove $names"
  pinned=''
  for package in $names; do pinned="$pinned $package=$gpuToolkitVersion"; done
  say "Installing NVIDIA's Container Toolkit."
  old_toolkit=$own_toolkit own_toolkit=no
  note
  if apt_install "${pinned# }" --no-remove; then
    own_toolkit=''
    note
    return 0
  fi
  if ! unpacked; then
    own_toolkit=$old_toolkit
    note
  fi
  # shellcheck disable=SC2086 # two file names
  [ -z "$added" ] || rm -f $added
  [ -z "$missed" ] || said="E: $missed"
  return 1
}

docker_info() { limit "$gpuDockerWaitS" docker info --format "$1" 2>&1; }

docker_answers() { about=$(docker_info '{{.DockerRootDir}}|{{.OperatingSystem}}|{{.SecurityOptions}}'); }

# MODE: whether Docker lists the GPU's device or runtime. 1: not (yet). 2: this Docker does not know such a list.
docker_lists() {
  case $1 in nvidia-cdi) field=DiscoveredDevices entry=nvidia.com/gpu=all ;; *) field=Runtimes entry='"nvidia"' ;; esac
  listed=$(docker_info "{{json .$field}}") || return 2
  case $listed in *"$entry"*) ;; *) return 1 ;; esac
  if [ "$1" = nvidia-runtime ]; then mark_docker ''; fi
}

mark_docker() { # VALUE for own_docker
  [ "$own_docker" != "$1" ] || return 0
  own_docker=$1
  note
}

# other: what this Docker is, where it is not Docker's own engine run by root. Lunafold changes no other one.
find_docker() {
  other=''
  have docker || finish unavailable docker_missing 'it is not installed'
  case $(limit "$gpuDockerWaitS" docker --version 2>&1) in
    *[Pp]odman*)
      other='it is Podman'
      return
      ;;
  esac
  if ! docker_answers; then
    about=$(words "$(printf '%s\n' "$about" | grep -v '^|')")
    finish unavailable docker_missing "${about:-no answer within $gpuDockerWaitS seconds}"
  fi
  case $(command -v docker):$about in
    /snap/* | *:/var/snap/*) other='it comes from snap' ;;
    *name=rootless*) other='it runs without root' ;;
    *'|Docker Desktop|'*) other='it is Docker Desktop' ;;
  esac
}

# MODE: the small run of machine.md 7.6, in a container that gets the GPU in this way. It ends the setup when the run
# passes, and when the GPU cannot be used there. It returns when Docker could not start it, and refused says why.
small_run() {
  mode=$1
  case $mode in
    nvidia-cdi) set -- --device nvidia.com/gpu=all ;;
    nvidia-runtime)
      set -- --runtime nvidia -e NVIDIA_VISIBLE_DEVICES=all \
        -e NVIDIA_DRIVER_CAPABILITIES=compute,utility,video,graphics
      ;;
    amd-devices) set -- --device /dev/kfd --device /dev/dri ;;
  esac
  light=''
  if [ "$gpu_maker" = nvidia ] &&
    ask_smi --query-compute-apps=pid --format=csv,noheader | grep -q '^ *[0-9][0-9]* *$'; then
    light=light # a program computes on the GPU: the run must not take memory from it
  fi
  say 'Trying the GPU in a container.'
  limit "$gpuDockerWaitS" docker rm -f lunafold-gpu-check > /dev/null 2>&1
  said=$(limit "$gpuCheckTimeoutS" docker run --rm -i --pull never --network none --name lunafold-gpu-check "$@" \
    --entrypoint /usr/bin/python3 "$image" -I - "$gpu_maker" ${light:+"$light"} < "$check" 2>&1)
  code=$?
  limit "$gpuDockerWaitS" docker rm -f lunafold-gpu-check > /dev/null 2>&1
  case $(run_said check) in
    ok | busy)
      if [ "$(run_said check)$light" != ok ]; then busy=1; fi
      gpu_mode=$mode gpu_cuda=$(run_said cuda)
      [ -n "$gpu_memory_mb" ] || gpu_memory_mb=$(number "$(run_said memory_mb)")
      finish ready "${busy:+in_use}"
      ;;
    failed) finish unavailable check_failed "$(run_said detail)" ;;
  esac
  case $code in
    124 | 137) finish unavailable check_failed "it did not end within $gpuCheckTimeoutS seconds" ;;
    125 | 126 | 127) ;;
    *) finish unavailable check_failed "$(clean "$(printf '%s\n' "${said:-it ended with $code}" | tail -n 1)")" ;;
  esac
  refused=$(printf '%s\n' "$said" | grep . | head -n 1)
  refused=${refused#docker: }
  refused=${refused#Error response from daemon: }
  while [ "${#refused}" -gt "$gpuTextMaxChars" ]; do # Docker puts one error into another, and the reason stands last
    case $refused in *': '*) refused=${refused#*: } ;; *) break ;; esac
  done
  refused=$(clean "$refused")
}

run_said() { clean "$(printf '%s\n' "$said" | sed -n "s/^$1=//p" | head -n 1)"; } # KEY

# Gives a working NVIDIA GPU to containers. Every way through ends the run.
give_to_docker() {
  if [ -n "$own_asked" ]; then # the restart is behind it, or was not needed
    own_asked=''
    note
  fi
  find_docker
  [ "$own_toolkit" != no ] || ! driver_awake || toolkit || install_failed
  for mode in nvidia-cdi nvidia-runtime; do # first what is there already, with no change
    if docker_lists "$mode"; then small_run "$mode"; fi
  done
  [ -z "$other" ] || finish unavailable docker_unsupported "$other"
  # All below changes the server: its toolkit, or how Docker is set up. Its own toolkit can be a little late at a start.
  if ! driver_awake; then
    if have nvidia-ctk && wait_for docker_lists nvidia-cdi; then small_run nvidia-cdi; fi
    finish unavailable toolkit_unsupported
  fi
  if ! have nvidia-ctk && ! ubuntu; then finish unavailable toolkit_unsupported; fi
  toolkit || install_failed
  # writes /var/run/cdi/nvidia.yaml, from which Docker 28.2 and newer lists the GPU by itself
  if limit "$gpuDockerWaitS" systemctl restart nvidia-cdi-refresh.service > /dev/null 2>&1 &&
    wait_for docker_lists nvidia-cdi; then
    small_run nvidia-cdi
    finish unavailable check_failed "$refused"
  fi
  older_docker
  small_run nvidia-runtime
  finish unavailable check_failed "$refused"
}

# FILE: Docker takes it together with the options that it was started with, or is too old to say. Else said has the
# reason, without the file's name.
settings_ok() {
  have dockerd || return 0
  pid=$(cat "$R/var/run/docker.pid" 2> /dev/null)
  said=$({ cat "$R/proc/${pid:-none}/cmdline" 2> /dev/null || printf 'dockerd\0'; } |
    xargs -0 sh -c 'shift; exec dockerd "$@" --validate --config-file "$0"' "$1" 2>&1) && return 0
  case $said in *'unknown flag'*) return 0 ;; esac
  said=${said#*"$1: "}
  return 1
}

# An older Docker, or one that lists no devices: the runtime nvidia goes into its settings, and a reload makes it known
# while every container keeps running. Nothing restarts Docker: a restart takes no runtime that a reload does not take,
# and it ends work that nobody sees here, such as the build of an image.
older_docker() {
  ! docker_lists nvidia-runtime || return 0
  settings=$(readlink -f "$R/etc/docker/daemon.json" 2> /dev/null) || settings=$R/etc/docker/daemon.json
  new=$settings.lunafold # checked first, then it takes the place of the old file in one step
  old=$own/daemon.json.before
  if ! grep -qs '"nvidia"' "$settings"; then
    mkdir -p "$own" "${settings%/*}"
    rm -f "$new" "$old"
    undo="rm -f $settings"
    if [ -s "$settings" ]; then
      undo="cp -p $old $settings"
      if ! cp -p "$settings" "$old" || ! cp -p "$settings" "$new"; then
        finish unavailable docker_failed 'its settings could not be copied'
      fi
    fi
    if ! said=$(nvidia-ctk runtime configure --runtime=docker --config "$new" 2>&1) || ! settings_ok "$new"; then
      rm -f "$new"
      finish unavailable docker_failed "$(words "$said")"
    fi
    change "added the runtime nvidia to Docker's settings in $settings" "$undo && systemctl reload docker"
    mark_docker changed
    mv -f "$new" "$settings"
  fi
  say 'Telling Docker about the GPU.'
  limit "$gpuDockerWaitS" systemctl reload docker > /dev/null 2>&1
  if wait_for docker_lists nvidia-runtime; then return; fi
  why='it does not list the runtime nvidia'
  settings_ok "$settings" || why=$(words "$said")
  if [ -n "$own_docker" ]; then # Docker never took the change: its old settings again
    if [ -e "$old" ]; then cp -p "$old" "$new" && mv -f "$new" "$settings"; else rm -f "$settings"; fi
    limit "$gpuDockerWaitS" systemctl reload docker > /dev/null 2>&1
    mark_docker ''
  fi
  finish unavailable docker_failed "$why"
}

# --- AMD (machine.md 7.7): the driver, amdgpu, is part of Linux, and nothing is installed ---------------------------

amd() {
  # in a container the card shows, and its driver and the device files are the business of the system around it
  if in_container && [ ! -e "$R/dev/kfd" ]; then finish unavailable in_container; fi
  case $gpus in
    *" amdgpu$NL"*) ;;
    *)
      holder=${gpus%%"$NL"*}
      holder=${holder##* }
      if [ -n "$holder" ]; then
        why="$holder holds the card"
      elif loaded amdgpu; then
        why='the module amdgpu did not start the card: its firmware can be missing (the package linux-firmware)'
      elif has_module "$running" amdgpu; then
        why='the module amdgpu is there and not loaded'
      else
        why="Linux $running has no module amdgpu"
      fi
      finish unavailable amd_driver_missing "$(clean "$why")"
      ;;
  esac
  if [ ! -e "$R/dev/kfd" ] || ! cat "$R"/sys/class/kfd/kfd/topology/nodes/*/gpu_id 2> /dev/null | grep -q '[1-9]'; then
    finish unavailable amd_no_compute
  fi
  memory=$(number "$(cat "$R/sys/bus/pci/devices/$first/mem_info_vram_total" 2> /dev/null)")
  [ -z "$memory" ] || gpu_memory_mb=$((memory / 1048576))
  if [ "$command" = look ]; then
    who_may_restart
    finish found
  fi
  find_docker
  small_run amd-devices
  finish unavailable check_failed "$refused"
}

# --- NVIDIA's key for its package source, fingerprint C95B321B61E88C1809C4F759DDCAE044F796ECB0 ----------------------

nvidia_key() {
  cat << 'KEY'
-----BEGIN PGP PUBLIC KEY BLOCK-----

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
X7sqI6cXUDG4BjpS70ZRWF2x51ZTiq7DLTV/gGw2okfVjoWjzQY0ebrLd4IoNs80
lIHmXxa+JdwB6WupCUzKCKLcPsX/yPAmswPNGAuIMAv+PWhUUSMVtzOZldnlogGM
hbJ9UD2txFGGh9WoYc2vgX9KAaKryXcC6QMabv7JJU24HEJJDgbJEvtFM5PS8QMF
bXIZsYgICWpQXVChBbduXo9sD2TUDWYAniNaaw4LKxPRG+Ix4HAqkh1oNOLojO30
DO3r1/62FKE5/ykg3iSMTDR0iOES/leXCCIO9fRJT8+eucxyOQoY5ti7tjt1wm3H
nTB+Rz3E/E2qeLs2PN82aseccm1G06pmsMCUiWtmSV6HjdO2XufYprrGLSu0RrT3
sz5WHGUOY2iO40xHhSiXg3TcLZRpv30DQzxoUrx9Ff//rXLFznh+MksuvVD2roUR
BGz/en31FxAcBoex9nNraeOekbFen5b7Xrq9wnzM5xZvJN2QYB3vS0khz/ZgFyy5
444ALa9gwb29FZCfA4m59S2QoB8uPQGM+8gnusE6J8y4fvI59ugafidIkt86dZ3m
FsEME5XNmBGdNEo2flRVFfpG1IWds2Ba3IsdbYd9nzmbBW7/n0InVRDrIg==
=9QWY
-----END PGP PUBLIC KEY BLOCK-----
KEY
}

# --- Start ----------------------------------------------------------------------------------------------------------

wrong() {
  printf 'gpu.sh: %s\n' "$(clean "$1")" >&2
  printf '%s\n' 'usage: gpu.sh look [--server NAME] [--container NAME] [--login ID]' \
    '       gpu.sh setup --image REF [--check FILE] [--server NAME] [--container NAME] [--login ID]' >&2
  exit 2
}

main() {
  command=${1-}
  case $command in look | setup) shift ;; *) wrong 'say look or setup' ;; esac
  server='' container=lunafold-machine install_login='' image='' check=$(dirname "$0")/gpu-check.py
  while [ "$#" -gt 0 ]; do
    [ "$#" -ge 2 ] || wrong "$1 needs a value"
    given=${2:--} letters='A-Za-z0-9._-' # an empty value is refused like one that starts with a dash
    case $1:$command in
      --server:*) server=$2 ;;
      --container:*) container=$2 given=$2 ;; # empty: sessions run in Lunafold's container, so it counts as other work
      --login:*) install_login=$2 ;; # of an install that ended since
      --image:setup) image=$2 letters='A-Za-z0-9._:/@-' ;;
      --check:setup) check=$2 given='' ;;
      *) wrong "$1 is no option of $command" ;;
    esac
    case $given in -* | *[!$letters]*) wrong "$1 cannot be $2" ;; esac
    shift 2
  done
  if [ "$command" = setup ]; then
    [ -n "$image" ] || wrong 'setup needs --image'
    [ -r "$check" ] || wrong "cannot read $check: say with --check where gpu-check.py is"
  fi
  [ -n "$server" ] || server=$(clean "$(hostname 2> /dev/null || uname -n)")
  server=${server:-this server}
  running=$(uname -r)
  boot=$(cat "$R/proc/sys/kernel/random/boot_id" 2> /dev/null)

  trap 'finish unavailable install_failed "gpu.sh stopped by mistake"' EXIT # a net: a GPU never stops an install
  find_gpu
  [ -n "$gpu_maker" ] || finish none
  if [ "$command" = setup ]; then
    [ "$(id -u)" = 0 ] || finish unavailable needs_root
    trap '' HUP # a lost connection ends the output, not the setup
    say "Setting up the GPU of $server. If another setup of it runs there, this one waits."
    exec 9< "$R/etc" # a lock on a folder that every server has, so that one that needs nothing gets no new file
    flock -w "$gpuAptLockWaitS" 9 || finish unavailable install_failed 'another setup of it does not end'
    [ -e "$R/var/run/reboot-required" ] || unasked=1 # by nobody so far: see forget_restart
  fi
  recall
  case $command:$own_in:$own_toolkit in
    setup:*no*) # an earlier setup was cut off in a package job, and until dpkg has ended it, apt refuses every other
      cut=1
      in_turn dpkg --configure -a
      [ -z "$said" ] || log 'dpkg --configure -a' "$said"
      # dpkg does not finish one that was cut at the end of its unpacking, and then every job of the server's fails
      again=$(dpkg-query -W -f '${db:Status-Eflag} ${db:Status-Status} ${Package}=${Version}\n' 2> /dev/null |
        sed -n 's/^reinstreq unpacked //p')
      [ -z "$again" ] || apt_install "$again" --reinstall --no-remove
      ;;
  esac
  "$gpu_maker"
}

main "$@" < /dev/null
