#!/bin/sh
set -eu

[ "$#" -gt 0 ] || { printf 'short-entrypoint: command is required\n' >&2; exit 78; }

# Render the Kalip configuration, then hand over to the command.
/usr/local/bin/kalip-init --mode 0600
exec "$@"
