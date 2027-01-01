#!/bin/sh
# Called by nook when an app moves to another Postgres (nook-admin migrate): its database, to stdout.
set -eu
NAME="app_$(printf %s "$1" | tr - _)"
exec /usr/lib/postgresql/{version}/bin/pg_dump -h "$HOME/data/run" -p "$PORT" -Fc --no-owner --no-privileges "$NAME"
