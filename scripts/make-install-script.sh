#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Writes the install script of one release: scripts/install.sh with the
# release's version and the SHA-256 of each of its four archives, taken
# from the release's checksums.txt.
#
#   sh scripts/make-install-script.sh dist/checksums.txt dist/install.sh
set -eu

[ $# -eq 2 ] || {
	echo "usage: $0 CHECKSUMS OUTPUT" >&2
	exit 2
}
sums=$1
out=$2
template=$(dirname "$0")/install.sh

archive='lemano_(.+)_(linux|darwin)_(amd64|arm64)\.tar\.gz'
versions=$(grep -E "^[0-9a-f]{64}  $archive\$" "$sums" | sed -E "s/^[0-9a-f]{64}  $archive\$/\\1/" | sort -u)
case $versions in
'' | *'
'*)
	echo "$sums must list the archives of exactly one version" >&2
	exit 1
	;;
esac
version=$versions

data=$(grep -E "^[0-9a-f]{64}  lemano_${version}_(linux|darwin)_(amd64|arm64)\.tar\.gz\$" "$sums" | sort -k 2)
[ "$(printf '%s\n' "$data" | wc -l)" -eq 4 ] || {
	echo "$sums must list the four archives of $version" >&2
	exit 1
}

begin=$(grep -n '^# BEGIN release data$' "$template" | cut -d : -f 1)
end=$(grep -n '^# END release data$' "$template" | cut -d : -f 1)
{
	sed -n "1,${begin}p" "$template"
	printf "version=%s\nchecksums='\n%s\n'\n" "$version" "$data"
	sed -n "${end},\$p" "$template"
} >"$out.tmp"
sh -n "$out.tmp"
mv "$out.tmp" "$out"
