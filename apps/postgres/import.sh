#!/bin/sh
# Called by nook when an app moves here from another Postgres: its database from stdin, into the empty one
# provision.sh just made, owned by the app's login. Refuses a database that already has tables.
set -eu
NAME="app_$(printf %s "$1" | tr - _)"
BIN=/usr/lib/postgresql/{version}/bin
TABLES=$("$BIN/psql" -h "$HOME/data/run" -p "$PORT" -d "$NAME" -v ON_ERROR_STOP=1 -qtAc \
  "select count(*) from pg_class c join pg_namespace n on n.oid = c.relnamespace where c.relkind in ('r', 'p', 'v', 'm', 'S') and n.nspname not in ('pg_catalog', 'information_schema') and n.nspname not like 'pg_toast%'")
if [ "$TABLES" != 0 ]; then
  echo "$NAME already has $TABLES tables here; not mixing the copy into it" >&2
  exit 1
fi
exec "$BIN/pg_restore" -h "$HOME/data/run" -p "$PORT" -d "$NAME" --no-owner --no-privileges --role="$NAME" --exit-on-error --single-transaction
