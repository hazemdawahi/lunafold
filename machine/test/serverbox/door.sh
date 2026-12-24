#!/bin/sh
# The way in to the boxes' SSH servers, apart from the hub (see Dockerfile, stage source), so that a test can cut every
# connection while the server goes on with its download:
#
#   serverbox-door <port>=<host> ...   each <port> is handed on to <host>:22
#
#   docker exec <door> sh -c 'echo shut > /door; kill -9 -1'   cuts them all and lets nobody in
#   docker exec <door> sh -c 'echo open > /door'               lets them in again
echo open > /door
while :; do
  if [ "$(cat /door)" = open ]; then
    for pair in "$@"; do
      socat "TCP-LISTEN:${pair%%=*},fork,reuseaddr" "TCP:${pair#*=}:22" &
    done
    wait
  fi
  sleep 0.1
done
