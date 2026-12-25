# NetBird for nook

[NetBird](https://netbird.io), a private network between your devices and servers over WireGuard, as a nook catalog app. This is the server: devices log in to it, find each other through it, and then talk directly where they can. Where they can't, their traffic goes through it, still encrypted between them.

Needs nook 1.64 or later, for gRPC and a public UDP port.

## Installing it

1. Install it from the Store with an email and a password (at least 8 characters). That makes the first login, its owner. Later changes to those two settings do nothing: change the login in the dashboard.
2. Open UDP port 3478 to the server if your provider or `ufw` filters it. nook lets the app listen there, but doesn't manage the firewall in front. Devices use it to find their own public address (STUN); without it more traffic goes through the server.
3. Open the site, log in, and add devices. In a NetBird client, set the management URL to the site's address, `https://netbird.example.com`.

Leave the app's **Nook login** switch off: NetBird's clients can't get past it.

## A TrueNAS box, and the network behind it

1. In NetBird, make a setup key (Settings, Setup Keys).
2. In TrueNAS, install the **NetBird Client** app with that key, your site's address as the management URL, and **Host Network** on.
3. In NetBird, add a network with the TrueNAS peer as its routing peer, and your home subnet (or only the NAS's own address) as a resource. Give the people who need it access with a policy.

Use the NAS's usual home address from then on. Its NetBird address belongs to the app's container, not to TrueNAS.

## What runs

NetBird's own combined server (management, signal, relay, logins, STUN) and its dashboard, built by `fetch.sh` from the commits pinned there, as one process on the site's port. NetBird publishes them only as Docker images. `server.patch` changes four things:

- The dashboard is served from the same port. NetBird runs it in a container of its own, behind a proxy.
- It listens on `127.0.0.1` only, and on nothing but the site's port and STUN. NetBird's build also opens 33073, 9000 and 9090 on every address, which Docker normally hides.
- The first login comes from the settings, before the server answers anyone. NetBird otherwise makes the first visitor its owner.
- The metrics and health check ports are gone. nook checks the login service's discovery page instead.

Two of NetBird's defaults are off: anonymous usage metrics, and looking for a new location database at each start (which stops the server from starting when NetBird's site is down).

## Location data

On its first start it downloads a location database from pkgs.netbird.io, for showing where devices are and for rules by country. The first start fails if it can't. To do without it, set `NB_DISABLE_GEOLOCATION=true` in the app's settings.

## Data

All in `~/data`: the SQLite databases (`store.db`, `idp.db`, `events.db`, `access_logs.db`), `config.yaml` (written again at each start) and `secrets.json`. The database is encrypted with a key from `secrets.json`, so one is no use without the other. nook's backups carry both.

## A newer NetBird

1. Change the versions and commits in `fetch.sh`. The dashboard has its own versions; take the newest from around the server's release.
2. Run `./test.sh`: it builds the server and checks its pages, that setup is closed, and what it listens on.
3. Set `VERSION` to NetBird's version with the last number times 100: `v0.86.2` is `v0.86.200`. A change to this package alone adds one: `v0.86.201`.

## License

AGPL-3.0, as NetBird's server and dashboard are. The source of a release is this folder at its tag, with the NetBird commits `fetch.sh` names.
