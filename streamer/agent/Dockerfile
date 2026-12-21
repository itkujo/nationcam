# The agent (docs/streaming-mediamtx.md). Built by CI on every pull request and
# published nowhere; streamer/README.md says how the streaming host gets it.
# Both bases are pinned by digest: move the tag and the digest together.
FROM golang:1.26.12-alpine3.25@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS builder
WORKDIR /src
COPY go.mod *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /agent .

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
# ffmpeg decodes one frame for a still. No stream is ever re-encoded.
RUN apk add --no-cache ffmpeg
COPY --from=builder /agent /agent
# Nobody: the agent writes no file.
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=6s --start-period=10s --start-interval=2s CMD ["/agent", "health"]
ENTRYPOINT ["/agent"]
