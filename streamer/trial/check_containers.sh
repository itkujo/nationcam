#!/usr/bin/env bash
# Start ../portainer-stack.yml in Docker with throwaway values, give it a test
# camera, and look at it from outside: a still, HLS, what is refused, and which
# ports are open. CI runs it on every pull request.
#   check_containers.sh <the agent's image>
set -euo pipefail
cd "$(dirname "$0")"

export AGENT_IMAGE=$1 PRIVATE_ADDRESS=127.0.0.1
AGENT_SECRET=$(openssl rand -hex 32) HLS_SECRET=$(openssl rand -hex 32)
export AGENT_SECRET HLS_SECRET
# Nobody answers there: pushing cameras are refused, pulled ones do not ask.
export API_ACCESS_URL=http://mediamtx:unused@127.0.0.1:9/access
stack=(docker compose -p nc-check -f ../portainer-stack.yml)
agent=http://127.0.0.1:8080
work=$(mktemp -d)

finish() {
  status=$?
  if [ $status -ne 0 ]; then "${stack[@]}" ps -a; "${stack[@]}" logs --tail 60; docker logs nc-check-push 2>&1 | tail -20; fi
  docker rm -f nc-check-push nc-check-camera >/dev/null 2>&1 || true
  "${stack[@]}" down -v >/dev/null 2>&1 || true
  rm -rf "$work"
  exit $status
}
trap finish EXIT

fail() { echo "FAIL $*"; exit 1; }
# ask <wanted status> <path> [curl arguments]: the body goes to $work/body
ask() {
  local want=$1 path=$2 got
  shift 2
  got=$(curl -s -m 30 -o "$work/body" -w '%{http_code}' -H "Authorization: Bearer $AGENT_SECRET" "$@" "$agent$path") || true
  [ "$got" = "$want" ] || { echo "$path: $got, wanted $want: $(head -c 300 "$work/body")"; return 1; }
}

docker image inspect "$AGENT_IMAGE" --format 'image: {{.Size}} bytes, user {{.Config.User}}'
"${stack[@]}" up -d --wait --wait-timeout 60
echo "ok   both started; the agent's health check passes"

# The camera: a second MediaMTX with the settings it ships with, on the stack's
# network, and ffmpeg from the agent's image to feed it.
mediamtx=$("${stack[@]}" config --images | grep mediamtx)
docker run -d --name nc-check-camera --network nc-check_streaming "$mediamtx" >/dev/null
for _ in $(seq 20); do docker logs nc-check-camera 2>&1 | grep -c 'RTSP. started' >/dev/null && break; sleep 0.5; done
docker run -d --name nc-check-push --network nc-check_streaming --entrypoint ffmpeg "$AGENT_IMAGE" -v error \
  -re -f lavfi -i testsrc2=size=1280x720:rate=25 -c:v libx264 -preset ultrafast -pix_fmt yuv420p -g 50 \
  -f rtsp -rtsp_transport tcp rtsp://nc-check-camera:8554/cam >/dev/null
ask 200 /v3/config/paths/replace/live/cam-1 -d '{"source":"rtsp://nc-check-camera:8554/cam","rtspTransport":"tcp"}'
for _ in $(seq 40); do ask 200 /stills/live/cam-1.jpg >/dev/null && break; sleep 1; done
sleep 4
ask 200 /stills/live/cam-1.jpg -D "$work/headers"
[ "$(head -c 2 "$work/body" | od -An -tx1 | tr -d ' ')" = ffd8 ] || fail "not a JPEG"
grep -qi 'x-still-from: segment' "$work/headers" || fail "the still did not come from a segment"
echo "ok   a still of a pulled camera, $(wc -c <"$work/body") bytes, from the newest segment"
ask 200 /hls/live/cam-1/main_stream.m3u8
ask 200 "/hls/live/cam-1/$(grep -v '^#' "$work/body" | tail -1)"
echo "ok   HLS, $(wc -c <"$work/body") bytes of the newest segment"

for secret in '' 'Authorization: Bearer wrong'; do
  [ "$(curl -s -o /dev/null -w '%{http_code}' -H "$secret" $agent/health)" = 401 ] || fail "the door is open"
done
ask 403 /v3/config/global/get
ask 400 /v3/config/paths/replace/live/cam-1 -d '{"source":"publisher","runOnInit":"x"}'
ask 404 /stills/live/cam-2.jpg
echo "ok   wrong secret, unlisted call, a command setting, an unknown camera: refused"

open=$(docker ps --filter label=com.docker.compose.project=nc-check --format '{{.Ports}}' |
  tr ',' '\n' | grep -- '->' | sed 's/^ *//; s/->.*//; s/^\[::\]/0.0.0.0/' | sort -u | tr '\n' ' ')
[ "$open" = "0.0.0.0:1935 0.0.0.0:8890 127.0.0.1:8080 " ] || fail "published: $open"
echo "ok   published: $open"

"${stack[@]}" restart mediamtx >/dev/null 2>&1
for _ in $(seq 20); do ask 200 /health >/dev/null && break; sleep 0.5; done
ask 404 /stills/live/cam-1.jpg
echo "ok   MediaMTX restarted: the agent finds it again, and it has forgotten its cameras"

"${stack[@]}" logs 2>&1 >"$work/log"
if grep -qF -e "$AGENT_SECRET" -e "$HLS_SECRET" "$work/log"; then fail "a secret is in the logs"; fi
echo "ok   no secret in the logs"
