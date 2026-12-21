#!/bin/sh
# Starts the image on an empty volume and waits until it has fetched itself a
# map: the real tool against the real builds, but only the world to zoom 5
# around Galveston, a few hundred KB. CI runs it when weather/ changed.
#   weather/check_container.sh <image>
set -eu
image=$1
name=weather-check-$$
region=$(mktemp)
trap 'docker rm -f "$name" >/dev/null 2>&1; docker volume rm "$name" >/dev/null 2>&1; rm -f "$region"' EXIT
echo '{"type":"Polygon","coordinates":[[[-95.5,28.8],[-94.2,28.8],[-94.2,30.2],[-95.5,30.2],[-95.5,28.8]]]}' >"$region"
chmod 644 "$region"
docker run -d --name "$name" -p 127.0.0.1:18080:8080 -v "$name:/data" -v "$region:/region.geojson:ro" -e MAP_MAX_ZOOM=5 "$image" >/dev/null

at=http://127.0.0.1:18080
tries=0
until curl -fsS "$at/health" 2>/dev/null | grep -q '"map":"ready"'; do
  tries=$((tries + 1))
  if [ $tries -gt 90 ] || docker logs "$name" 2>&1 | grep -q 'not fetched'; then
    docker logs "$name"
    echo "no map" >&2
    exit 1
  fi
  sleep 2
done
docker logs "$name"
tile=$(curl -fsS "$at/map/style" | grep -o 'tiles/[0-9a-f]*/' | head -1)
curl -fsS "$at/map/${tile}5/7/13" -o /dev/null -w 'tile 5/7/13: %{http_code}, %{size_download} bytes\n'
docker exec "$name" ls -la /data
# Started again it serves the file it has.
docker restart "$name" >/dev/null
sleep 3
curl -fsS "$at/health" | grep '"map":"ready"'
[ "$(docker logs "$name" 2>&1 | grep -c 'map: fetching')" = 1 ]
docker exec "$name" /weather health
