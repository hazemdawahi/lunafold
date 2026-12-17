#!/bin/sh
# IM-22 smoke test (webdav.md §8): PUTs random files of the given sizes (default: 8388608, Free's webdavPutMaxBytes)
# three times each and prints status and wall time, then deletes them. On a deployed Free router a body whose hashing
# overruns the 10 ms CPU limit fails (Cloudflare error 1102) instead of answering 201/204; the dev harness only shows
# local wall time. Usage: put-bench.sh COLLECTION_URL PASSWORD [SIZES]; INSECURE=1 accepts a self-signed certificate.
set -eu
URL="${1:?WebDAV collection URL, e.g. https://127.0.0.1:18600/dav/litmus/}"
PASSWORD="${2:?app password}"
SIZES="${3:-8388608}"
K=""
[ "${INSECURE:-0}" = 1 ] && K="-k"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
for size in $SIZES; do
  head -c "$size" /dev/urandom > "$TMP/body"
  for i in 1 2 3; do
    name="put-bench-$size-$i.bin"
    curl -sS $K -o /dev/null -u "lunafold:$PASSWORD" -T "$TMP/body" -w "PUT $size bytes: %{http_code} in %{time_total}s\n" "$URL$name"
    curl -sS $K -o /dev/null -u "lunafold:$PASSWORD" -X DELETE "$URL$name"
  done
done
