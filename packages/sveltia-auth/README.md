# sveltia-auth

Signs people in to [Sveltia CMS](https://github.com/sveltia/sveltia-cms) (and Decap CMS) with GitHub, for sites whose CMS edits a GitHub repository. A Go port of [sveltia-cms-auth](https://github.com/sveltia/sveltia-cms-auth), the Cloudflare Worker Sveltia recommends: the same routes and messages, so a site's config doesn't change.

## Setting it up

1. Install it from the Store. It gets `cms-auth.<default domain>`.
2. Make a GitHub OAuth app (Settings → Developer settings → OAuth Apps) or a GitHub App. Its callback URL is `https://cms-auth.<default domain>/callback`.
3. Give the app its client ID and secret, and `ALLOWED_DOMAINS`: the sites that may sign in through it.
4. In each site's `admin/config.yml`:

   ```yaml
   backend:
     name: github
     repo: owner/repo
     base_url: https://cms-auth.example.com
   ```

## Settings

| | |
|---|---|
| `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET` | From the OAuth app or GitHub App |
| `ALLOWED_DOMAINS` | Hostnames that may sign in, comma-separated, `*` for any part (`example.com, *.example.org`). A token only goes to a page on one of them. Without it any site can get a token through this, and GitHub doesn't ask again once someone has allowed the app, so set it |
| `GITHUB_HOSTNAME` | A GitHub Enterprise Server's hostname. Default `github.com` |
| `GITHUB_ALLOW_WORKFLOW_SCOPE` | `true` lets a site ask for the `workflow` scope (to edit GitHub Actions workflows) with Sveltia's `auth_scope` |

## Routes

| | |
|---|---|
| `GET /auth`, `/oauth/authorize` | The CMS opens it in a popup: checks the site, sends the popup to GitHub with a CSRF token in a cookie |
| `GET /callback`, `/oauth/redirect` | GitHub's redirect back: trades the code for a token and hands it to the CMS window, only if that window's site is allowed (checked by the browser's own message origin, which can't be forged) |
| `POST /auth`, `/oauth/access_token` | A GitHub App's token refresh (its user tokens expire after 8 hours) |
| `GET /` | What this is and the config to use |
| `GET /health` | `ok` |
