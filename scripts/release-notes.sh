#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# Prints the notes of a release: its section of CHANGELOG.md, without the
# heading. A release candidate gets the section of the version it leads
# to (v0.1.0-rc.1 gets 0.1.0). Fails when the section is missing or empty.
#
#   sh scripts/release-notes.sh v0.1.0 >notes.md
set -eu

[ $# -eq 1 ] || {
	echo "usage: $0 TAG" >&2
	exit 2
}
version=${1#v}
version=${version%%-*}
changelog=$(dirname "$0")/../CHANGELOG.md

notes=$(awk -v v="$version" '
	/^## / { if (found) exit; if ($2 == v) { found = 1; next } }
	found { print }
' "$changelog")
[ -n "$(printf '%s' "$notes" | tr -d '[:space:]')" ] || {
	echo "CHANGELOG.md has no notes for $version" >&2
	exit 1
}
printf '%s\n' "$notes" | sed '/./,$!d'
