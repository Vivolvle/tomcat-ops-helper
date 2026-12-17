#!/bin/sh
set -eu
cd "$(dirname "$0")"
umask 077
if grep -q 'REPLACE_WITH_LONG_RANDOM_STRING' config.json; then
  echo 'Edit config.json before starting (server_url, token, unique client_id, paths, service_name).' >&2
  exit 1
fi
[ -x ./helper ] || chmod u+x ./helper
exec ./helper -config ./config.json
