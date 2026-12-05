#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# Tests scripts/install.sh through a download folder reached with a file://
# URL: an install with and without cosign, the shell startup files it
# changes, an install through a pipe, a version that does not match, a
# signature that does not verify, a corrupted archive, and an unsupported
# system and architecture. cosign is a stand-in here; the release workflow
# runs the script with the real one. Every install runs with a home folder
# of its own, so no real startup file is changed.
#
# Without an argument the folder holds archives of stand-in programs, which
# print the platform they were built for. With a goreleaser dist folder as
# the argument, it holds the real archives of that build:
#
#   sh scripts/test-install.sh
#   sh scripts/test-install.sh dist
#
# The expected messages hold a literal ~ and $PATH, as the script prints them.
# shellcheck disable=SC2088,SC2016
set -eu

here=$(cd "$(dirname "$0")" && pwd)
script=$here/install.sh
work=$(mktemp -d "${TMPDIR:-/tmp}/lemano-install-test.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

failed=0
fail() {
	echo "FAIL: $*" >&2
	failed=1
}
ok() {
	echo "ok: $*"
}

case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) echo "the test runs on Linux and macOS" >&2; exit 2 ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
*) arch=arm64 ;;
esac

sha() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi
}

dl=$work/dl
mkdir "$dl"
if [ $# -ge 1 ]; then
	real=1
	cp "$1"/lemano_*_*_*.tar.gz "$1/checksums.txt" "$dl/"
	version=$(sed -nE 's/^[0-9a-f]{64}  lemano_(.+)_linux_amd64\.tar\.gz$/\1/p' "$dl/checksums.txt")
else
	real=0
	version=9.9.9
	for p in linux_amd64 linux_arm64 darwin_amd64 darwin_arm64; do
		mkdir "$work/pkg"
		for prog in lemano lemano-ansible; do
			printf '#!/bin/sh\necho "lemano v%s"\necho "built for %s"\n' "$version" "$p" >"$work/pkg/$prog"
			chmod 0755 "$work/pkg/$prog"
		done
		tar -czf "$dl/lemano_${version}_$p.tar.gz" -C "$work/pkg" lemano lemano-ansible
		rm -rf "$work/pkg"
	done
	(cd "$dl" && sha lemano_*.tar.gz >checksums.txt)
fi
echo '{}' >"$dl/checksums.txt.sigstore.json"
export LEMANO_DOWNLOAD_URL="file://$dl"
# The installer's temporary folder is inside the test's, to see what it leaves.
mkdir "$work/tmp"
export TMPDIR="$work/tmp"
# A home folder of the test's, and a shell without startup files of its own.
export HOME="$work/home"
mkdir "$HOME"
export SHELL=/bin/sh
unset ZDOTDIR XDG_CONFIG_HOME XDG_BIN_HOME 2>/dev/null || true
line_count() {
	grep -c 'Added by the Lemano install script' "$1" 2>/dev/null || true
}

# A PATH without cosign: links to the commands the script and this test use.
mkdir "$work/nocosign"
for c in sh uname mktemp rm mkdir grep cut awk sed tar gzip cp chmod mv cat ls tail wc curl wget sha256sum shasum; do
	p=$(command -v "$c" 2>/dev/null) || continue
	case $p in /*) ln -s "$p" "$work/nocosign/$c" ;; esac
done

# A stand-in cosign that records its arguments and passes, and one that fails.
mkdir "$work/cosign-ok" "$work/cosign-bad"
printf '#!/bin/sh\nprintf "%%s\\n" "$@" >"%s/cosign-args"\n' "$work" >"$work/cosign-ok/cosign"
printf '#!/bin/sh\nexit 1\n' >"$work/cosign-bad/cosign"
chmod 0755 "$work/cosign-ok/cosign" "$work/cosign-bad/cosign"

# An install without cosign into a folder that does not exist yet, which
# is not on PATH.
dest=$work/bin/new
out=$(LEMANO_INSTALL_DIR=$dest PATH="$work/nocosign" sh "$script" 2>&1) || fail "install failed: $out"
[ -x "$dest/lemano" ] && [ -x "$dest/lemano-ansible" ] || fail "both programs are not installed in $dest"
case $out in *"lemano v$version"*) ;; *) fail "the output has no version line: $out" ;; esac
case $out in *"Added $dest to your PATH in ~/.profile."*) ;; *) fail "no message for the startup file: $out" ;; esac
case $out in *"Open a new terminal, or run: export PATH=\"$dest:\$PATH\""*) ;; *) fail "no line for the current shell: $out" ;; esac
[ "$(line_count "$HOME/.profile")" = 1 ] || fail "~/.profile does not add $dest once"
case $out in *"Signature"*) fail "a signature was checked without cosign: $out" ;; esac
[ "$(printf '%s\n' "$out" | tail -n 1)" = "To get started, run 'lemano --help' or read https://lemano.dev/docs/getting-started/" ] || fail "the output does not end with the next step: $out"
if [ "$real" = 0 ]; then
	"$dest/lemano" version | grep -q "built for ${os}_$arch" || fail "the archive for ${os}_$arch was not the one installed"
fi
[ -z "$(ls -A "$work/tmp")" ] || fail "the installer left files in its temporary folder"
ok "install without cosign"

# The default folder, ~/.local/bin, is added to PATH in ~/.profile and in
# the startup files of bash, zsh and fish that exist or are in use, once.
h=$work/home-shells
mkdir -p "$h/.config/fish"
printf 'alias ll="ls -l"' >"$h/.bashrc"
out=$(HOME=$h SHELL=/bin/zsh PATH="$work/nocosign" sh "$script" 2>&1) || fail "install into ~/.local/bin failed: $out"
case $out in *"Added ~/.local/bin to your PATH in ~/.profile, ~/.bashrc, ~/.zshrc and ~/.config/fish/conf.d/lemano.fish."*) ;; *) fail "the startup files are not listed: $out" ;; esac
case $out in *'Open a new terminal, or run: export PATH="$HOME/.local/bin:$PATH"'*) ;; *) fail "no line for the current shell: $out" ;; esac
for f in .profile .bashrc .zshrc; do
	[ "$(line_count "$h/$f")" = 1 ] || fail "~/$f does not add ~/.local/bin once"
done
[ "$(sed -n 1p "$h/.bashrc")" = 'alias ll="ls -l"' ] && [ -z "$(sed -n 2p "$h/.bashrc")" ] &&
	[ "$(sed -n 3p "$h/.bashrc")" = '# Added by the Lemano install script' ] || fail "the last line of ~/.bashrc was changed, or no blank line follows it"
[ ! -e "$h/.bash_profile" ] && [ ! -e "$h/.bash_login" ] || fail "a bash startup file was created"
grep -q 'set -gx PATH "$HOME/.local/bin" $PATH' "$h/.config/fish/conf.d/lemano.fish" || fail "no fish file"
out=$(HOME=$h SHELL=/bin/zsh PATH="$work/nocosign" sh "$script" 2>&1) || fail "second install failed: $out"
case $out in *"~/.local/bin is already added to your PATH by"*) ;; *) fail "no message for files already changed: $out" ;; esac
for f in .profile .bashrc .zshrc; do
	[ "$(line_count "$h/$f")" = 1 ] || fail "a second install changed ~/$f again"
done
paths=$(HOME=$h PATH=/usr/bin:/bin sh -c '. "$HOME/.profile"; . "$HOME/.profile"; printf "%s" "$PATH"')
[ "$paths" = "$h/.local/bin:/usr/bin:/bin" ] || fail "reading ~/.profile twice gives PATH $paths"
ok "startup files changed once"

# LEMANO_NO_MODIFY_PATH changes no file and prints the line to add.
h=$work/home-nomodify
mkdir "$h"
out=$(HOME=$h LEMANO_NO_MODIFY_PATH=1 PATH="$work/nocosign" sh "$script" 2>&1) || fail "install without PATH change failed: $out"
case $out in *"~/.local/bin is not on your PATH. To add it, put this line in your shell profile:"*) ;; *) fail "no line to add: $out" ;; esac
for f in "$h"/.[!.]* "$h"/*; do
	case $f in "$h/.local" | "$h/.[!.]*" | "$h/*") ;; *) fail "LEMANO_NO_MODIFY_PATH changed $f" ;; esac
done
ok "LEMANO_NO_MODIFY_PATH respected"

# With cosign, the signature is checked for the release's own tag.
dest=$work/bin/signed
out=$(LEMANO_INSTALL_DIR=$dest PATH="$work/cosign-ok:$PATH" sh "$script" 2>&1) || fail "install with cosign failed: $out"
case $out in *"Signature of checksums.txt verified"*) ;; *) fail "no signature line: $out" ;; esac
grep -qx "https://github.com/opafra/lemano/.github/workflows/release.yml@refs/tags/v$version" "$work/cosign-args" ||
	fail "cosign was not asked for the release workflow of v$version: $(cat "$work/cosign-args")"
grep -qx "https://token.actions.githubusercontent.com" "$work/cosign-args" || fail "cosign was not given the issuer"
ok "install with cosign"

# A signature that does not verify, or is missing, installs nothing.
dest=$work/bin/unsigned
if out=$(LEMANO_INSTALL_DIR=$dest PATH="$work/cosign-bad:$PATH" sh "$script" 2>&1); then
	fail "a bad signature was accepted: $out"
else
	case $out in *"does not verify"*) ;; *) fail "no signature message: $out" ;; esac
	[ ! -e "$dest" ] || fail "a bad signature left $dest"
fi
cp -R "$dl" "$work/nosig"
rm "$work/nosig/checksums.txt.sigstore.json"
if out=$(LEMANO_DOWNLOAD_URL="file://$work/nosig" LEMANO_INSTALL_DIR=$dest PATH="$work/cosign-ok:$PATH" sh "$script" 2>&1); then
	fail "a missing signature was accepted with cosign: $out"
fi
[ ! -e "$dest" ] || fail "a missing signature left $dest"
[ -z "$(ls -A "$work/tmp")" ] || fail "a refused signature left files in the temporary folder"
ok "bad or missing signature refused"

# Run through a pipe, over an older copy, with the folder on PATH and the
# version named with its v.
dest=$work/bin/old
mkdir -p "$dest"
printf '#!/bin/sh\necho old\n' >"$dest/lemano"
chmod 0755 "$dest/lemano"
h=$work/home-onpath
mkdir "$h"
out=$(cat "$script" | HOME=$h LEMANO_VERSION="v$version" LEMANO_INSTALL_DIR=$dest PATH="$dest:$work/nocosign" sh 2>&1) || fail "piped install failed: $out"
case $out in *"PATH"*) fail "a PATH message for a folder on PATH: $out" ;; esac
[ -z "$(ls -A "$h")" ] || fail "a folder on PATH changed the home folder: $(ls -A "$h")"
"$dest/lemano" version | grep -q "lemano v$version" || fail "the older copy was not replaced"
ok "piped install over an older copy"

# A version the files are not for is refused.
dest=$work/bin/other
if out=$(LEMANO_VERSION=0.0.1 LEMANO_INSTALL_DIR=$dest PATH="$work/nocosign" sh "$script" 2>&1); then
	fail "another version was installed: $out"
else
	case $out in *"not 0.0.1"*) ;; *) fail "no version message: $out" ;; esac
	[ ! -e "$dest" ] || fail "another version left $dest"
fi
ok "other version refused"

# A corrupted archive is refused and nothing is installed.
cp -R "$dl" "$work/bad"
printf 'x' >>"$work/bad/lemano_${version}_${os}_$arch.tar.gz"
dest=$work/bin/bad
if out=$(LEMANO_DOWNLOAD_URL="file://$work/bad" LEMANO_INSTALL_DIR=$dest PATH="$work/nocosign" sh "$script" 2>&1); then
	fail "a corrupted archive was installed: $out"
else
	case $out in *"checksum mismatch"*) ;; *) fail "no checksum message: $out" ;; esac
	[ ! -e "$dest" ] || fail "a corrupted archive left $dest"
	[ -z "$(ls -A "$work/tmp")" ] || fail "a corrupted archive left files in the temporary folder"
fi
ok "corrupted archive refused"

# A checksum file without this platform's archive is refused.
mkdir "$work/short"
grep -v "_${os}_$arch\\.tar\\.gz\$" "$dl/checksums.txt" >"$work/short/checksums.txt"
dest=$work/bin/short
if out=$(LEMANO_DOWNLOAD_URL="file://$work/short" LEMANO_INSTALL_DIR=$dest PATH="$work/nocosign" sh "$script" 2>&1); then
	fail "a checksum file without ${os}_$arch was accepted: $out"
else
	case $out in *"exactly one archive"*) ;; *) fail "no message for a missing platform: $out" ;; esac
fi
ok "missing platform refused"

# An unsupported architecture and system are refused before any download.
mkdir "$work/fake"
for case_ in "Linux riscv64" "FreeBSD amd64"; do
	sys=${case_%% *}
	machine=${case_#* }
	printf '%s\n' '#!/bin/sh' "case \"\$1\" in -s) echo $sys ;; -m) echo $machine ;; esac" >"$work/fake/uname"
	chmod 0755 "$work/fake/uname"
	dest=$work/bin/fake
	if out=$(PATH="$work/fake:$work/nocosign" LEMANO_INSTALL_DIR=$dest sh "$script" 2>&1); then
		fail "$case_ was accepted: $out"
	else
		case $out in *"unsupported"*) ;; *) fail "no unsupported message for $case_: $out" ;; esac
		[ ! -e "$dest" ] || fail "$case_ left $dest"
	fi
done
ok "unsupported system and architecture refused"

exit "$failed"
