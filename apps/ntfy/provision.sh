#!/bin/sh
# Called by nook when an app is bound to notify: a topic named after the app, and a login (nook-APP) that may only
# publish to it. Subscribe to the topic in the ntfy app to get what it sends.
set -eu
APP="$1"
U="nook-$APP"
export NTFY_AUTH_FILE="$HOME/data/ntfy/auth.db"
mkdir -p "$HOME/data/ntfy"
if ! ./ntfy user list 2>&1 | grep -q "^user $U "; then
  NTFY_PASSWORD=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n') ./ntfy user add "$U" >/dev/null
fi
./ntfy access "$U" "$APP" write-only >/dev/null
TOKEN=$(./ntfy token add "$U" 2>&1 | grep -o 'tk_[A-Za-z0-9]*' | head -n 1)
if [ -z "$TOKEN" ]; then
  echo "ntfy didn't make a token for $U" >&2
  exit 1
fi
echo "NOTIFY_URL=http://127.0.0.1:$PORT/$APP"
echo "NOTIFY_TOKEN=$TOKEN"
