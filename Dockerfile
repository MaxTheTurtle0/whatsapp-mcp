# syntax=docker/dockerfile:1

FROM golang:1.26.12-bookworm@sha256:3b99e9aac875be108f84977411858dff8155b1ee26f154a4c025139f7b3353ff AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ENV CGO_ENABLED=1
RUN go build -trimpath -ldflags "-s -w -X main.Version=${VERSION}" \
    -o /out/whatsapp-mcp ./cmd/whatsapp-mcp

FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e AS runtime

# ffmpeg: only needed by send_audio_message for non-Opus input (see
# internal/media/audio.go); the tool degrades to a clear error without it,
# so it's not optional in this image but the binary itself would still run.
# ca-certificates: TLS to WhatsApp's servers.
RUN apt-get update && apt-get upgrade -y --no-install-recommends && apt-get install -y --no-install-recommends \
        ca-certificates \
        ffmpeg \
    && rm -rf /var/lib/apt/lists/*

RUN useradd -r -u 10001 -m app
COPY --from=build /out/whatsapp-mcp /usr/local/bin/whatsapp-mcp

USER app
WORKDIR /home/app
RUN mkdir -p /home/app/store

EXPOSE 8780 8781
VOLUME ["/home/app/store"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["whatsapp-mcp", "healthcheck", "-live","-addr","127.0.0.1:8780"]
ENTRYPOINT ["whatsapp-mcp", "-store", "/home/app/store"]
CMD ["serve","-addr","0.0.0.0:8780","-agents","0.0.0.0:8781","-allow-remote"]
