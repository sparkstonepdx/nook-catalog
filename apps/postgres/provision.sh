#!/bin/sh
# Called by nook when an app is bound: a login and a database of its own, and its DATABASE_URL.
set -eu
APP="$1"
BIN=/usr/lib/postgresql/{version}/bin
NAME="app_$(printf %s "$APP" | tr - _)"
PW=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
q() { "$BIN/psql" -h "$HOME/data/run" -p "$PORT" -d postgres -v ON_ERROR_STOP=1 -qtAc "$1"; }
if [ "$(q "select 1 from pg_roles where rolname = '$NAME'")" = 1 ]; then
  q "alter role $NAME with login password '$PW'" >/dev/null
else
  q "create role $NAME login password '$PW'" >/dev/null
fi
[ "$(q "select 1 from pg_database where datname = '$NAME'")" = 1 ] || q "create database $NAME owner $NAME" >/dev/null
echo "DATABASE_URL=postgres://$NAME:$PW@127.0.0.1:$PORT/$NAME"
