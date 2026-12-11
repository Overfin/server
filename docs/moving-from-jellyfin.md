# Moving people over from Jellyfin

In the control panel, on Registration, give your other Jellyfin's address
under "History from another server", let everyone sign in (with Overfin's
own sign-in, add them in the panel or invite them; with an identity
provider, give them a login there), and announce it. On their first visit,
or later from their account page, people choose to bring their history
and enter their old username and password once: what they watched, where
they stopped and their favorites are copied into their profile here.
Nothing changes on your other server, so both can run side by side for as
long as you like. An account there is copied into one account here only,
even once that account is deleted; an admin can allow another copy from
the account's page on People. A plain `http://` address works only on
the same machine or your local network (passwords would otherwise cross
the internet in clear): use `https://` for a server elsewhere.

Overfin never names Jellyfin to the people using your site: speak of their
"previous account", or your old service's name.


---

[← Back to the README](../README.md)
