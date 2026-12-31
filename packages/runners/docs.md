# GitHub Actions runners

These runners take jobs for **{{setting:GITHUB_SCOPE}}**, up to {{setting:RUNNERS}} at once. Each one runs a single job, cleans up, and registers with GitHub again.

## Use them in a workflow

```yaml
runs-on: [self-hosted, {{setting:RUNNER_LABELS}}]
```

Only use them for your own repositories. A job can run anything, and all jobs share one user and its files.

## Turn off GitHub's cache

All jobs already share their Go and pnpm downloads, so GitHub's cache only makes each job download a second copy:

```yaml
- uses: actions/setup-go@v5
  with:
    go-version: stable
    cache: false
- uses: actions/setup-node@v4
  with:
    node-version: 24 # and no "cache: pnpm"
```

The shared folder grows over time. To empty it, run a job with this while no other jobs are running:

```sh
go clean -cache -modcache
pnpm store prune
```

## Add build tools

Jobs can't use `sudo`, `apt-get install` or Docker. Get Debian packages this way instead:

- **For every job:** list them in the app's `TOOLS` setting. It's now: {{setting:TOOLS}}
- **For one workflow:** add a step.

```yaml
- run: nook-tools add protobuf-compiler
```

## If the runners aren't listed in GitHub

1. Look at the app's output on its page in nook. It says what went wrong and when it will try again.
2. If it says "registering", check `GITHUB_SCOPE` and that `GITHUB_TOKEN` hasn't expired.
3. If jobs stop partway, the app may be out of memory. Raise its memory limit, or lower `RUNNERS`.
