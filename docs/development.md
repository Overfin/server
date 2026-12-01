# Development

```sh
go test ./...
# before a release too: the link's long tests (a gateway restarted five
# times, 8 GiB through the link), a few minutes
OVERFIN_LONG_TESTS=1 go test ./internal/link
node --test sdk/js/overfin.test.js
```

Overfin is two programs, run as two images:

- `cmd/overfin-backend` (the `overfin-backend` image, `backend/Dockerfile`):
  Overfin itself, with its data, the control panel on its own listener
  (private addresses only), and its own Jellyfin with Overfin's plugin
  beside it, in the same container. It runs inside its image only: it
  starts that Jellyfin and installs the plugin the image ships.
- `cmd/overfin-gateway` (the `overfin-gateway` image, `Dockerfile`): the
  part facing visitors. It reaches its backend through a socket beside it,
  or over the link a remote backend opens to it, and holds no data.

To run your changes, build both images and run them in the compose stack
([deploy/compose.yaml](../deploy/compose.yaml)): in the repository,
`docker build -t overfin-gateway:dev .` and
`docker build -f backend/Dockerfile -t overfin-backend:dev .` (the same
`--build-arg VERSION=…` for both: the backend and its gateways refuse two
versions), then
`OVERFIN_GATEWAY_IMAGE=overfin-gateway:dev` and
`OVERFIN_BACKEND_IMAGE=overfin-backend:dev` in the .env beside compose.yaml,
and `docker compose up -d`.

Go with the standard library and six dependencies (a TOML parser, a
pure-Go SQLite, the Go team's golang.org/x/crypto for the gateway's
certificates from Let's Encrypt, [msfp-go](https://github.com/msfp-io/msfp-go),
MSFP's engine, which brings filippo.io/edwards25519, the group arithmetic
inside the standard library's Ed25519, for MSFP's strict key and signature
checks, [reelmark](https://github.com/C0PT3R/reelmark), which finds
intros, recaps and end credits, and [reelid](https://github.com/C0PT3R/reelid),
which tells what a library's files are), besides overfin-web, which the backend bundles. CI runs formatting, vet, staticcheck, govulncheck, the tests
with the race detector, and a check that the API specification matches the
routes.


The control panel and the setup page are a Svelte app in `frontend/`, on
[Overfin UI](https://github.com/overfin/ui); `npm run check` and `npm run
build` there, and commit `internal/admin/dist`, which Go embeds.

---

[← Back to the README](../README.md)
