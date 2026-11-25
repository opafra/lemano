#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Installs packages from a dated snapshot of the distribution's archive, so
# that an image built later holds the package versions it held when the
# snapshot was taken, whatever the archive has published since. The golden
# documents record those versions.
#
#   APT_SNAPSHOT=20261005T000000Z sh apt-snapshot.sh PACKAGE...
#
# APT_SNAPSHOT is a UTC time, YYYYMMDDTHHMMSSZ; the Dockerfiles take it from
# a build argument. The distribution is read from /etc/os-release. The
# image's own apt configuration is left as it is: the snapshot sources live
# in a temporary folder that apt is pointed to for this one run.
#
# The archives are read over plain HTTP where the base image has no
# certificates to check a secure connection with (the Ubuntu snapshot
# service redirects to HTTPS). Apt still verifies the signature of every
# index and the hash of every package, so the transport carries nothing
# that has to be trusted.
set -eu

snapshot=${APT_SNAPSHOT:?APT_SNAPSHOT must name the snapshot, e.g. 20261005T000000Z}
[ "$#" -gt 0 ] || { echo "usage: apt-snapshot.sh PACKAGE..." >&2; exit 2; }

# shellcheck disable=SC1091 # the file belongs to the image
. /etc/os-release
codename=$VERSION_CODENAME

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/sources.d"

# Snapshots of the Debian archive carry the Valid-Until date of the day they
# were taken, which is long past when an image is built.
valid_until=true

case $ID in
debian)
	keyring=/usr/share/keyrings/debian-archive-keyring.gpg
	valid_until=false
	cat >"$work/sources.d/lab.sources" <<EOF
Types: deb
URIs: http://snapshot.debian.org/archive/debian/$snapshot/
Suites: $codename $codename-updates
Components: main
Signed-By: $keyring

Types: deb
URIs: http://snapshot.debian.org/archive/debian-security/$snapshot/
Suites: $codename-security
Components: main
Signed-By: $keyring
EOF
	;;
ubuntu)
	keyring=/usr/share/keyrings/ubuntu-archive-keyring.gpg
	# One service answers for every pocket, the security one included.
	cat >"$work/sources.d/lab.sources" <<EOF
Types: deb
URIs: http://snapshot.ubuntu.com/ubuntu/$snapshot/
Suites: $codename $codename-updates $codename-security
Components: main restricted universe multiverse
Signed-By: $keyring
EOF
	;;
*)
	echo "apt-snapshot.sh: no snapshot service known for $ID" >&2
	exit 1
	;;
esac
[ -f "$keyring" ] || { echo "apt-snapshot.sh: $keyring is missing" >&2; exit 1; }

# Without certificates a redirect to HTTPS cannot be followed; see above.
verify_peer=true
[ -s /etc/ssl/certs/ca-certificates.crt ] || verify_peer=false

apt() {
	apt-get \
		-o Dir::Etc::SourceList=/dev/null \
		-o "Dir::Etc::SourceParts=$work/sources.d" \
		-o "Acquire::Check-Valid-Until=$valid_until" \
		-o "Acquire::https::Verify-Peer=$verify_peer" \
		-o Acquire::Retries=3 \
		"$@"
}

apt update
apt install --yes --no-install-recommends "$@"
rm -rf /var/lib/apt/lists/*
