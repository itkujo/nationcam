# The weather service (AGENTS.md, "Base map"). The bases are pinned by digest:
# move a tag and its digest together.
#
# Protomaps' own tool, as they publish it (BSD-3): the service runs it to cut
# our map out of their daily build.
FROM protomaps/go-pmtiles:v1.31.2@sha256:06574f01f55a78f78f887bc7ebf729a5c093c0d6e17d9876300cfcb0758b59d3 AS pmtiles

FROM golang:1.26.12-alpine3.25@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS builder
WORKDIR /src
COPY go.mod *.go ./
COPY basemap ./basemap
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /weather .

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
COPY --from=pmtiles /go-pmtiles /usr/local/bin/pmtiles
COPY --from=builder /weather /weather
COPY basemap/region.geojson /region.geojson
# A new volume takes the owner of the folder it is put on.
RUN mkdir /data && chown 65532:65532 /data
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=6s --start-period=10s --start-interval=2s CMD ["/weather", "health"]
ENTRYPOINT ["/weather"]
