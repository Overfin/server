# How Overfin is built

Overfin runs as two parts, from two images of the same version.

- **The gateway** (`ghcr.io/overfin/overfin-gateway`, about 13 MB) is the
  only part the internet reaches. It handles HTTPS, passes on only the
  routes Overfin's API lists, limits how fast one address may ask, and
  shows its own page when the backend is away or being updated. A remote
  gateway (below) also turns away requests without a valid session and
  keeps a cache of images.
- **The backend** (`ghcr.io/overfin/overfin-backend`) is everything else:
  Overfin's data and secrets, its API, the control panel, the setup
  wizard, the apps' API, and the ffmpeg it converts video with. It sits
  next to your media and your GPU.

Every backend has a gateway beside it, on its machine, from the same
compose file: it reaches the backend through a socket in a volume only
the two share, and keeps the site on the LAN when the internet is down.
Without a domain it serves the LAN only; with one, the internet too. A
backend may also have one remote gateway, on a small server facing the
internet (a VPS), with the backend at home: the backend connects out to
it, and reaches paired servers through it.

## Why two parts

- **Nothing worth taking faces the internet.** The gateway holds no
  accounts, no secrets, nothing about who watches what: its disk has its
  certificates and, for a remote gateway, its own key, its backend's and a
  cache of images; its logs say
  nothing about visitors. A gateway on a rented server you don't fully
  trust exposes none of your users' data.
- **Nothing at home has to be opened.** With a remote gateway, the backend
  connects out to it and keeps that connection open; the gateway sends
  visitors' requests back over it. No port forwarding, and it works behind
  CGNAT. Paired servers (federation) talk to that gateway only, and the
  backend reaches them through it. (Without one, the gateway beside the
  backend faces the internet, on the ports you open for it.)
- **The LAN keeps its site.** The gateway beside the backend serves it
  over plain http to private addresses, also when the internet is down.
- **The heavy work stays next to the media.** Video, images and subtitles
  are made where the disks and the GPU are; the gateway only passes
  bytes along (a remote one also keeps the images many people ask for).
- **A flaw in the part facing the internet reaches little.** The gateway
  is a small program in its own container, on a minimal image; the
  backend checks every session itself, as if the gateway weren't there.

## How the two talk

The gateway beside the backend sends visitors' requests through a unix
socket in a volume only the two share: no keys, no pairing, no cache.
Anything that can open the socket is that gateway, so nothing else gets
the volume. It doesn't check sessions; the backend does.

A remote gateway is reached another way. The backend opens a TLS
connection to it and keeps it open: the **link**. Each side has its own key; they pair once with a one-time code
the backend makes, each proves it knows the code, and from then on each
accepts only the other's key, with no certificate authority involved.
Over the link the roles flip: the gateway sends HTTP/2 requests, the
backend answers them. The link shares the gateway's HTTPS port, told apart
by its protocol name, so nothing else needs opening.

A second kind of connection, also opened by the backend, is how it
reaches paired servers: the remote gateway connects there for it and
passes the bytes, without seeing inside (TLS runs end to end). Without a
remote gateway, the backend reaches them from its own machine.

The backend also tells a remote gateway what it needs to know as it happens:
sign-ins that ended (the gateway refuses them at once), changes to what
people may see (the gateway forgets the answers it kept), and new titles
(the gateway fetches their pictures ahead, so the first visitor doesn't
wait). A backend restored from a backup tells the gateway to start over.

## Sessions

Every request to the API that needs a session carries, besides the
sign-in cookie, the backend's signature of it. A remote gateway checks that
signature with the backend's key and sends nothing across without it. The
backend still checks every session itself: the gateway's check only keeps
noise off the link.

## The image cache

A remote gateway keeps images on its disk, within a size you set and leaving a
tenth of the disk free. Before serving a cached image, it asks the backend
whether this session may see it (the backend runs its usual check and
answers without the bytes), and remembers the answer for a few minutes.
What's kept is what's worth most: what's asked for often, slow to fetch
and small, with what many sessions ask for (the home page's pictures)
kept longest.

## The control panel

The control panel and the setup wizard are the backend's, on its own port
(8081), and answer only private addresses: your LAN or a VPN. They never
go through the gateway. The panel has its own login, apart from the
site's accounts.

## The protocol

Every message between the two, each check and limit, the guarantees a test
can check, and what's known missing: [link-protocol.md](link-protocol.md).

---

[← Back to the README](../README.md)
