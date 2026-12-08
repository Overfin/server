#!/bin/sh
# Installs or updates Overfin from this archive, without Docker: run it as
# root from the archive's folder (sudo ./install.sh). It puts the programs
# and ffmpeg in /opt/overfin, makes the users overfin and overfin-gateway,
# keeps your settings in /etc/overfin, and starts both services (or
# restarts them, on an update). Your data stays in /var/lib/overfin.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
prefix=/opt/overfin
etc=/etc/overfin
units=/etc/systemd/system

fail() { echo "install.sh: $*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || fail "run it as root: sudo $0"
command -v systemctl >/dev/null || fail "Overfin's native install needs systemd"
[ -x "$here/bin/overfin-backend" ] || fail "run it from the unpacked archive's folder"
case "$(uname -m)" in
x86_64) arch=amd64 ;;
aarch64) arch=arm64 ;;
*) fail "this machine ($(uname -m)) isn't one Overfin is built for (x86_64, aarch64)" ;;
esac
[ "$arch" = "$(cat "$here/ARCH")" ] || fail "this archive is for $(cat "$here/ARCH"), this machine is $arch"

# The users: the gateway's own, in the backend's group for its socket only.
nologin=$(command -v nologin || echo /usr/sbin/nologin)
if ! getent passwd overfin >/dev/null; then
	useradd --system --user-group --home-dir /var/lib/overfin --no-create-home --shell "$nologin" overfin
fi
if ! getent passwd overfin-gateway >/dev/null; then
	useradd --system --user-group --home-dir /var/lib/overfin-gateway --no-create-home --shell "$nologin" overfin-gateway
fi
usermod --append --groups overfin overfin-gateway
# The GPUs, where the machine has them.
for g in render video; do
	if getent group "$g" >/dev/null; then usermod --append --groups "$g" overfin; fi
done

# The programs and ffmpeg: replaced as a whole, so an update leaves nothing
# of the version before.
new=$prefix.new
rm -rf "$new"
mkdir -p "$new"
cp -R "$here/bin" "$here/ffmpeg" "$new/"
cp "$here/VERSION" "$here/LICENSE" "$here/overfin.example.toml" "$new/"
chmod -R u=rwX,go=rX "$new"
rm -rf "$prefix.old"
if [ -d "$prefix" ]; then mv "$prefix" "$prefix.old"; fi
mv "$new" "$prefix"
rm -rf "$prefix.old"
if command -v restorecon >/dev/null; then restorecon -R "$prefix" || true; fi

# The settings: written once, never replaced.
install -d -m 0750 -o root -g overfin "$etc"
if [ ! -e "$etc/overfin.toml" ]; then
	cat >"$etc/overfin.toml" <<'EOF'
# Overfin's settings: everything has a default, and the setup wizard (the
# control panel, on this machine's port 8081, from your LAN) asks for the
# rest. All the settings: /opt/overfin/overfin.example.toml.
# Apply a change: systemctl reload overfin-backend

[storage]
path = "/var/lib/overfin/data/overfin.db"
EOF
	chown root:overfin "$etc/overfin.toml"
	chmod 0640 "$etc/overfin.toml"
fi
if [ ! -e "$etc/backend.env" ]; then
	cat >"$etc/backend.env" <<'EOF'
# The backend's secrets and settings from the environment, one NAME=value a
# line (overfin.example.toml lists them). Apply: systemctl restart overfin-backend
#OVERFIN_TMDB_TOKEN=
#OVERFIN_DOMAIN=
EOF
	chmod 0600 "$etc/backend.env"
fi
if [ ! -e "$etc/gateway.env" ]; then
	cat >"$etc/gateway.env" <<'EOF'
# The gateway's settings, one NAME=value a line (docs/install.md lists
# them). Apply: systemctl restart overfin-gateway
#OVERFIN_DOMAIN=
#OVERFIN_EMAIL=
EOF
	chmod 0600 "$etc/gateway.env"
fi

# The services: started on a first install, restarted on an update.
install -m 0644 "$here/systemd/overfin-backend.service" "$here/systemd/overfin-gateway.service" "$units/"
# The GPUs' VAAPI drivers (Intel's, AMD's) are the system's, in folders
# that depend on the distribution: ffmpeg is told all those that have
# one. Fedora keeps Intel's apart from Mesa's (dri-nonfree), first so
# Mesa's folder doesn't hide it.
drivers=
for d in /usr/lib64/dri-nonfree /usr/lib64/dri /usr/lib/x86_64-linux-gnu/dri /usr/lib/aarch64-linux-gnu/dri /usr/lib/dri; do
	if ls "$d"/*_drv_video.so >/dev/null 2>&1; then drivers=${drivers:+$drivers:}$d; fi
done
dropin=$units/overfin-backend.service.d
rm -f "$dropin/drivers.conf"
if [ -n "$drivers" ]; then
	mkdir -p "$dropin"
	printf '# Written by install.sh: the system'"'"'s VAAPI drivers.\n[Service]\nEnvironment=LIBVA_DRIVERS_PATH=%s\n' "$drivers" >"$dropin/drivers.conf"
fi
systemctl daemon-reload
systemctl enable overfin-backend.service overfin-gateway.service
systemctl restart overfin-backend.service overfin-gateway.service

echo "Overfin $(cat "$prefix/VERSION") is installed and running."
echo "Its control panel: http://<this machine's LAN address>:8081"
if command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1; then
	echo "firewalld is on: open the site and the panel to your LAN with"
	echo "  firewall-cmd --permanent --add-service=http --add-port=8081/tcp && firewall-cmd --reload"
fi
