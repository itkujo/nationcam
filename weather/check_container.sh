#!/bin/sh
# Starts the image on an empty volume and waits until it has fetched itself a
# map: the real tool against the real builds, but only the world to zoom 5
# around Galveston, a few hundred KB. And until it has the wind and the swell
# of now: real files of NOAA's, both wind models and GFS-Wave, read by the
# image's own wgrib2 in 512 MB of memory. CI runs it when weather/ changed.
#   weather/check_container.sh <image>
set -eu
image=$1
name=weather-check-$$
region=$(mktemp)
trap 'docker rm -f "$name" >/dev/null 2>&1; docker volume rm "$name" >/dev/null 2>&1; rm -f "$region"' EXIT
echo '{"type":"Polygon","coordinates":[[[-95.5,28.8],[-94.2,28.8],[-94.2,30.2],[-95.5,30.2],[-95.5,28.8]]]}' >"$region"
chmod 644 "$region"
docker run -d --name "$name" --memory 512m --memory-swap 512m -p 127.0.0.1:18080:8080 -v "$name:/data" -v "$region:/region.geojson:ro" -e MAP_MAX_ZOOM=5 "$image" >/dev/null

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
tries=0
until curl -fsS "$at/wind/now" 2>/dev/null | grep -q '"HRRR".*"GFS"'; do
  tries=$((tries + 1))
  if [ $tries -gt 90 ] || docker logs "$name" 2>&1 | grep -q 'wind: not fetched'; then
    docker logs "$name"
    echo "no wind" >&2
    exit 1
  fi
  sleep 2
done
tries=0
until curl -fsS "$at/swell/now" 2>/dev/null | grep -q '"GFS-Wave"'; do
  tries=$((tries + 1))
  if [ $tries -gt 90 ] || docker logs "$name" 2>&1 | grep -q 'swell: not fetched'; then
    docker logs "$name"
    echo "no swell" >&2
    exit 1
  fi
  sleep 2
done
# And NOAA's buoys (DAN-661): NDBC's real latest observations and station table.
tries=0
until curl -fsS "$at/buoys/now" 2>/dev/null | grep -q '"NOAA National Data Buoy Center".*"wave_height_ft"'; do
  tries=$((tries + 1))
  if [ $tries -gt 45 ] || docker logs "$name" 2>&1 | grep -q 'buoys: .* not fetched'; then
    docker logs "$name"
    echo "no buoys" >&2
    exit 1
  fi
  sleep 2
done
curl -fsS "$at/buoys/now" -o /dev/null -w 'buoys/now: %{size_download} bytes\n'
curl -fsS "$at/health" | grep '"buoys":"ready"'
docker logs "$name"
for feed in wind swell; do
  curl -fsS "$at/$feed/now"
  echo
  for id in $(curl -fsS "$at/$feed/now" | grep -o '"id":"[^"]*"' | cut -d'"' -f4); do
    curl -fsS "$at/$feed/pictures/$id" | file - | grep 'PNG image data, .* 8-bit grayscale'
  done
done
curl -fsS "$at/health" | grep '"swell":"ready"'
docker exec "$name" sh -c 'echo "most memory used, files it read included: $(($(cat /sys/fs/cgroup/memory.peak) / 1048576)) MB"' || true
tile=$(curl -fsS "$at/map/style" | grep -o 'tiles/[0-9a-f]*/' | head -1)
curl -fsS "$at/map/${tile}5/7/13" -o /dev/null -w 'tile 5/7/13: %{http_code}, %{size_download} bytes\n'
docker exec "$name" ls -la /data
# Started again it serves the file it has.
docker restart "$name" >/dev/null
sleep 3
curl -fsS "$at/health" | grep '"map":"ready"'
[ "$(docker logs "$name" 2>&1 | grep -c 'map: fetching')" = 1 ]
docker exec "$name" /weather health
