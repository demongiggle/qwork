#!/bin/sh
set -eu
dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
export QWORK_PORTABLE=1
exec "$dir/bin/qwork" "$@"
