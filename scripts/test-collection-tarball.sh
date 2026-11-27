#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Installs the collection from a tarball into a temporary folder and checks
# that Ansible finds the record callback in it. Without an argument, the
# tarball is built from the repository first. Needs ansible-core.
#
#   sh scripts/test-collection-tarball.sh [lemano-lemano-VERSION.tar.gz]
set -eu

work=$(mktemp -d "${TMPDIR:-/tmp}/lemano-collection-test.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

if [ $# -ge 1 ]; then
	tarball=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
else
	sh "$(dirname "$0")/build-collection.sh" 0.0.0-test "$work/build"
	tarball=$work/build/lemano-lemano-0.0.0-test.tar.gz
fi

ansible-galaxy collection install "$tarball" -p "$work/collections"
ANSIBLE_COLLECTIONS_PATH=$work/collections ansible-doc -t callback lemano.lemano.record >"$work/doc.txt"
grep -q 'lemano.lemano.record' "$work/doc.txt" || {
	echo "ansible-doc did not find lemano.lemano.record" >&2
	exit 1
}
echo "the collection installs from $(basename "$tarball") and its callback is found"
