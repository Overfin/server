# Sign-in: identity providers and the control panel

## Signing in through your identity provider

Instead of Overfin's own sign-in, people can sign in through an OpenID
Connect provider (`identity.mode = "oidc"`), such as Authentik or Pocket
ID. A reverse proxy's forward auth isn't offered: visitors' headers reach
the backend through its gateway, so a proxy's identity headers couldn't be
told from a visitor's.

By hand: make a confidential OpenID client at your provider with the
redirect URL `https://media.example.org/api/v1/auth/callback`, allowed to
issue refresh tokens (usually the `offline_access` scope), then:

```toml
[identity]
mode = "oidc"

[oidc]
issuer = "https://auth.example.org/application/o/site/"
client_id = "overfin"
redirect_url = "https://media.example.org/api/v1/auth/callback"
```

with the client secret in `OVERFIN_OIDC_CLIENT_SECRET`, in the backend's
settings (the provider has to be reachable from the backend: it exchanges
the code; the browser comes back through the gateway). Anyone who can log
in at your provider gets an account, unless you set
`identity.required_group`, or make invitations required.

With a required group, let your provider send an ID token with the groups
claim on refresh too: Overfin takes a claim that's missing to mean no
groups, and without an ID token logins end within 12 hours.

With Pocket ID, add a `[connector]` (`kind = "pocketid"`,
`url = "https://auth.example.org"`) and set `OVERFIN_CONNECTOR_TOKEN` to
its `STATIC_API_KEY`: Overfin then sets up its own login client and the groups named in the settings there, and
invitation links lead to a sign-up link for the uses the invitation has
left (Pocket ID needs `ALLOW_USER_SIGNUPS=withToken`). That link goes
when its invitation is deleted or used up; deleting an invitation while
Pocket ID can't be reached is refused, so no link outlives it. Authentik's `[connector]`
(`kind = "authentik"`) serves only the import below: set the token to an
Authentik token of intent **API Token** (not an app password), for a user
allowed only to **view users**.

**Leaving your identity provider for Overfin's own sign-in?** While it's
still configured (with its `[connector]`), run
`overfin-backend -import-people` once: everyone it has, with an email, can then sign in
with that email, keeping their account, and the members of `admin.group`
stay admins on the site. With `identity.required_group` set, only the
provider's members of that group are imported; someone whose groups it
can't tell is left out, and counted among those left out. An email the
provider marks as unverified (Pocket ID says so), or one that two or more
of its people share, isn't imported: the output says how many shared
one. Then switch to `identity.mode = "managed"`.
Imported people have no password yet: they choose one with "Forgot your
password?", or you set one in the panel.

**Locked out?** `overfin-backend -set-password you@example.org` asks for a
new password and ends that account's other logins (with Docker:
`docker exec -it overfin-backend /overfin-backend -set-password you@example.org`).

**A public demo**, one account everyone shares: set `demo = true` in
`[site]`. Nobody can then change a password (nor get a reset link), delete
an account, change its language, add, change or remove profiles or their
PINs, or sign other devices out; the site shows those greyed out. The
wishlist is shown, wishes going nowhere. You still set passwords from the
panel or with `-set-password`. With `demo_email` and `demo_password` in
`[site]`, the shared account's, the sign-in page comes with both filled
in: visitors just sign in. Without `demo = true`, they're ignored.

## Signing a TV in with a code

With Overfin's own sign-in, a screen that's hard to type on signs in from
another device. On the sign-in page, "Sign in with another device" shows an
address (`/link` on your site), a code of 8 letters and a QR code of that
address with the code in it. Someone signed in on a phone or a computer opens
it, sees what it will do, and confirms; the screen is then signed in with
their account, with a login of its own. A code lasts 10 minutes and works
once, and only the screen that asked for it can use it. There's nothing to
set up, and it's in [SECURITY.md](../SECURITY.md) as rules 116 to 118.

With an identity provider, there are no codes for now.

## The control panel

The control panel is the backend's, on its own port (8081), whatever sign-in
the site uses, and answers only private addresses (your LAN, a VPN), never
through the gateway. That check reads the connection's address, which
Docker doesn't always keep (IPv6 through its userland proxy, rootless
Docker), so the compose file publishes 8081 on the LAN address only
(`OVERFIN_LAN_ADDRESS`): keep it there, never on every interface. It has its own login, a
username and a password made in the setup wizard, apart from the site's
accounts: an admin on the site, or a stolen site account, doesn't open it.
A forgotten password:

```sh
docker exec -it overfin-backend /overfin-backend -set-panel-password
```


---

[← Back to the README](../README.md)
