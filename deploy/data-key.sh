#!/bin/sh
# Lunafold's key on a server's host (contracts/data.md §6.1, contracts/data-moves.md §10): one line in the
# authorized_keys of this user, with which one computer may start the runner's end of the data pipe, and nothing else.
# Streamed over the owner's own SSH session, so no part of it is kept on the server:
#   ssh user@host 'sh -s -- look lunafold-machine' < data-key.sh
#
#   look CONTAINER   who this is, the host's public keys, how Docker runs here, and whether the container does
#   add LINE         puts the line in, in place of an earlier one of the same computer
#   remove DEVICE    takes out the line of this computer (dev_...)
#
# It answers with key=value lines, and the last one is outcome=<word>: "ok", or why nothing was changed. An answer
# without an outcome was cut off. Other people can use this server too: every other byte of the file stays.

set -eu
umask 077
LC_ALL=C
export LC_ALL

newline='
'
device='dev_[0-7][0-9a-hjkmnp-tv-z]{25}'
# The whole of what can ever be added. An Ed25519 key is 51 bytes, and the first 19 are the same in every one.
line_form='restrict,command="(sudo -n )?docker exec -i [a-z0-9][a-z0-9_-]* lunafold runner data-pipe" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI[A-Za-z0-9+/]{43} lunafold-data:'$device
fresh='' made=''

lf_end() {
  lf_tidy
  trap - EXIT
  printf 'outcome=%s\n' "$1"
  exit 0
}

# Takes away what a run that did not finish leaves.
lf_tidy() {
  [ -z "$fresh" ] || rm -f "$fresh"
  [ -z "$made" ] || rmdir "$made" 2> /dev/null || :
}

lf_fits() { # TEXT FORM
  case $1 in *"$newline"*) return 1 ;; esac
  printf '%s\n' "$1" | grep -Exq -e "$2"
}

# As lf_find_docker of install.sh. A user whose sudo wants a password has no way without a question.
lf_docker() {
  command -v docker > /dev/null 2>&1 || { echo missing && return; }
  if why=$(docker info 2>&1 > /dev/null < /dev/null); then echo plain && return; fi
  case $why in
    *'permission denied'*) ;;
    *) echo down && return ;;
  esac
  if sudo -n docker info > /dev/null 2>&1 < /dev/null; then echo sudo; else echo denied; fi
}

lf_look() {
  lf_fits "$1" '[a-z0-9][a-z0-9_-]*' || lf_end invalid
  printf 'user=%s\n' "$(id -un)"
  for file in "${LUNAFOLD_TEST_ROOT:-}"/etc/ssh/ssh_host_*_key.pub; do
    [ -r "$file" ] || continue
    while read -r type key _ || [ -n "${type:-}" ]; do
      if [ -n "${key:-}" ]; then printf 'hostkey=%s %s\n' "$type" "$key"; fi
      type=''
    done < "$file"
  done
  docker=$(lf_docker)
  printf 'docker=%s\n' "$docker"
  case $docker in
    plain) set -- docker "$1" ;;
    sudo) set -- 'sudo -n docker' "$1" ;;
    *) lf_end ok ;;
  esac
  # shellcheck disable=SC2086 # the command and its words
  case $($1 container inspect --format '{{.State.Running}}' "$2" 2> /dev/null < /dev/null) in
    true) echo container=running ;;
    false) echo container=stopped ;;
    *) echo container=missing ;;
  esac
  lf_end ok
}

# Is $1 this user's, with nobody else who may write to it? sshd believes no other file (StrictModes in sshd_config(5)).
lf_own() { [ -n "$(find "$1" -prune -user "$(id -u)" ! -perm -020 ! -perm -002 2> /dev/null)" ]; }

# Sets $file to the authorized_keys itself, behind any link, or ends.
lf_find_file() {
  if [ -z "${HOME:-}" ] || [ ! -d "$HOME" ]; then lf_end home; fi
  dir=$(cd -P "$HOME" && pwd) || lf_end home
  lf_own "$dir" || lf_end home
  if [ -d "$dir/.ssh" ]; then
    dir=$(cd -P "$dir/.ssh" 2> /dev/null && pwd) || lf_end folder
    lf_own "$dir" || lf_end folder
  elif [ -e "$dir/.ssh" ] || [ -h "$dir/.ssh" ]; then
    lf_end folder
  else
    dir=$dir/.ssh
  fi
  file=$dir/authorized_keys
  if [ -h "$file" ]; then
    file=$(readlink -f "$file" 2> /dev/null) || lf_end link
    dir=${file%/*}
    lf_own "$dir/" || lf_end link
    [ -e "$file" ] || lf_end link
  fi
  # What a run that was cut off left here, which can be a second name of the file. It ends with the number of its process.
  for left in "$file".lunafold-*; do
    case ${left##*.lunafold-} in '' | *[!0-9]*) continue ;; esac
    kill -0 "${left##*-}" 2> /dev/null || rm -f "$left" 2> /dev/null || :
  done
  if [ -e "$file" ]; then
    if [ ! -f "$file" ] || [ ! -r "$file" ]; then lf_end file; fi
    # A file with a second name would lose it.
    if ! lf_own "$file" || [ -z "$(find "$file" -prune -links 1)" ]; then lf_end file; fi
  fi
}

# The numbers of this computer's lines in $file: its comment comes right after a key, and a line that starts with # is no key.
# The grep of busybox ends a line at a zero byte as well, and its numbers would be those of somebody else's lines.
lf_ours() {
  [ -e "$file" ] || return 0
  tr '\000' '?' < "$file" |
    grep -anE -e "^[[:space:]]*[^#[:space:]].*[[:space:]]AAAA[A-Za-z0-9+/]*=*[[:space:]]+lunafold-data:$1[[:space:]]*\$" | cut -d: -f1
}

# Prints $file without the lines whose numbers are in $ours. head and tail pass on every byte, also a zero and a last
# line that does not end.
lf_others() {
  from=1
  for n in $ours; do
    if [ "$n" -gt "$from" ]; then tail -n "+$from" "$file" | head -n "$((n - from))"; fi
    from=$((n + 1))
  done
  tail -n "+$from" "$file"
}

lf_those() { for n in $ours; do tail -n "+$n" "$file" 2> /dev/null | head -n 1; done; }

# A label of SELinux that differs would close the file to sshd, and lock everybody out.
lf_same_label() {
  [ -e "${LUNAFOLD_TEST_ROOT:-}/sys/fs/selinux/enforce" ] || return 0
  chcon --reference="$1" "$2" 2> /dev/null
}

# Why $file could not be written: somebody else did it meanwhile, or nothing goes here.
lf_failed() {
  [ "$(cksum < "$file" 2> /dev/null)" = "$before" ] || lf_end busy
  lf_end readonly
}

# Writes $file anew without the lines of the computer $1, and with the line $2 at its end when there is one.
lf_write() {
  before=''
  if [ -e "$file" ]; then before=$(cksum < "$file"); fi
  ours=$(lf_ours "$1")
  if [ -z "$ours$2" ]; then return 0; fi
  fresh=$file.lunafold-$$
  if [ -z "$before" ]; then
    (set -C && : > "$fresh") 2> /dev/null || lf_end readonly
    if [ -n "$made" ] && command -v restorecon > /dev/null 2>&1; then restorecon "$made" "$fresh" 2> /dev/null || :; fi
    printf '%s\n' "$2" > "$fresh" 2> /dev/null || lf_end readonly
    lf_sync
    # ln takes no name that somebody else made meanwhile.
    ln "$fresh" "$file" 2> /dev/null || lf_end busy
    rm -f "$fresh"
    made=''
    return 0
  fi
  size=$(($(wc -c < "$file") - $(lf_those | wc -c)))
  # Another run can write the file meanwhile, and cp takes none that was replaced under it.
  cp -p "$file" "$fresh" 2> /dev/null || lf_failed
  lf_same_label "$file" "$fresh" || lf_end label
  closed=''
  if [ ! -w "$fresh" ]; then closed=1 && chmod u+w "$fresh"; fi
  lf_others > "$fresh" 2> /dev/null || lf_failed
  # Fewer bytes would be somebody's key: a disk that is full, or a read that failed.
  [ "$(wc -c < "$fresh")" -eq "$size" ] || lf_failed
  if [ -n "$2" ]; then
    if [ "$size" -gt 0 ] && [ "$(tail -c 1 "$fresh" | wc -l)" -eq 0 ]; then
      echo >> "$fresh" 2> /dev/null || lf_end readonly
      size=$((size + 1))
    fi
    printf '%s\n' "$2" >> "$fresh" 2> /dev/null || lf_end readonly
    [ "$(wc -c < "$fresh")" -eq "$((size + ${#2} + 1))" ] || lf_end readonly
  fi
  if [ -n "$closed" ]; then chmod u-w "$fresh"; fi
  lf_sync
  [ "$(cksum < "$file")" = "$before" ] || lf_end busy
  mv -f "$fresh" "$file" 2> /dev/null || lf_end readonly
}

# Without it, a server that loses its power can come back with an empty file, and nobody gets in.
lf_sync() { sync "$fresh" 2> /dev/null || sync; }

lf_add() {
  lf_fits "$1" "$line_form" || lf_end invalid
  lf_find_file
  if [ ! -d "$dir" ]; then
    mkdir -m 700 "$dir" 2> /dev/null || lf_end readonly
    made=$dir
  fi
  ours=$(lf_ours "${1##*:}")
  # The keys that go tell the computer which of its own are over.
  if [ -n "$ours" ]; then
    { lf_those && echo; } | sed -n 's/.*[[:space:]]\(AAAA[A-Za-z0-9+/]*=*\)[[:space:]].*/replaced=\1/p'
  fi
  lf_write "${1##*:}" "$1"
  lf_end ok
}

lf_remove() {
  lf_fits "$1" "$device" || lf_end invalid
  lf_find_file
  lf_write "$1" ''
  lf_end ok
}

# The last line starts it, so a stream that is cut off does nothing.
lf_data_key() {
  trap lf_tidy EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM
  [ $# = 2 ] || lf_end invalid
  case $1 in
    look) lf_look "$2" ;;
    add) lf_add "$2" ;;
    remove) lf_remove "$2" ;;
    *) lf_end invalid ;;
  esac
}
lf_data_key "$@"
