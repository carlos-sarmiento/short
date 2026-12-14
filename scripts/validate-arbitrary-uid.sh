#!/usr/bin/env bash
# Validate that the short image runs as an arbitrary, non-zero uid:gid with a
# read-only root filesystem, as deployed: it starts, answers /healthz on both
# listeners, writes its database to the data volume, refuses an
# unauthenticated /mcp and browser request, and answers a public miss with a
# redirect to the protected route.
#
# Config copy and probes go through Docker volumes and the container network,
# so this works when the CI Docker daemon does not share the runner's /tmp.
# Usage: IMAGE=short:validate [BUILD=1] scripts/validate-arbitrary-uid.sh
set -euo pipefail

IMAGE="${IMAGE:-short:validate}"
NAME="short-arbuid-$$"
DATA="${NAME}-data"
CONF="${NAME}-config"
WORK="$(mktemp -d)"

if [[ "${BUILD:-0}" == "1" ]]; then
  docker build -t "$IMAGE" "$(dirname "$0")/.."
fi

U=$(((RANDOM % 40000) + 20000))
G=$(((RANDOM % 40000) + 20000))
echo "== validating $IMAGE as ${U}:${G} with a read-only root =="

cleanup() {
  docker rm -f "$NAME" "$NAME-cp" >/dev/null 2>&1 || true
  docker volume rm "$DATA" "$CONF" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

key() { head -c 32 /dev/urandom | base64 | tr -d '\n'; }
cat >"$WORK/config.yaml" <<EOF
short:
  listen: 0.0.0.0:8080
  public_listen: 0.0.0.0:8081
  public_origin: https://short.example.com
  data_dir: /var/lib/short
  csrf_key: $(key)
  max_upload_bytes: 104857600
  browser:
    trusted_proxy_ips: [192.0.2.1]
    allowed_groups: [admins]
  nebartva:
    authority_url: https://nebartva.example.com
    service_id: short
    service_token: validation-only-service-token-0123456789
    validation_token: validation-only-validation-token-012345
EOF
chmod 0644 "$WORK/config.yaml"

docker volume create "$DATA" >/dev/null
docker create --name "$NAME-cp" --entrypoint /bin/true -v "$CONF:/config" "$IMAGE" >/dev/null
docker cp "$WORK/config.yaml" "$NAME-cp:/config/config.yaml"
docker rm "$NAME-cp" >/dev/null

docker run --rm --user 0:0 --entrypoint /bin/sh -v "$DATA:/d" "$IMAGE" -c "chown $U:$G /d && chmod 0700 /d"

docker run -d --name "$NAME" --user "$U:$G" --read-only --tmpfs /tmp \
  -v "$CONF:/run/short:ro" -v "$DATA:/var/lib/short" \
  "$IMAGE" /usr/local/bin/short -config /run/short/config.yaml >/dev/null

# BusyBox wget: -S prints every response's headers, including redirects.
probe() { docker run --rm --network "container:$NAME" --entrypoint wget "$IMAGE" -S -q -O - "$@" 2>&1 || true; }
ok=""
for _ in $(seq 1 30); do
  if probe http://127.0.0.1:8080/healthz | grep -q '^ok'; then ok=1; break; fi
  sleep 1
done
fail() { docker logs "$NAME" >&2; echo "FAIL: $1" >&2; exit 1; }
[[ -n "$ok" ]] || fail "/healthz did not answer"
probe http://127.0.0.1:8081/healthz | grep -q '^ok' || fail "public /healthz did not answer"
[[ "$(docker exec "$NAME" id -u):$(docker exec "$NAME" id -g)" == "$U:$G" ]] || fail "process identity"
docker exec "$NAME" test -s /var/lib/short/short.db || fail "database not created"
probe http://127.0.0.1:8080/ | grep -q '401' || fail "browser route without gateway identity was not refused"
probe http://127.0.0.1:8080/mcp | grep -q '401' || fail "/mcp without Nebartva credentials was not refused"
probe http://127.0.0.1:8081/nothing | grep -qi 'location: /p/nothing' || fail "public miss did not redirect to /p/"
if docker logs "$NAME" 2>&1 | grep -qi 'permission denied\|read-only file system'; then fail "permission errors in logs"; fi
echo "== OK =="
