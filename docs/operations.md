# Useful to know when running Overfin

- **`overfin-backend -check`** (with Docker: `docker exec overfin-backend /overfin-backend -check`) tests the configuration and what it points to (the
  secret key, the database, the identity provider) and says in plain words
  what's wrong, changing nothing.
- **Before migrating**: when an update brings database migrations, Overfin
  first copies the database next to it
  (`overfin.db.<date>-<time>.schema<N>.backup`, the same for each module's
  database in `modules/`), logs it (`the database copied before migrating
  it`), and keeps the last 3. A copy that fails stops it before anything is
  migrated. A copy holds what the database holds: keep it as private.
- **`SIGHUP`** reloads the configuration without dropping playbacks. Changing
  a setting that needs a restart refuses the whole reload: what's running
  stays. With Pocket ID, a reload changing what Overfin gave it (`oidc.client_id`,
  the client secret, `oidc.redirect_url`, `identity.required_group`) gives
  it again first: Pocket ID refusing or out of reach refuses the reload. With compose, the file is read through a mount of its folder
  (`./overfin:/etc/overfin:ro`): a mount of the file alone keeps the old
  file after an editor saves a new one, and the reload then reads that.
- **Slow requests**: API requests that take over 300 ms (streams aside) are
  logged (`a slow request`, with the route's pattern, the time and, for
  images, how each was made, never who asked or for what), to see where speed is lost.
- **`-recover-tokens`** (with Docker the container won't start without its
  key: `docker compose run --rm -it backend -recover-tokens`) gets you going again if the secret key is lost
  (PINs and logins are reset, history is kept; federation starts afresh
  under new keys, and peers pair again; TMDB's token and the SMTP
  password set in the panel are given again there, a new webhook
  key is made in Notices, and
  pending registrations start over). Keep the secret key's backup safe.
- **Locked out?** `overfin-backend -set-password you@example.org` asks for a new
  password and ends that account's other logins (with Docker: `docker exec
  -it overfin-backend /overfin-backend -set-password you@example.org`).

---

[← Back to the README](../README.md)
