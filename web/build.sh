#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")"
cd jiewai
pnpm install --frozen-lockfile
pnpm run build

if [ ! -s ../build/jiewai/index.html ]; then
    printf 'Missing Jiewai API frontend build output\n' >&2
    exit 1
fi
