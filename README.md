# nook catalog

The official catalog for the [nook](https://github.com/sparkstonepdx/nook) store. Apps listed here show a green **Verified** check on every nook dashboard.

Anyone can run a community catalog the same way: copy this repo, swap in your own apps and key, and people add it on their Store page under **Catalogs** by typing `owner/repo`. Their dashboard names your catalog on every app that comes from it.

## How it works

1. One file per app in `apps/`.
2. The `catalog` workflow, daily and on every push, runs nook's `catalog-build`. For each app it finds the release on GitHub (the latest, or `source.tag`), picks the asset for each architecture, downloads it and pins its sha256. It pins each image in `images/` the same way.
3. It signs `index.json` with this catalog's key and publishes `index.json`, `index.json.sig`, `catalog.pub` and `images/` to the `dist` branch.
4. A server fetches those from `https://raw.githubusercontent.com/OWNER/REPO/dist/` and checks the signature. A community catalog's key is pinned when it's added, so a later key change is refused. The official key is compiled into nook.
5. On install, the server checks each download against its pinned hash and takes the `binary` out in memory. It deploys it as a normal site with `files` and a generated `nook.json`, running as the app's own user. Root never unpacks the archive onto disk.

## Setting up a catalog (once)

1. Make the signing key from the repo root, with `gh` logged in: `sh scripts/setup-catalog-key.sh`. The private half goes straight into the `CATALOG_SIGNING_KEY` secret and is never written to disk. The public half is written to `catalog.pub`.
2. Commit `catalog.pub` and push. The workflow publishes the `dist` branch.
3. For the official catalog only: copy `catalog.pub` into nook's `internal/update/catalog.pub`, so servers trust it.

## Apt repositories

`repos.json` defines each third-party apt repository once, pinned by its signing key's full fingerprint: `{"pgdg": {"url": "https://apt.postgresql.org/pub/repos/apt", "suite": "{codename}-pgdg", "components": ["main"], "key": "B97B…4CF8", "keyUrl": "https://www.postgresql.org/media/keys/ACCC4CF8.asc"}}`. Servers fetch the key, check the fingerprint, and use it for that repository alone.

## App fields

| Field | |
|---|---|
| `id`, `name`, `description`, `homepage`, `license` | Shown in the Store |
| `screenshots` | Up to 6 of `{"path": "images/<id>/<file>.png", "alt": "what it shows"}`, PNG or JPEG under 1 MB. Alt text is required. 1280 × 800 reads well on phones and desktops |
| `icon` | `{"path": "images/<id>/icon.png"}`, square. Without one the app shows its initial |
| `repo` | The original project's source; defaults to `source.github` |
| `kind` | `web` (the default; gets `site`'s hostname), `service`, or `cron` (with `schedule`) |
| `site` | The default site name: `ntfy` becomes ntfy.&lt;default domain&gt; |
| `binary` | The executable's file name inside the release asset |
| `files` | Other files for the site folder. Put them in a folder beside the entry, under the name they have on the server: `apps/ntfy/run` for `apps/ntfy.json` (nook 1.86+ builds it). Short ones can be text here instead. A web app needs `run`, which gets `$PORT`, `$SITE_HOST` and `$HOME/data` |
| `env` | Fields asked for at install: `key`, `desc`, `default` (may use `{site_host}` and `{site}`), `secret`, `required` |
| `needs` | Shared services, bound automatically when exactly one provider is ready |
| `health` | A path that answers under 400 when the app is up; an update that fails it rolls back |
| `memory`, `cpu` | The app's limits |
| `source.github`, `source.assets` (GOARCH to regexp), `source.format` (`tar.gz`, `zip` (nook 1.7+), `gz`, `raw`), `source.tag` | Where releases come from |
| `source.tagPrefix` | For a repo that releases several apps: the newest release whose tag starts with it (`push-` picks `push-v0.1.0`). The version is the tag without the prefix. nook 1.20.1+ `catalog-build` |
| `apt`, `versions`, `mask`, `provides` | An app from Debian packages instead of a release binary (needs nook#96; this catalog only): `apt.packages` (may use `{version}`), `apt.repo` (a name in `repos.json`), `versions` (majors; each installs as its own app, `postgres-17`), `mask` (the distro's own units, which nook runs itself), and `provides` for a service (with `provision`/`deprovision` scripts in `files`) |
| `tasks` | Processes and threads the app may run, all together (default 256), set on install like `memory` and `cpu`: `"4096"` for a build runner. nook 1.60+ |
| `backup` | What a backup does with the app, as in `nook.json`: `{"skip": ["data/cache"]}` leaves folders out, `{"run": "./backup.sh"}` runs a script from `files` first. Older nook ignores it |
| `serverPackages` | Distro packages an app with its own binary needs on the server, installed with apt on install and every update and never removed: `["build-essential", "unzip"]`. This catalog only (nook 1.58+; older nook installs the app without them) |
| `experimental` | `true` for an app that's new or little tested: the store and this catalog's site mark it. Nothing else changes. Remove it once the app has proven itself |
| `nook` | The oldest nook the entry works on: `"1.64.0"`. Older servers list the app and say which version it needs, or skip it (before 1.64) |
| `ports` | Public ports the app listens on itself, granted on install: `[25, 993]`, or `"3478/udp"` for UDP (nook 1.64+, so set `nook`) |
| `grpc` | `true`: gRPC requests reach the app over h2c on the same `$PORT` (nook 1.63+, so set `nook`) |
| `listen` | `"any"`: may listen on ports outside nook's app range, for CI runners (nook 1.22+) |
| `auth`, `open` | `"auth": "nook-token"` lets in only requests with a deploy token from the server; `"nook-login"` also lets in dashboard users allowed on the app (nook 1.25+); `open` lists paths that skip either (nook 1.20+) |
| `ownTokens` | `true`, with `auth`: a token that isn't nook's reaches the app in `Authorization`, for the app to check itself (nook 1.56+) |
| `tokens` | With `auth`: nook makes and checks tokens for the app, on the dashboard: `{"for": ["app", "name", "all"], "scopes": {"read": "List and download files"}}`. The app gets what the token is for and its scopes, in `X-Nook-Token-For` and `X-Nook-Token-Scopes`, and decides what they allow (nook 1.66+, so set `nook`) |

Try a new entry on a server (`nook-admin store install ID`) before relying on it. The health check and rollback guard updates, not first installs.

## Packages

First-party apps can live here, in `packages/<name>/`, instead of a repo of their own. The `packages` workflow tests each one on pull requests. On main, when a package's `VERSION` has no release yet, it builds linux amd64 and arm64, releases them as `<name>-<version>` (for example `push-v0.1.0`), and runs the catalog workflow. The app's entry points at this repo with `"tagPrefix": "<name>-"`. To release, change `VERSION` in a pull request.

| Package | |
|---|---|
| [`registry`](packages/registry) | A private npm registry: your scope's private packages with `NOOK_TOKEN`, its public ones passed through from npmjs.org |
| [`files`](packages/files) | File storage per app (APKs, installers): upload with `NOOK_TOKEN`, download with a nook login, make files public or share a link that expires. S3-compatible, for a website's CMS |
| [`directory`](packages/directory) | A public page of the apps you list on the dashboard, from their own manifests; installable as a launcher |
| [`runners`](packages/runners) | GitHub Actions runners for an organization or a repository, each for one job, in nook's sandbox |
| [`push`](packages/push) | Web Push for every app on the server: VAPID keys per app from CI with `NOOK_TOKEN`, send handles for browsers, scheduled pushes |
| [`reports`](packages/reports) | Error reports from every app on the server: repeats grouped into one problem, a notice for new ones, read behind your nook login |
| [`sveltia-additions`](packages/sveltia-additions) | Sveltia CMS Additions (users and roles, entry locks, comments, shared credentials) self-hosted: Sveltia's own worker, unchanged, on workerd |
| [`netbird`](packages/netbird) | [NetBird](https://netbird.io), a private network between your devices over WireGuard: its server and dashboard, built from its source as one process on one port |

## The storefront

`site/` is a small Solid 2 site prerendered from the signed `index.json`: a page for the catalog and one per app, with **Install on nook**. That button asks for your dashboard's address once (only the browser keeps it) and opens the install sheet there, at `/store/install?app=ID`. A community copy links with `&source=owner/repo`, and the dashboard offers to add that catalog first.

The workflow builds it on every run and deploys it to a nook server when the `NOOK_TOKEN` secret is set. A token from nook 1.6 on carries the server's address; with an older one, also set the `NOOK_URL` variable. `NOOK_SITE` picks the site name: `catalog` by default, so catalog.<default domain>. Pull requests get a preview. Locally: `cd site && npm ci && npm run dev`, or `npm run build` with `INDEX=../index.json` for a built index.
