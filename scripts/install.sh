#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# Installs lemano and lemano-ansible, which must stay in one folder, from
# a release's archive. No sudo, no change to shell profiles.
#
#   curl -fsSL https://lemano.dev/install.sh | sh
#
# The archive is checked against the release's checksums.txt, and an
# archive that does not match is refused. When cosign is installed, the
# signature of checksums.txt is checked first: it must come from the
# release workflow of the release's tag.
#
# LEMANO_VERSION      the version to install, such as 0.1.0; default the
#                     newest release, never a release candidate.
# LEMANO_INSTALL_DIR  where to install; default $XDG_BIN_HOME, else
#                     $HOME/.local/bin.
# LEMANO_DOWNLOAD_URL the folder holding a release's files; default the
#                     release's folder on GitHub. A file:// URL works with
#                     curl.
set -eu

repo=https://github.com/opafra/lemano

err() {
	printf 'lemano install: %s\n' "$*" >&2
	exit 1
}

have() {
	command -v "$1" >/dev/null 2>&1
}

# fetch URL FILE
fetch() {
	if have curl; then
		curl -fsSL --retry 3 -o "$2" "$1"
	elif have wget; then
		wget -q -O "$2" "$1"
	else
		err "curl or wget is needed to download the archive"
	fi
}

# sha256 FILE: prints the hash.
sha256() {
	if have sha256sum; then
		sha256sum "$1" | cut -d ' ' -f 1
	elif have shasum; then
		shasum -a 256 "$1" | cut -d ' ' -f 1
	else
		err "sha256sum or shasum is needed to check the archive"
	fi
}

main() {
	case $(uname -s) in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) err "unsupported system $(uname -s): releases are built for Linux and macOS" ;;
	esac
	case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) err "unsupported architecture $(uname -m): releases are built for amd64 and arm64" ;;
	esac

	dest=${LEMANO_INSTALL_DIR:-${XDG_BIN_HOME:-$HOME/.local/bin}}
	want_version=${LEMANO_VERSION:-}
	want_version=${want_version#v}
	if [ -n "${LEMANO_DOWNLOAD_URL:-}" ]; then
		base=${LEMANO_DOWNLOAD_URL%/}
	elif [ -n "$want_version" ]; then
		base=$repo/releases/download/v$want_version
	else
		base=$repo/releases/latest/download
	fi

	tmp=$(mktemp -d "${TMPDIR:-/tmp}/lemano-install.XXXXXX")
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 1' HUP INT TERM

	fetch "$base/checksums.txt" "$tmp/checksums.txt" || err "could not download $base/checksums.txt"
	line=$(grep -E "^[0-9a-f]{64}  lemano_[^ ]+_${os}_${arch}\\.tar\\.gz\$" "$tmp/checksums.txt" || true)
	case $line in
	'' | *'
'*) err "checksums.txt does not list exactly one archive for ${os}_$arch" ;;
	esac
	want=${line%% *}
	file=${line##* }
	version=${file#lemano_}
	version=${version%_"${os}"_"${arch}".tar.gz}
	[ -z "$want_version" ] || [ "$version" = "$want_version" ] ||
		err "the release's files are for version $version, not $want_version"
	# The newest release's other files are read from its own folder, so a
	# release published meanwhile cannot mix in.
	[ "$base" != "$repo/releases/latest/download" ] || base=$repo/releases/download/v$version

	if have cosign; then
		fetch "$base/checksums.txt.sigstore.json" "$tmp/checksums.txt.sigstore.json" ||
			err "could not download $base/checksums.txt.sigstore.json to check the signature"
		cosign verify-blob \
			--bundle "$tmp/checksums.txt.sigstore.json" \
			--certificate-identity "$repo/.github/workflows/release.yml@refs/tags/v$version" \
			--certificate-oidc-issuer https://token.actions.githubusercontent.com \
			"$tmp/checksums.txt" >/dev/null 2>&1 ||
			err "the signature of checksums.txt does not verify: nothing was installed"
		printf 'Signature of checksums.txt verified\n'
	fi

	printf 'Downloading %s\n' "$file"
	fetch "$base/$file" "$tmp/$file" || err "could not download $base/$file"

	got=$(sha256 "$tmp/$file")
	[ "$got" = "$want" ] || err "checksum mismatch for $file (expected $want, got $got): nothing was installed"
	printf 'Checksum verified\n'

	mkdir "$tmp/x"
	tar -xzf "$tmp/$file" -C "$tmp/x" lemano lemano-ansible || err "$file does not hold lemano and lemano-ansible"

	{ mkdir -p "$dest" && [ -w "$dest" ]; } 2>/dev/null || err "cannot write to $dest: set LEMANO_INSTALL_DIR to a folder you can write to"
	# Each program is copied beside its target and renamed into place, so
	# that a running copy is replaced and an interrupted install leaves
	# no half-written file under the final name.
	for p in lemano lemano-ansible; do
		cp "$tmp/x/$p" "$dest/.$p.new.$$"
		chmod 0755 "$dest/.$p.new.$$"
	done
	for p in lemano lemano-ansible; do
		mv -f "$dest/.$p.new.$$" "$dest/$p"
	done
	printf 'Installed lemano and lemano-ansible in %s\n' "$dest"

	out=$("$dest/lemano" version) || err "the installed lemano does not run"
	printf '%s\n' "$out" | sed -n 1p

	case ":$PATH:" in
	*":$dest:"*) ;;
	*)
		line="export PATH=\"$dest:\$PATH\""
		printf '\n%s is not on your PATH. To add it, put this line in your shell profile:\n\n  %s\n' "$dest" "$line"
		;;
	esac
	printf "\nTo get started, run 'lemano --help' or read https://lemano.dev/docs/getting-started/\n"
}

main "$@"
