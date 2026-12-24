#!/bin/bash
# Stands for the agent: it does what the README of the project in this folder says, and no more.
#   agent.sh first    the commands under "First time", if there are any: the project's own migration
#   agent.sh start    the commands under "Start"; then the page must answer 200 with the words that the README names
set -euo pipefail

commands() { sed -n "/^## $1\$/,/^## /p" README.md | sed -n '/^```sh$/,/^```$/{/^```/!p;}'; }

case $1 in
first) bash -euo pipefail -c "$(commands 'First time')" ;;
start)
  read -r url words < <(sed -n 's/^\(http[^ ]*\) shows `\(.*\)`\.$/\1 \2/p' README.md)
  setsid bash -c "$(commands Start)" > /tmp/start.log 2>&1 &
  group=$!
  trap 'kill -- -$group 2>/dev/null || true; wait 2>/dev/null || true' EXIT
  for _ in $(seq 600); do
    if curl -fsS --max-time 30 "$url" 2>/dev/null | grep -F -- "$words" > /dev/null; then exit 0; fi
    kill -0 $group 2>/dev/null || break
    sleep 0.1
  done
  echo "$url does not show $words" >&2
  curl -sS --max-time 5 "$url" 2>&1 | head -c 600 >&2 || true
  tail -n 20 /tmp/start.log >&2
  exit 1
  ;;
esac
