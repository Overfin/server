# Installing and running Overfin

Run it on the machine that has your films and series, or can reach them
through a mounted network share. It needs **Docker** with Compose.

Overfin runs as two containers from two images of the same version: its
**gateway** (`ghcr.io/overfin/overfin-gateway`), the only part the internet
reaches, and its **backend** (`ghcr.io/overfin/overfin-backend`), with
Overfin's data, its control panel, and a Jellyfin of its own with Overfin's
plugin, which it sets up and runs by itself. Each comes with a signed
attestation of how it was built, for x86 and ARM.
[How it's built, and why](architecture.md). A Jellyfin you already use
stays yours and untouched.

**1. Start it:**

```sh
mkdir overfin && cd overfin
curl -fsSLO https://raw.githubusercontent.com/overfin/server/v0.11.0/deploy/compose.yaml
curl -fsSL -o .env https://raw.githubusercontent.com/overfin/server/v0.11.0/deploy/.env.example
# in compose.yaml, change /srv/media to where your films and series are;
# in .env, set OVERFIN_LAN_ADDRESS to this machine's LAN address, then:
docker compose up -d
```

Your films and series are on the media line of `compose.yaml`
(`/srv/media:/media:ro`: the part before the colon is where they are on
this machine; they're only read). In [.env](../deploy/.env.example),
`OVERFIN_LAN_ADDRESS` is the machine's address on your LAN (such as
`192.168.1.10`): the control panel, Jellyfin's pages and the plain-http
site are published there only, never on every interface; left empty,
only on 127.0.0.1, the machine itself. The rest is optional:
`OVERFIN_DOMAIN` (see below), and your TMDB token as
`OVERFIN_TMDB_TOKEN`, or give it in the wizard. On Fedora, RHEL and other
SELinux systems, add `,z` after `:ro` on the media line, so the container
may read the folder.

Films and series in more than one place (another disk, a NAS share
mounted on the machine): add a line for each under the backend's `volumes`
in `compose.yaml`, then `docker compose up -d`. In the control panel, a
library's folders are then the paths after the colon:

```yaml
    volumes:
      - /srv/media:/media:ro
      - /mnt/nas/films:/nas/films:ro
```

**2. Set it up from your LAN.** Open `http://<the machine's LAN address>:8081`. The setup
wizard asks, one step at a time: the default language, a TMDB token (free;
the wizard says how to get one; for now the site can't be used without
it), Intro Skipper (optional), Seerr (optional), a username and a password
for the control panel, and your email and a password, for you, the site's
first admin. The wizard and the control panel answer private addresses
only (your LAN, a VPN). That check reads the address a connection comes
from, which Docker doesn't always keep (IPv6 through its userland proxy,
rootless Docker: every connection then looks like a private one), so
what keeps them off the internet is where their port is published: the
LAN address. Never publish 8081 or 8082 on every interface, nor forward
them on your router. The server's country comes from the default language (fr-CA gives
Canada); change it, and the languages offered, in the control panel
(Server, Languages).

**3. Add your libraries** in the control panel (`http://<the machine's LAN address>:8081`,
Libraries), with folders under `/media`.

That's all: the site is at `http://<the machine's LAN address>`, or your
domain. Without a domain (or a proxy in front, below), it answers private
addresses only (your LAN, a VPN), and is published on the LAN address
only. Set the site's address to `http://<the machine's LAN address>` then
(`site.url`, below), for invitations and emails. With a domain, the LAN
keeps a site of its own, plain http on port 8090, for when the internet is
down: uncomment its line in `compose.yaml` (it's published on the LAN
address too); its sign-in is apart from the domain's. People
sign in with their email and a password. In the control panel: add people
(People: their email; Overfin emails them a setup link to choose their
password, or you copy it and hand it over), connect an email server
(Server, Email), make invitations (People, Registration: links anyone can
register with, confirming their email; they need the site's address too,
as federation does: `OVERFIN_DOMAIN`, which the compose file gives both
containers when the gateway makes its own HTTPS, or else `site.url` in the
file below), choose your GPU
(Server, Transcoding; the compose file says how to give the container
one). Without an email server, there are no invitations or
forgotten-password emails: you add people yourself, and copy their setup
links (also for a forgotten password).

The backend keeps Overfin's secret key in `secrets` and everything else in
`data`: back both up, apart. Jellyfin's data is in `jellyfin-config`. The
gateway has nothing to back up. See [Backups](../deploy/README.md#backups).

**Updating:** back up first: Overfin migrates its database by itself when
it starts, and a migrated database doesn't go back to an older version.
Then set the new `OVERFIN_VERSION` in `.env` and
`docker compose pull && docker compose up -d`. See
[Updating](../deploy/README.md#updating).

**Jellyfin itself** is closed: nobody signs in to it, and it listens
inside the backend's container only. To look inside, open access in the
control panel (Server, Jellyfin): its own pages are then at
`http://<the machine's LAN address>:8082` from your LAN, until you close
access again.
Changes made there may break Overfin, or be undone by it.

**A gateway on another machine** (a VPS) facing the internet, with the
backend at home and nothing opened there: see
[A gateway on another machine](../deploy/README.md#a-gateway-on-another-machine).
The gateway beside the backend stays, for the LAN.

## On the internet, with HTTPS

**The gateway can get its own certificate** from Let's Encrypt. Point
your domain at the machine, open port 443 (and 80, to send `http://`
visitors to HTTPS), and set `OVERFIN_DOMAIN` in `.env`. The compose file
publishes 443 to everyone; port 80 is on the LAN address until you set
`OVERFIN_HTTP_ADDRESS=0.0.0.0` in `.env`. It renews the certificate by
itself, and sends plain-http visitors to HTTPS. Behind a TCP proxy that
passes TLS through by name (HAProxy, say), the certificate still works:
it's checked over 443 itself.

**Or behind your own reverse proxy**, which handles HTTPS and passes
everything to the gateway on port 8080. Then:

- **Leave `OVERFIN_DOMAIN` empty.** It's only for the gateway's own HTTPS:
  with it, port 8080 only sends visitors to HTTPS, so your proxy's plain
  http comes back to it in a loop. Give the site's address as `site.url`
  instead (below).
- **Change the gateway's `ports:`** in `compose.yaml`. As they are, they
  hold 80 and 443 on the machine, so a proxy on the same machine can't
  start; and with a proxy named below, port 8080 serves everyone, so
  whatever reaches it goes around your proxy. With the proxy in Docker,
  remove the gateway's `ports:` and put the proxy on the `overfin_default`
  network (the examples below reach `overfin-gateway:8080` there). With
  the proxy on the machine itself, publish only `127.0.0.1:8080:8080`.
  The LAN's own site is then on port 8090, as with a domain: uncomment its
  line in `compose.yaml`.
- **Tell the gateway the proxy's address**, so the visitor's address comes
  from it: `OVERFIN_TRUSTED_PROXIES` for an HTTP proxy (its
  `X-Forwarded-For`), `OVERFIN_PROXY_PROTOCOL_FROM` for a TCP proxy that
  sends the PROXY protocol (add either to the gateway's `environment`).
  Either one also tells it the site faces the internet. A proxy on the same
  Docker network connects from its own container's address; on the machine
  itself, through a port Docker publishes, from the Docker network's own
  address (its gateway, such as 172.18.0.1), not from 127.0.0.1. Give the
  network a fixed subnet in the compose file so the address doesn't
  change, and name that.

Tell the backend the site's address (with an `https://` address, Overfin's
cookies are HTTPS ones, and it tells browsers to come back over HTTPS
only), in `/etc/overfin/overfin.toml`
([overfin.example.toml](../overfin.example.toml) has every setting, and
starts as it is). With compose, put the file at `overfin/overfin.toml`
next to `compose.yaml` and add `- ./overfin:/etc/overfin:ro` to the
backend's `volumes`: the folder, not the file alone, so a reload (`SIGHUP`)
reads the file as edited (an editor that saves a new file leaves a mount
of the file alone on the old one):

```toml
[site]
url = "https://media.example.org"
```

Caddy:

```caddyfile
media.example.org {
	reverse_proxy overfin-gateway:8080
}
```

nginx (inside your `server { listen 443 ssl; ... }` block):

```nginx
location / {
    proxy_pass http://overfin-gateway:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $remote_addr;
    proxy_buffering off;              # video streams
    proxy_read_timeout 1h;
}
```

Traefik (labels on the gateway's container):

```yaml
labels:
  - traefik.http.routers.overfin.rule=Host(`media.example.org`)
  - traefik.http.routers.overfin.tls.certresolver=letsencrypt
  - traefik.http.services.overfin.loadbalancer.server.port=8080
```

**Your own client instead?** Set `[site] serve` to its folder: Overfin
serves it the same way, with the Content-Security-Policy you give it
(`csp`), and `spa_fallback = true` for single-page apps. With
`serve = "none"`, Overfin only answers `/api/` (and its sign-in pages,
which your proxy passes on too), and your proxy serves the site, asking
Overfin's gate first (`forward_auth` to `/api/v1/gate`) to keep its pages
private.


---

[← Back to the README](../README.md)
