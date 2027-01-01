#!/bin/sh
# Called by nook when a binding goes: the login stops working; the database stays until you drop it.
set -eu
NAME="app_$(printf %s "$1" | tr - _)"
/usr/lib/postgresql/{version}/bin/psql -h "$HOME/data/run" -p "$PORT" -d postgres -v ON_ERROR_STOP=1 -qtAc "alter role $NAME nologin" >/dev/null
