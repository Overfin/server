# The image of Overfin's backend: Overfin's backend program, with
# jellyfin-ffmpeg, the ffmpeg it converts, probes and reads files with.
# Each Overfin release comes with this image and the gateway's at the same
# version.
#
# docker build -f backend/Dockerfile -t overfin-backend .
# The Go build runs on the builder's own platform and cross-compiles for the
# target.

FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:205c7636d74e0ffbe3d007162df7d74f859f5a8c8322dfb9f907977686c126cf AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X github.com/overfin/server/overfin.Version=${VERSION}" -o /overfin-backend ./cmd/overfin-backend

# Debian, with jellyfin-ffmpeg (GPL; its source: github.com/jellyfin/jellyfin-ffmpeg):
# ffmpeg with its makers' patches (tone mapping, hardware filters) and the
# GPU drivers' libraries it needs, from their Debian repository, at
# the version Overfin is made with.
FROM docker.io/library/debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
ARG FFMPEG_VERSION=8.1.3-1-trixie
RUN apt-get update \
 && apt-get install --yes --no-install-recommends ca-certificates curl gnupg \
 && mkdir -p /etc/apt/keyrings \
 && curl -fsSL https://repo.jellyfin.org/jellyfin_team.gpg.key | gpg --dearmor -o /etc/apt/keyrings/jellyfin.gpg \
 && printf 'Types: deb\nURIs: https://repo.jellyfin.org/master/debian\nSuites: trixie\nComponents: main\nArchitectures: %s\nSigned-By: /etc/apt/keyrings/jellyfin.gpg\n' \
      "$(dpkg --print-architecture)" > /etc/apt/sources.list.d/jellyfin.sources \
 && apt-get update \
 && apt-get install --yes --no-install-recommends "jellyfin-ffmpeg8=${FFMPEG_VERSION}" \
 && apt-get purge --yes curl gnupg \
 && apt-get autoremove --yes \
 && rm -rf /var/lib/apt/lists/* /var/cache/apt/archives/*
LABEL org.opencontainers.image.source="https://github.com/Overfin/server" \
      org.opencontainers.image.licenses="AGPL-3.0-only AND GPL-3.0-only" \
      org.opencontainers.image.description="Overfin's backend, with jellyfin-ffmpeg (github.com/jellyfin/jellyfin-ffmpeg)"
COPY --from=build /overfin-backend /overfin-backend
# Overfin's data and its secret key (apart, so a copy of the data never
# carries its key), and its cache (deliveries being made): folders of the
# user the container runs as (65532, not root), volumes of their own.
RUN mkdir -p /data /secrets /cache /local /pairing && chown 65532:65532 /data /secrets /cache /local /pairing
USER 65532:65532
VOLUME /data /secrets /cache
# The image's ffmpeg (ffprobe beside it), the cache, and NVIDIA's GPUs
# with their video engines, when the container is given them.
ENV OVERFIN_FFMPEG=/usr/lib/jellyfin-ffmpeg/ffmpeg \
    OVERFIN_CACHE_DIR=/cache \
    NVIDIA_VISIBLE_DEVICES=all \
    NVIDIA_DRIVER_CAPABILITIES=compute,video,utility
# 8081: the control panel and the setup wizard, for private addresses only.
# Nothing else listens outside the container: the site goes to the gateway
# over the link the backend opens.
EXPOSE 8081
ENTRYPOINT ["/overfin-backend"]
