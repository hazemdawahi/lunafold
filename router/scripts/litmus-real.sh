#!/bin/sh
# Integration R11: litmus against the real router (Worker, Durable Object, local R2) under
#   wrangler dev --local-protocol https
# on 127.0.0.1, with a throwaway self-signed certificate, a fake bootstrap token and a fresh --persist-to directory.
# Before litmus it checks /v1/health, the auth.md §9 headers, the share target bounce and the SPA fallback.
# Usage: scripts/litmus-real.sh [PORT]   (default 18410; the inspector listens on PORT+1)
# Env: LITMUS_IMAGE (default lunafold-int-router-litmus), LITMUS_TESTS (default "basic copymove props locks http"),
#      TMPDIR (where the run directory goes). Needs docker, openssl, curl and node.
set -eu
PORT="${1:-18410}"
INSPECTOR=$((PORT + 1))
ROUTER_DIR=$(cd "$(dirname "$0")/.." && pwd)
RUN=$(mktemp -d "${TMPDIR:-/tmp}/lunafold-litmus.XXXXXX")
IMAGE="${LITMUS_IMAGE:-lunafold-int-router-litmus}"
TESTS="${LITMUS_TESTS:-basic copymove props locks http}"
# Docker Desktop reaches the host's 127.0.0.1 listener through host.docker.internal; the origin must name it so that
# litmus's Destination headers are same-origin.
HOST=host.docker.internal
ORIGIN="https://$HOST:$PORT"
URL="https://127.0.0.1:$PORT"
TOKEN="lfb_litmus-bootstrap-token-00000000000000000000"
WRANGLER_PID=""

cleanup() {
  if [ -n "$WRANGLER_PID" ]; then kill "$WRANGLER_PID" 2>/dev/null || true; wait "$WRANGLER_PID" 2>/dev/null || true; fi
}
trap cleanup EXIT INT TERM

fail() { echo "litmus-real: $*" >&2; exit 1; }

openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=localhost" \
  -addext "subjectAltName=DNS:localhost,DNS:$HOST,IP:127.0.0.1" \
  -keyout "$RUN/key.pem" -out "$RUN/cert.pem" 2>/dev/null
SHA=$(printf %s "$TOKEN" | openssl dgst -sha256 -r | cut -d' ' -f1)
printf 'LUNAFOLD_BOOTSTRAP_SHA256=%s\nLUNAFOLD_ORIGIN=%s\nLUNAFOLD_RP_ID=%s\n' "$SHA" "$ORIGIN" "$HOST" >"$RUN/dev.env"

(cd "$ROUTER_DIR" && exec npx wrangler dev --ip 127.0.0.1 --port "$PORT" --inspector-ip 127.0.0.1 --inspector-port "$INSPECTOR" \
  --local-protocol https --https-key-path "$RUN/key.pem" --https-cert-path "$RUN/cert.pem" \
  --persist-to "$RUN/state" --env-file "$RUN/dev.env" --show-interactive-dev-session=false) >"$RUN/wrangler.log" 2>&1 &
WRANGLER_PID=$!

i=0
until curl -ksf "$URL/v1/health" >/dev/null 2>&1; do
  i=$((i + 1))
  [ "$i" -le 120 ] || fail "router did not answer /v1/health (log: $RUN/wrangler.log)"
  sleep 0.5
done

curl -ksD "$RUN/health.h" -o /dev/null "$URL/v1/health"
grep -qi '^x-frame-options: DENY' "$RUN/health.h" || fail "no X-Frame-Options: DENY on /v1/health"
grep -qi '^content-security-policy:' "$RUN/health.h" || fail "no Content-Security-Policy on /v1/health"
grep -qi '^strict-transport-security:' "$RUN/health.h" || fail "no Strict-Transport-Security on /v1/health"
[ "$(curl -ks -o /dev/null -w '%{http_code} %{redirect_url}' -X POST --data x "$URL/share-target")" = "303 $URL/#/share?error=no_service_worker" ] ||
  fail "POST /share-target is not a 303 to /#/share?error=no_service_worker"
curl -ks "$URL/some/client/route" | grep -qi '<html' || fail "the SPA fallback did not serve index.html"
echo "litmus-real: router up at $URL (health, headers, share target and SPA fallback ok)"

json() { node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{const v=process.argv[1].split(".").reduce((o,k)=>o[k],JSON.parse(s));process.stdout.write(String(v))})' "$1"; }
BOOT=$(curl -ksf -X POST "$URL/v1/bootstrap" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  --data '{"laptop":{"name":"Litmus laptop","appVersion":"0.1.0","os":"darwin","arch":"arm64"},"space":{"name":"Litmus"},"machine":{"provider":"none","name":"cloud"}}') ||
  fail "bootstrap failed"
ADMIN=$(printf %s "$BOOT" | json admin.token)
DAV=$(printf %s "$BOOT" | json space.davName)
PASSWORD=$(curl -ksf -X POST "$URL/v1/app-passwords" -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  --data '{"name":"litmus","spaces":null}' | json password) || fail "app password creation failed"

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
  printf 'FROM debian:sid-slim\nRUN apt-get update && apt-get install -y --no-install-recommends litmus ca-certificates && rm -rf /var/lib/apt/lists/*\nENTRYPOINT ["litmus"]\n' |
    docker build -q -t "$IMAGE" - >/dev/null
fi
# -i: accept the throwaway certificate.
docker run --rm --name "$IMAGE-run" -e TESTS="$TESTS" "$IMAGE" -i "$ORIGIN/dav/$DAV/" lunafold "$PASSWORD" | tee "$RUN/litmus.log"
if grep -q 'FAIL' "$RUN/litmus.log"; then fail "litmus reported failures (log: $RUN/litmus.log)"; fi
echo "litmus-real: passed ($TESTS); run directory $RUN"
