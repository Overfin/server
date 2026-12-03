#!/bin/sh
# Builds Overfin's archive for a native install (deploy/native/install.sh):
# both programs, jellyfin-ffmpeg's portable build (GPL; its source:
# github.com/jellyfin/jellyfin-ffmpeg) checked against its pinned digest,
# the systemd units and the install script.
#
#   tools/native-archive.sh <version> <amd64|arm64> <out folder>
#
# Makes <out>/overfin-<version>-linux-<arch>.tar.gz.
set -eu

version=$1 arch=$2 out=$3
ffmpeg_version=8.1.3-2
case "$arch" in
amd64) ffmpeg_name=linux64 ffmpeg_sha256=1df84d04c4322902dba81c290508cdf3d89524d210b9fe03154bea6c4e3bfbb6 ;;
arm64) ffmpeg_name=linuxarm64 ffmpeg_sha256=6522585818059cc886363fb1dee86ac9b8579fec3b914337fb92974ef9eb9884 ;;
*) echo "native-archive.sh: amd64 or arm64" >&2; exit 1 ;;
esac

cd "$(dirname "$0")/.."
mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
name=overfin-$version-linux-$arch
dir=$work/$name
mkdir -p "$dir/bin" "$dir/ffmpeg" "$dir/systemd"

CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
	-ldflags="-s -w -X github.com/overfin/server/overfin.Version=$version" -o "$dir/bin/overfin-backend" ./cmd/overfin-backend
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
	-ldflags="-s -w -X main.Version=$version" -o "$dir/bin/overfin-gateway" ./cmd/overfin-gateway

tarball=jellyfin-ffmpeg_${ffmpeg_version}_portable_${ffmpeg_name}-gpl.tar.xz
curl -fsSL -o "$work/$tarball" "https://github.com/jellyfin/jellyfin-ffmpeg/releases/download/v$ffmpeg_version/$tarball"
echo "$ffmpeg_sha256  $work/$tarball" | sha256sum -c - >/dev/null
tar -xJf "$work/$tarball" -C "$dir/ffmpeg" ffmpeg ffprobe
cat >"$dir/ffmpeg/README" <<EOF
jellyfin-ffmpeg $ffmpeg_version, its portable build, unchanged: GPL-3.0.
Its source: https://github.com/jellyfin/jellyfin-ffmpeg/tree/v$ffmpeg_version
EOF

cp deploy/native/install.sh "$dir/"
cp deploy/native/overfin-backend.service deploy/native/overfin-gateway.service "$dir/systemd/"
cp LICENSE overfin.example.toml "$dir/"
echo "$version" >"$dir/VERSION"
echo "$arch" >"$dir/ARCH"
chmod 0755 "$dir/install.sh" "$dir/bin/"* "$dir/ffmpeg/ffmpeg" "$dir/ffmpeg/ffprobe"

tar -C "$work" --owner=0 --group=0 --numeric-owner -czf "$out/$name.tar.gz" "$name"
echo "$out/$name.tar.gz"
