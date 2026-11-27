#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Builds the Ansible collection's tarball for one version into OUTDIR
# (lemano-lemano-VERSION.tar.gz). Needs ansible-galaxy. galaxy.yml in the
# repository is not changed: the version is written into a copy.
#
#   sh scripts/build-collection.sh 0.1.0-rc.3 build/collection
set -eu

[ $# -eq 2 ] || {
	echo "usage: $0 VERSION OUTDIR" >&2
	exit 2
}
version=$1
case $version in
*[!0-9A-Za-z.+-]* | '' | .* | -*)
	echo "not a version: $version" >&2
	exit 2
	;;
esac
mkdir -p "$2"
out=$(cd "$2" && pwd)

cd "$(dirname "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/lemano-collection.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

cp -R integrations/ansible/collection "$work/collection"
sed "s/^version: .*/version: $version/" integrations/ansible/collection/galaxy.yml >"$work/collection/galaxy.yml"
grep -q "^version: $version\$" "$work/collection/galaxy.yml" || {
	echo "galaxy.yml has no version line" >&2
	exit 1
}
ansible-galaxy collection build --force --output-path "$out" "$work/collection"
