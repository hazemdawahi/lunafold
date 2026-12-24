#!/bin/sh
# The hub of the own-server test's stand-in internet (see Dockerfile, stage net): the registry that serves the machine
# image under the name the product pulls it by, over https on 443, and the way in to the boxes' SSH servers, which have
# no published port of their own because their network has no way out.
#
#   serverbox-hub <port>=<host> ...   each <port> is handed on to <host>:22
#   SERVERBOX_TLS_CERT, SERVERBOX_TLS_KEY   the registry's certificate chain and key (PEM)
#
# In the stage source it is also the boxes' package source, on port 80.
set -eu

umask 077
mkdir -p /run/serverbox
printf '%s\n' "${SERVERBOX_TLS_CERT:?set SERVERBOX_TLS_CERT}" > /run/serverbox/tls.crt
printf '%s\n' "${SERVERBOX_TLS_KEY:?set SERVERBOX_TLS_KEY}" > /run/serverbox/tls.key

for pair in "$@"; do
  socat "TCP-LISTEN:${pair%%=*},fork,reuseaddr" "TCP:${pair#*=}:22" &
done

if [ -d /srv/packages ]; then busybox httpd -p 80 -h /srv/packages; fi

REGISTRY_HTTP_ADDR=:443 REGISTRY_HTTP_TLS_CERTIFICATE=/run/serverbox/tls.crt REGISTRY_HTTP_TLS_KEY=/run/serverbox/tls.key \
  exec docker-registry serve /etc/serverbox-registry.yml
