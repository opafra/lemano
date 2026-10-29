# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The package files step: it lists the files the installed packages own,
# from dpkg's file lists (/var/lib/dpkg/info/*.list) or rpm's database,
# with the metadata of each, and reads no content. The engine compares
# the list with the one the previous pass sent, so that the package
# check reads only the files whose metadata changed. It runs inside the
# frame and sends one text, gzip-compressed when gzip is found, of lines
# separated by tabs:
#
#   T  the host's time when the listing started, in seconds since the
#      epoch with their fraction
#   A  the package manager: debian, rhel or none
#   S  a file or link: its type (f, l), size, modification and change
#      times (seconds with their fraction), inode, mode, owner and group
#      IDs, and its path
#   X  a path a package owns that does not exist
#
# Directories are left out, and so are names holding a tab or a line
# break. Nothing is written on the host.
# shellcheck disable=SC2016 # awk programs, not shell

lemano_pf_now=$(date +%s.%N 2>/dev/null) || lemano_pf_now=
case $lemano_pf_now in
'' | *N*) lemano_pf_now=$(date +%s).0 ;;
esac
lemano_pf_adapter=none
if command -v dpkg-query >/dev/null 2>&1 && command -v dpkg >/dev/null 2>&1; then
	lemano_pf_adapter=debian
elif command -v rpm >/dev/null 2>&1; then
	lemano_pf_adapter=rhel
fi

lemano_pf_list() {
	case $lemano_pf_adapter in
	debian)
		find /var/lib/dpkg/info -maxdepth 1 -name '*.list' -exec cat -- {} + 2>/dev/null
		;;
	rhel)
		# Files rpm did not install (another language, documentation left
		# out) are not in the normal state, 0.
		rpm -qa --qf '[%{FILENAMES}\t%{FILESTATES}\n]' 2>/dev/null | awk -F '\t' '$2 == 0 || $2 == "normal" { print $1 }'
		;;
	esac
}

lemano_pf_send() {
	if command -v gzip >/dev/null 2>&1; then
		gzip -c -n | lemano_text pkgfiles+gzip
	else
		lemano_text pkgfiles
	fi
}

lemano_pf_paths=
lemano_pf_stats=
if [ "$lemano_pf_adapter" != none ]; then
	lemano_pf_paths=$(lemano_pf_list | awk '/^\// && index($0, "\t") == 0' | sort -u)
	# find reports the paths that do not exist as errors, and exits 1:
	# only a stop for lack of time means the list is not whole.
	lemano_pf_rc=0
	lemano_pf_stats=$(printf '%s\n' "$lemano_pf_paths" | tr '\n' '\0' |
		lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" xargs -0 -r sh -c 'find "$@" -maxdepth 0 -printf "S\t%y\t%s\t%T@\t%C@\t%i\t%m\t%U\t%G\t%p\n" || :' sh 2>/dev/null) || lemano_pf_rc=$?
	if [ "$lemano_pf_rc" != 0 ]; then
		lemano_emit_error File packages "the package files could not be listed (exit status $lemano_pf_rc)"
		exit 0
	fi
fi

{
	printf 'T\t%s\nA\t%s\n' "$lemano_pf_now" "$lemano_pf_adapter"
	if [ "$lemano_pf_adapter" != none ]; then
		{
			printf '%s\n' "$lemano_pf_stats"
			printf '%s\n' "$lemano_pf_paths" | awk 'NF { print "L\t" $0 }'
		} | awk -F '\t' '
			$1 == "S" {
				p = $0
				for (i = 0; i < 9; i++) p = substr(p, index(p, "\t") + 1)
				seen[p] = 1
				if ($2 == "f" || $2 == "l") print
				next
			}
			$1 == "L" && !(substr($0, 3) in seen) { print "X\t" substr($0, 3) }'
	fi
} | lemano_pf_send
