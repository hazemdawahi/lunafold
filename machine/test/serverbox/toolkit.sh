#!/bin/sh
# nvidia.github.io of the boxes' network (see Dockerfile, stage toolkit), over https on 443.
#
#   SERVERBOX_TLS_CERT, SERVERBOX_TLS_KEY   its certificate chain and key (PEM)
set -eu

umask 077
printf '%s\n' "${SERVERBOX_TLS_CERT:?set SERVERBOX_TLS_CERT}" "${SERVERBOX_TLS_KEY:?set SERVERBOX_TLS_KEY}" > /run/tls.pem
busybox httpd -p 127.0.0.1:80 -h /srv/nvidia
exec socat OPENSSL-LISTEN:443,fork,reuseaddr,cert=/run/tls.pem,verify=0 TCP:127.0.0.1:80
