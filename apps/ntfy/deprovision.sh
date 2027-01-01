#!/bin/sh
# Called by nook when a notify binding goes: its login and tokens go; the topic's messages stay until they expire.
set -eu
export NTFY_AUTH_FILE="$HOME/data/ntfy/auth.db"
./ntfy user del "nook-$1" >/dev/null 2>&1 || true
