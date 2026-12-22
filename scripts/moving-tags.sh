#!/usr/bin/env bash
# Prints the moving tags (1.2, 1 and latest) that a release takes over, one per
# line. A release never takes a tag from a newer one: 1.2.1, published after
# 1.3.0, only gets 1.2.
#
# Usage: moving-tags.sh <version> < all published versions, one per line
set -euo pipefail

version=$1
minor=${version%.*}
major=${version%%.*}
versions=$({ cat; echo "$version"; } | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' | sort -V)

is_newest() { # <what the versions to compare with start with>
  [[ $(grep -E "^${1//./\\.}" <<<"$versions" | tail -n 1) == "$version" ]]
}

if is_newest "$minor."; then echo "$minor"; fi
if is_newest "$major."; then echo "$major"; fi
if is_newest ""; then echo latest; fi
