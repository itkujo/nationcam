# The weather service (AGENTS.md, "Base map" and "Wind"). The bases are pinned by digest:
# move a tag and its digest together.
#
# Protomaps' own tool, as they publish it (BSD-3): the service runs it to cut
# our map out of their daily build.
FROM protomaps/go-pmtiles:v1.31.2@sha256:06574f01f55a78f78f887bc7ebf729a5c093c0d6e17d9876300cfcb0758b59d3 AS pmtiles

# NOAA's own wgrib2, which the service runs to read NOAA's wind files, built as
# docs/weather-decoder-trial.md found right. It is partly GPL: it stays a
# program of its own, never linked, and this image is not published.
FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS wgrib2
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl gcc gfortran g++ make cmake pkg-config \
      libpng-dev libopenjp2-7-dev libaec-dev libopenblas-serial-dev
WORKDIR /src
RUN get() { curl -fsSL -o t.tgz "https://github.com/NOAA-EMC/$1/archive/refs/tags/$2.tar.gz" \
      && echo "$3  t.tgz" | sha256sum -c - && mkdir "$1" && tar xzf t.tgz -C "$1" --strip-components=1; } \
 && get NCEPLIBS-g2c v2.3.0 8520a24c066500cfd0d07a05c6b7b0cb92383d1a4737cf6e79d9f4919c8e79ab \
 && get NCEPLIBS-ip v5.4.1 c80eab0a28a081a90051257490e4fc801a90f66cb9e2435119379649b4289577 \
 && get wgrib2 v3.8.0 39faebada36da5457c75f0980bb68fa299b221b3e6b335bb7d29006a35830c54
RUN cmake -S NCEPLIBS-g2c -B g2c -DCMAKE_BUILD_TYPE=Release -DBUILD_TESTING=OFF -DCMAKE_INSTALL_PREFIX=/opt/nceplibs \
      -DUSE_PNG=ON -DUSE_Jasper=OFF -DUSE_OpenJPEG=ON -DUSE_AEC=ON -DBUILD_STATIC_LIBS=OFF -DCMAKE_INSTALL_LIBDIR=lib -DUTILS=OFF \
 && cmake --build g2c -j"$(nproc)" && cmake --install g2c
RUN cmake -S NCEPLIBS-ip -B ip -DCMAKE_BUILD_TYPE=Release -DBUILD_TESTING=OFF -DCMAKE_INSTALL_PREFIX=/opt/nceplibs \
      -DBUILD_4=OFF -DBLA_VENDOR=OpenBLAS \
 && cmake --build ip -j"$(nproc)" && cmake --install ip
RUN CFLAGS=-I/opt/nceplibs/include cmake -S wgrib2 -B w -DCMAKE_BUILD_TYPE=Release -DBUILD_TESTING=OFF \
      -DCMAKE_PREFIX_PATH=/opt/nceplibs -DCMAKE_INSTALL_PREFIX=/opt/wgrib2 -DBLA_VENDOR=OpenBLAS \
      -DUSE_G2CLIB_LOW=ON -DUSE_IPOLATES=ON -DBUILD_LIB=OFF -DBUILD_SHARED_LIB=OFF -DBUILD_WGRIB=OFF \
 && cmake --build w -j"$(nproc)" && cmake --install w && strip /opt/wgrib2/bin/wgrib2

FROM golang:1.26.12-alpine3.25@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS builder
WORKDIR /src
COPY go.mod *.go ./
COPY basemap ./basemap
COPY wind ./wind
COPY buoys ./buoys
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /weather .

FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates libpng16-16t64 libopenjp2-7 libaec0 libopenblas0-serial libgfortran5 \
 && rm -rf /var/lib/apt/lists/*
COPY --from=wgrib2 /opt/wgrib2/bin/wgrib2 /usr/local/bin/wgrib2
COPY --from=wgrib2 /opt/nceplibs/lib/libg2c.so* /usr/local/lib/
RUN ldconfig && ! ldd /usr/local/bin/wgrib2 | grep 'not found'
COPY --from=pmtiles /go-pmtiles /usr/local/bin/pmtiles
COPY --from=builder /weather /weather
COPY basemap/region.geojson /region.geojson
# A new volume takes the owner of the folder it is put on.
RUN mkdir /data && chown 65532:65532 /data
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=6s --start-period=10s --start-interval=2s CMD ["/weather", "health"]
ENTRYPOINT ["/weather"]
