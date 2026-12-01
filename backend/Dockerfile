# The image of Overfin's backend: Overfin's backend program, with Jellyfin's
# official image and Overfin's plugin for it built in. The backend puts the
# plugin in place, keeps Jellyfin to the container and runs it. Each Overfin
# release comes with this image and the gateway's at the same version.
#
# docker build -f backend/Dockerfile -t overfin-backend .
# The Go build runs on the builder's own platform and cross-compiles for the
# target; the plugin is the same on every architecture, so it's built once,
# on the builder's own platform too.

FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:205c7636d74e0ffbe3d007162df7d74f859f5a8c8322dfb9f907977686c126cf AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X github.com/overfin/server/overfin.Version=${VERSION}" -o /overfin-backend ./cmd/overfin-backend

# Overfin's plugin for Jellyfin (github.com/Overfin/jellyfin-plugin, GPL),
# at the commit this Overfin was made with, built against the Jellyfin
# below.
FROM --platform=$BUILDPLATFORM mcr.microsoft.com/dotnet/sdk:10.0.404@sha256:fe0fd4e93bd2fbb47c883b7a6369e5c8d3db8bf01cdc5981f6ee35fbdf3ff4fb AS plugin
ARG PLUGIN_COMMIT=c0a92ffb8973ce44b791f1b5d114a390a44d2e53
ARG PLUGIN_VERSION=0.9.14
RUN git clone --quiet https://github.com/Overfin/jellyfin-plugin /plugin && cd /plugin && git checkout --quiet "$PLUGIN_COMMIT" \
 && test "$(git rev-parse HEAD)" = "$PLUGIN_COMMIT" \
 && dotnet build -c Release src/Overfin.Jellyfin -o /out/$PLUGIN_VERSION \
 && find /out/$PLUGIN_VERSION -type f ! -name Overfin.Jellyfin.dll -delete

# Jellyfin's official image (GPL; its source: github.com/jellyfin/jellyfin),
# the version Overfin is made for, with its ffmpeg and drivers' libraries.
FROM docker.io/jellyfin/jellyfin:12.2.20261005-225228@sha256:357724bf0ae27a672c7cbaa899db2d9abeb13dbd8657ccce750258a4c059d037
LABEL org.opencontainers.image.source="https://github.com/Overfin/server" \
      org.opencontainers.image.licenses="MIT AND GPL-3.0-only" \
      org.opencontainers.image.description="Overfin's backend, with Jellyfin (github.com/jellyfin/jellyfin) and Overfin's plugin for it (github.com/Overfin/jellyfin-plugin)"
COPY --from=build /overfin-backend /overfin-backend
COPY --from=plugin /out /usr/lib/overfin/jellyfin-plugin
# Overfin's data and its secret key (apart, so a copy of the data never
# carries its key), and Jellyfin's data and cache: folders of the user the
# container runs as (65532, not root), volumes of their own.
RUN mkdir -p /data /secrets /config /cache /local /pairing && chown 65532:65532 /data /secrets /config /cache /local /pairing
USER 65532:65532
VOLUME /data /secrets /config /cache
# 8081: the control panel and the setup wizard, for private addresses only;
# 8082: Jellyfin's own pages, only while access to it is open in the
# panel, for private addresses only.
# Nothing else listens outside the container: the site goes to the gateway
# over the link the backend opens, and Jellyfin listens inside only.
EXPOSE 8081 8082
ENTRYPOINT ["/overfin-backend"]
