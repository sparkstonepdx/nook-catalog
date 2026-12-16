# sveltia-additions

[Sveltia CMS Additions](https://sveltiacms.app/en/docs/additions) on a nook server instead of Cloudflare: users with a username and password and admin, editor and viewer roles, entry locks and who has an entry open, comments on entries, shared credentials, the Administration page, and several sites on one service.

Upstream it's a Cloudflare Worker with a Durable Object for storage. This runs that worker, unchanged, on [workerd](https://github.com/cloudflare/workerd), Cloudflare's open-source Workers runtime, with the Durable Objects' SQLite databases on the server's disk. Nothing is ported, so a newer Additions is a version change here, not code to keep in step with the CMS.

## Setting it up

1. Make the admin secret and keep it in a password manager: `openssl rand -base64 32`.
2. Install it from the Store with that as `ADMIN_SECRET`. It gets `cms-additions.<default domain>`.
3. In each site's `admin/config.yml`:

   ```yaml
   backend:
     name: github
     repo: owner/repo
     auth_type: additions
     base_url: https://cms-additions.example.com
   ```

4. Open the site's CMS and choose **Use Admin Secret**. The wizard makes the first admin, adds the site's domain to the allowed domains, and registers a GitHub App for the site, which you install on that one repository.

The rest is upstream's: [setup](https://sveltiacms.app/en/docs/additions/setup), [users](https://sveltiacms.app/en/docs/additions/users), [collaboration](https://sveltiacms.app/en/docs/additions/collaboration), [administration](https://sveltiacms.app/en/docs/additions/administration).

## Settings

| | |
|---|---|
| `ADMIN_SECRET` | At least 32 characters. It opens the setup wizard, and the key the stored secrets (the GitHub App's private key, shared credentials) are encrypted with is locked with it. If it's lost, set a new one here, open the wizard with it and choose **Start Over** (upstream's setup guide) |

Everything else is set in the CMS and kept in the database: allowed domains (Administration, **Domains**), users, sign-in methods, the GitHub App.

## How it runs

- **Runtime and worker:** `workerd` as Cloudflare released it and `@sveltia/cms-additions` bundled into one module, both pinned (`fetch.sh`, `worker/package-lock.json`) and embedded in the release binary. On start they're written to `~/bin/sveltia-additions` (150 MB, once per version). The server fetches nothing from npm or Cloudflare, at install or after.
- **In front:** this program listens on `$PORT` and passes every request to workerd on a Unix socket, WebSocket upgrades included. It sets `CF-Connecting-IP` from Caddy's `X-Forwarded-For`, as Cloudflare's edge would (the worker's rate limits count per client, and a client's own header is dropped), and workerd takes the scheme from Caddy's `X-Forwarded-Proto`, so the worker's own links are `https`.
- **Config:** `config.capnp` is upstream's `templates/cloudflare/wrangler.jsonc` in workerd's format: the `DURABLE_OBJECT` binding to `AdditionsDurableObject` with SQLite storage, `ADMIN_SECRET` from the environment, the same compatibility date.
- **Data:** `~/data/sveltia-additions`, a SQLite database per site, and one listing the sites. Back it up together with `ADMIN_SECRET`.
- **Several sites:** the first is at the root; others are at `/t/<ID>`, added in the wizard under **Manage Other Sites** (upstream's [several sites](https://sveltiacms.app/en/docs/additions/setup)). Each site's `base_url` includes its `/t/<ID>`.
- **Health:** `/version`, the worker's own, so an update whose worker doesn't start rolls back.
- **Stopping:** workerd waits for open connections before it ends, and a CMS tab's WebSocket stays open, so on a stop this program closes them and workerd ends within a couple of seconds.

## Email

Signing in with a link sent by email isn't wired to nook's mail relay. On Cloudflare the worker sends through an `EMAIL` binding (Cloudflare Email Service), which workerd doesn't have, and the worker has no SMTP sender for the relay's `SMTP_URL`. Upstream's other way needs no binding and should work here as it is: Resend or Postmark, with an API key set in Administration under **Sign-In**.

## Updating what's pinned

- **Additions:** change the version in `worker/package.json`, run `npm install --package-lock-only --ignore-scripts` there, check the release notes for a change to `wrangler.jsonc` (and make it in `config.capnp`), bump `VERSION`.
- **workerd:** change the tag and both sha256 sums in `fetch.sh`, bump `VERSION`.
- `./test.sh` fetches both for this machine and runs the real worker on the real runtime: the wizard's requests, a sign-in, a WebSocket and a lock, a second site, the rate limit per client, and a restart on the same data. The packages workflow runs it on every pull request.

## Licenses

This wrapper is MIT. Sveltia CMS Additions is MIT (Kohei Yoshino); workerd is Apache-2.0 (Cloudflare).
