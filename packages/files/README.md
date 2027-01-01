# files

File storage for the apps on a nook server: APKs, installers, release downloads. CI (or you) uploads with the app's `NOOK_TOKEN`. People with a nook login download. A public file has a link anyone can use, for as long as it stays public, and a share link lets anyone download one file until it expires. Each app has its own folder, `/f/<app>/...`, and only that app's token can change it. A project with no nook app gets a folder with a token you make on the dashboard.

Needs nook 1.86 or later: the app asks for nook's login itself (`"auth": "nook-login"`), so its Nook login switch is on from the start, and nook makes its tokens (`"tokens"`). Until the dashboard's address is set, only tokens and share links get in.

## Upload from CI

```yaml
- name: Publish the APK
  run: |
    curl -fsS -H "Authorization: Bearer $NOOK_TOKEN" -T app/build/outputs/apk/release/app-release.apk \
      "https://files.example.com/v1/files/android/kinlog-${GITHUB_REF_NAME}.apk?alias=kinlog.apk"
  env:
    NOOK_TOKEN: ${{ secrets.NOOK_TOKEN }}
```

The response has the file's `url`, `size` and `sha256`. `?alias=kinlog.apk` also puts it at a stable name in the same folder, so `https://files.example.com/f/kinlog/android/kinlog.apk` is always the latest.

## Public files

Add `&public=1` to the upload and the file, and its alias, get a link for anyone: `publicUrl` (and `aliasPublicUrl`) in the response, `https://files.example.com/p/kinlog/android/kinlog.apk`. A path stays public until it's made private, so the next upload to `kinlog.apk` without `public` keeps the same public link serving the new file. New version files like `kinlog-1.5.0.apk` are private unless asked. On the page, each file has a **Public** switch and **Delete**, which asks once more first.

```yaml
- run: |
    curl -fsS -H "Authorization: Bearer $NOOK_TOKEN" -T out/app.apk \
      "https://files.example.com/v1/files/android/kinlog-${GITHUB_REF_NAME}.apk?alias=kinlog.apk&public=1"
```

`/p/...` answers 404 for a private file, the same as a missing one. Deleting a file ends its public link; uploading to the path again starts private.

## Share a file

Open the site and log in: every app's files are listed, each with **Share** and a choice of 1 hour, 1 day, 7 days or 30 days. The link, `/s/<id>`, works for anyone until then. **Share links** lists the live ones, with **Stop sharing**. A share follows its path, so sharing `kinlog.apk` serves whatever is the latest until the link expires.

From CI, with the token (the app's own files only):

```sh
curl -fsS -H "Authorization: Bearer $NOOK_TOKEN" -H "Content-Type: application/json" \
  -d '{"path": "android/kinlog.apk", "hours": 24}' https://files.example.com/v1/shares
```

## Tokens for a laptop or another project

For a laptop, a device or a project that has no nook app, and so no `NOOK_TOKEN`: open **Tokens** on your nook dashboard, choose Files, and make one for an app or for a name you reserve. It works on that folder only, `/f/<name>/...`:

| Scope | |
|---|---|
| `read` | list and download, and see the share links |
| `write` | upload, delete, share and make public |

A token that uploads and nothing else needs only `write`. Revoke it on the dashboard.

```sh
curl -fsS -H "Authorization: Bearer $FILES_TOKEN" -T out/almanac.apk \
  "https://files.example.com/v1/files/android/almanac-1.2.0.apk?alias=almanac.apk"
```

Everywhere this page says "token", one of these works too, if it has the scope.

Before 0.6 this site made its own tokens (`files_...`). They still work, with everything allowed in their folder. The page lists them, with **Revoke**, until the last one is gone. Ten wrong tokens from one address in ten minutes and that address waits.

## Uploads over S3, for a website's CMS

Files speaks the part of Amazon's S3 API that a CMS's media library uses, so a site can keep its photos and documents here instead of in its repo. Each folder is a bucket.

1. On the Files page, under **S3 keys**, say what the key is for, name the folder, and choose **Anyone can see what it uploads** for a public website.
2. Copy the secret. It's shown once. The other settings are there to copy too.

In Sveltia CMS, that's the `aws_s3` media library with an `endpoint`:

```yaml
media_libraries:
  aws_s3:
    label: Files # the name editors see
    access_key_id: EC5602DA31260A7994E8
    bucket: my-website
    region: auto # needed, but any value works
    endpoint: https://files.example.com/s3
    public_url: https://files.example.com/p/my-website
```

The secret doesn't go in the config. The CMS asks each editor for it once, or an admin stores it in Sveltia CMS Additions.

From a script, `curl` signs requests itself:

```sh
curl -fsS -T flyer.pdf --user "$KEY_ID:$SECRET" --aws-sigv4 "aws:amz:auto:s3" https://files.example.com/s3/my-website/flyer.pdf
```

- **What works:** list (`list-type=2`, with `prefix`, `delimiter` and pages), download, upload, copy, delete, and empty folders. Checked with Sveltia CMS 5.28 and curl. Uploads in signed chunks or several parts, and making buckets, aren't supported.
- **What a key can do:** list, read, upload and delete in its own folder, and nothing anywhere else. **Revoke** on the page ends it at once.
- **Public or private:** a key made for public uploads makes each file public. Another key leaves a file as it was, and new ones private. `x-amz-acl: public-read` or `private` decides for one upload. A renamed file stays as it was.
- **From a browser on any site:** allowed, since nothing gets in without a signature.
- **Why these keys aren't on nook's dashboard:** nook keeps only a hash of each token, and checking an S3 signature takes the secret itself. It's in `$HOME/data/s3-keys.json`, readable only by this app, and in its backups, which are encrypted.

## API

| | | |
|---|---|---|
| `PUT /v1/files/PATH` | token | the body is the file; `?alias=NAME` also puts it at NAME beside it; `?public=1` or `0` sets both public or private. Replaces a file at PATH |
| `GET /v1/files` | token or login | a token gets its app's files; a login every app's, each with `app` (`?app=A` for one) |
| `GET /v1/files/PATH` | token | one file's details |
| `DELETE /v1/files/PATH` | token or login | removes it, with `?app=A` for a login; its public link and share links end (an alias is its own file and stays) |
| `GET /f/APP/PATH` | token or login | the file; a token reads only its own app's |
| `POST /v1/shares` | token or login | JSON `{"path", "hours"}`, plus `"app"` with a login. `hours` is 1 to 720, 168 if left out. Returns `id`, `url`, `expires` |
| `GET /v1/shares` | token or login | the live links: a token its app's, a login all of them |
| `DELETE /v1/shares/ID` | token or login | stops a link |
| `POST /v1/public` | token or login | JSON `{"path", "public": true}` (plus `"app"` with a login): makes a file public or private. Returns the file with `publicUrl` |
| `GET /v1/tokens` | login | the tokens made here before 0.6: `id`, `label`, `folder`, `by`, `created`, `used` (to the hour) |
| `DELETE /v1/tokens/ID` | login | revokes one |
| `GET /v1/s3-keys` | login | the S3 keys: `id`, `label`, `folder`, `public`, `by`, `created`, `used` (to the hour) |
| `POST /v1/s3-keys` | login | JSON `{"folder", "label", "public"}`. Returns the key with its `secret`, `endpoint` and `publicUrl` |
| `DELETE /v1/s3-keys/ID` | login | revokes one |
| `/s3/FOLDER`, `/s3/FOLDER/PATH` | S3 key | the S3 API, above |
| `GET /p/APP/PATH` | open | a public file; 404 otherwise |
| `GET /s/ID` | open | the shared file; 410 once the link has expired |

- **Who:** a login is a nook dashboard user allowed on the Files app (admins, or users given it). They see every app's files. A token sees only its own app's, or its folder's.
- **Paths:** up to 8 parts, each up to 200 bytes, with any letters, spaces and punctuation but `\`. None starts with a dot.
- **Downloads:** ranges work, so an interrupted download resumes. They send `X-Checksum-SHA256`. Public files are cached for 5 minutes. Share links send `noindex` and no referrer.
- **What opens in place:** images, video, audio, PDF, plain text and JSON. Everything else downloads as an attachment, including APKs and HTML. Nothing served can run script on this origin.
- **APKs:** sent as `application/vnd.android.package-archive`, so Android offers to install them.

## Settings

| | Default | |
|---|---|---|
| `FILES_MAX_MB` | 2047 | largest upload; 2047 is the most, since nook caps any one file an app writes at 2 GB |
| `FILES_URL` | `https://{site_host}` | the base of the URLs uploads and shares return |

Files are in `$HOME/data/files`, their checksums in `$HOME/data/meta`, share links in `$HOME/data/shares`, S3 keys in `$HOME/data/s3-keys.json`, tokens from before 0.6 (their hashes) in `$HOME/data/tokens.json`.

## Development

`go test ./...` covers upload, alias, downloads with a login, a token and neither, ranges, checksums, per-app lists and deletes, public files (upload, aliases keeping it, who may, private looking missing, delete ending it), share links (making, limits, who may, expiry, stopping), tokens from the dashboard (what each scope allows, everything refused outside their folder), older tokens (the same, revoking, wrong tokens per client), S3 (Amazon's own worked signature, uploads, lists by page and folder, renames, who can see what, and everything a bad or borrowed signature should be refused), the page, refused paths, the size limit, and HTML that downloads instead of running.
