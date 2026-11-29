# Useful to know when running Overfin

- **`overfin -check`** (with Docker: `docker exec overfin-backend /overfin-backend -check`) tests the configuration and what it points to (the
  secret key, Jellyfin, the identity provider) and says in plain words
  what's wrong, changing nothing.
- **Before migrating**: when an update brings database migrations, Overfin
  first copies the database next to it
  (`overfin.db.<date>-<time>.schema<N>.backup`, the same for each module's
  database in `modules/`), logs it (`the database copied before migrating
  it`), and keeps the last 3. A copy that fails stops it before anything is
  migrated. A copy holds what the database holds: keep it as private.
- **`SIGHUP`** reloads the configuration without dropping playbacks. Changing
  a setting that needs a restart refuses the whole reload: what's running
  stays. With compose, the file is read through a mount of its folder
  (`./overfin:/etc/overfin:ro`): a mount of the file alone keeps the old
  file after an editor saves a new one, and the reload then reads that.
- **Slow requests**: API requests that take over 300 ms (streams aside) are
  logged (`a slow request`, with the route's pattern, the time and, for
  images, how each was made, never who asked or for what), to see where speed is lost.
- **`-recover-tokens`** (with Docker the container won't start without its
  key: `docker compose run --rm -it backend -recover-tokens`) gets you going again if the secret key is lost
  (PINs and logins are reset, history is kept; TMDB's token, Seerr's key
  and the SMTP password set in the panel are given again there, a new webhook
  key is made in Notices, and
  pending registrations start over). It asks you to hand Overfin's Jellyfin
  over again, with an administrator's login, which nobody has once Overfin
  took it: Jellyfin's own "forgot password" gives one back, from its
  network. `POST /Users/ForgotPassword` with
  `{"EnteredUsername":"overfin-admin"}` writes a PIN to a
  `passwordreset*.json` file in Jellyfin's config folder;
  `POST /Users/ForgotPassword/Pin` with `{"Pin":"…"}` makes that PIN the
  password. `-recover-tokens` prints these steps too. **Not yet with the
  backend image**: there, Jellyfin runs inside the backend's container on
  127.0.0.1 only, and `-recover-tokens` stops before starting it, so these
  steps have nothing to reach. Keep the secret key's backup safe.
- **Locked out?** `overfin -set-password you@example.org` asks for a new
  password and ends that account's other logins (with Docker: `docker exec
  -it overfin-backend /overfin-backend -set-password you@example.org`).

---

[← Back to the README](../README.md)
