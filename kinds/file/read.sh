# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The File kind's read step. With LEMANO_OP=discover it prints one object
# per file, directory and symbolic link in the configuration locations:
#
#   - all of /etc and /usr/local/etc, and the programs installed by hand
#     in /usr/local/bin and /usr/local/sbin;
#   - the cron spool (/var/spool/cron/crontabs, else /var/spool/cron);
#   - each user's authorized_keys files, at the paths sshd uses;
#   - the signing keys that a package source names directly in
#     /usr/share/keyrings when no package owns them, only those files;
#   - the paths the target adds (LEMANO_INCLUDE_PATHS);
#   - the users' own files the target names (LEMANO_USER_NAMES,
#     LEMANO_USER_PATHS), and the folders between each home and them;
#   - any file the package manager reports as changed or missing,
#     wherever it is.
#
# Which package files are checked depends on LEMANO_PACKAGE_CHECK:
#
#   full  the package manager's own check (dpkg --verify, rpm -Va), which
#         reads every file of every package, at a low priority and in
#         its own time budget (the default), split by package over up
#         to four processors;
#   fast  only the files listed on the step's standard input (one path
#         per line; the list may be long, and so is never passed in the
#         environment or as an argument), whose digest is compared with the package database's:
#         dpkg's md5sums files and the conffiles of its status file, or
#         rpm's file digests and link targets. The engine lists the
#         files whose metadata changed since the previous pass; the
#         others are known unchanged;
#   off   none: no file says whether it differs from its package.
#
# For each it prints the metadata and, for a regular file it can read,
# the SHA-256 of its content. It never prints content: the engine fetches
# the content it does not have yet in a second script. Symbolic links are
# not followed.
#
# With a package manager it also says which package owns each file and
# link (dpkg-query -S, rpm's file lists) and whether the package's copy
# was changed (dpkg --verify, rpm -Va). Files that dpkg's path-exclude
# rules kept from being installed are not reported as missing.
#
# Paths the target excludes (LEMANO_EXCLUDE_PATHS) are not walked when
# they are plain paths; the engine applies patterns and the shipped
# exclusion list. Version-control folders in /etc are not walked, and
# the files a git checkout's index tracks are left to the Checkout kind.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error File "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

lemano_need find sha256sum || exit 0

root=${LEMANO_ROOT:-}
nl='
'
as_root=0
[ "$(id -u)" != 0 ] || as_root=1
step_time=${LEMANO_COMMAND_TIMEOUT:-60}
# The package manager's full check reads every file of every package: it
# has the time LEMANO_PACKAGE_CHECK_TIME gives it (seconds), its own
# budget, which the engine adds to the step's time limit; without it,
# three quarters of the step's time, and the walk the rest.
verify_time=$((step_time * 3 / 4))
case ${LEMANO_PACKAGE_CHECK_TIME:-} in
'' | *[!0-9]*) ;;
*) verify_time=$LEMANO_PACKAGE_CHECK_TIME ;;
esac
if [ "$verify_time" -lt 5 ]; then
	verify_time=5
fi
uid=$(id -u 2>/dev/null) || uid=

adapter=none
if command -v dpkg-query >/dev/null 2>&1 && command -v dpkg >/dev/null 2>&1; then
	adapter=debian
elif command -v rpm >/dev/null 2>&1; then
	adapter=rhel
fi

check=${LEMANO_PACKAGE_CHECK:-full}
case $check in
full | fast | off) ;;
*) check=full ;;
esac
check_paths=
if [ "$check" = fast ]; then
	check_paths=$(cat)
fi

# fast_verify: checks the files in check_paths against the
# package database and prints, for each that differs, a line in the form
# the package manager's own check prints (rpm's verify format): "..5"
# for a digest that differs, "....L" for a link target that differs,
# "..?" for a file that could not be read, "missing" for a file that is
# gone. A path the database has no digest for is not reported.
fast_verify() {
	[ -n "$check_paths" ] || return 0
	case $adapter in
	debian)
		# The expected MD5 of each path: dpkg's md5sums files (paths
		# without their leading "/"), then the conffiles of its status
		# file, which md5sums files leave out.
		fv_want=$(
			{
				printf '%s\n' "$check_paths" | awk 'NF { print "P\t" $0 }'
				find "$root/var/lib/dpkg/info" -maxdepth 1 -name '*.md5sums' -exec awk '{ print "M\t" $0 }' {} + 2>/dev/null || :
				awk '/^Conffiles:/ { c = 1; next } /^[^ ]/ { c = 0 } c && /^ \// { print "C\t" substr($0, 2) }' \
					"$root/var/lib/dpkg/status" 2>/dev/null || :
			} | awk -F '\t' '
				$1 == "P" { want[substr($0, 3)] = 1; next }
				$1 == "M" {
					line = substr($0, 3)
					p = "/" substr(line, 35)
					if ((p in want) && !(p in sum)) sum[p] = "1\t" substr(line, 1, 32)
					next
				}
				$1 == "C" {
					n = split(substr($0, 3), f, " ")
					if (n >= 2 && f[n] == "obsolete") { gone[f[1]] = 1; next }
					if (n < 2 || f[2] == "newconffile") next
					if ((f[1] in want) && !(f[1] in sum)) sum[f[1]] = "1\t" f[2]
				}
				# A path without a digest (a directory, a link) is still
				# reported when it is gone, as dpkg --verify does.
				END { for (p in want) if (!(p in gone)) print "W\t" ((p in sum) ? sum[p] : "1\t") "\t\t0\t" p }'
		) || fv_want=
		;;
	rhel)
		# The packages that own the paths, then their files: the digest
		# algorithm (rpm's numbers), the digest or the link target, the
		# file flags, the file state, and the checks rpm -V makes of the
		# file (a package may turn some off: %verify(not md5 size mtime)).
		fv_pkgs=$(printf '%s\n' "$check_paths" | awk 'NF' | tr '\n' '\0' |
			xargs -0 -r rpm -qf --qf '%{NAME}-%{VERSION}-%{RELEASE}.%{ARCH}\n' -- 2>/dev/null | awk '!/ / && NF' | sort -u) || fv_pkgs=
		fv_want=$(
			{
				printf '%s\n' "$check_paths" | awk 'NF { print "P\t" $0 }'
				if [ -n "$fv_pkgs" ]; then
					printf '%s\n' "$fv_pkgs" | xargs -r rpm -q --qf '[R\t%{FILENAMES}\t%{=FILEDIGESTALGO}\t%{FILEDIGESTS}\t%{FILELINKTOS}\t%{FILEFLAGS}\t%{FILESTATES}\t%{FILEVERIFYFLAGS}\n]' -- 2>/dev/null || :
				fi
			} | awk -F '\t' '
				# bit reports whether bit b (a power of two) is set in v.
				function bit(v, b) { return int(v / b) % 2 }
				$1 == "P" { want[substr($0, 3)] = 1; next }
				$1 == "R" && ($2 in want) && !($2 in seen) && ($7 == 0 || $7 == "normal") {
					seen[$2] = 1
					algo = ($3 == "" || $3 == "(none)") ? 1 : $3
					# The checks to make: the digest (RPMVERIFY_FILEDIGEST, 1) and
					# the link target (RPMVERIFY_LINKTO, 4), unless the package
					# turned them off (rpmfiles.h of rpm). The flags are a 32-bit
					# number, printed signed.
					v = ($8 == "") ? 4294967295 : $8 + 0
					if (v < 0) v += 4294967296
					digest = bit(v, 1) ? $4 : ""
					link = bit(v, 4) ? $5 : ""
					# A file with the flag RPMFILE_GHOST (64) or RPMFILE_MISSINGOK (8)
					# may be absent.
					print "W\t" algo "\t" digest "\t" link "\t" (bit($6, 64) || bit($6, 8)) "\t" $2
				}'
		) || fv_want=
		;;
	*) return 0 ;;
	esac
	[ -n "$fv_want" ] || return 0
	# The type (and link target) of each path, and the digests of the
	# regular files, by algorithm. find and the digest tools exit with an
	# error for a path that is gone or cannot be read: the comparison
	# below tells those apart.
	{
		printf '%s\n' "$fv_want"
		printf '%s\n' "$fv_want" | awk -F '\t' -v root="$root" '{ printf "%s%s%c", root, $6, 0 }' |
			xargs -0 -r sh -c 'exec find "$@" -maxdepth 0 -printf "Y\t%y\t%l\t%p\n"' sh 2>/dev/null || :
		for fv_tool in 1:md5sum 2:sha1sum 8:sha256sum 9:sha384sum 10:sha512sum 11:sha224sum; do
			fv_algo=${fv_tool%%:*}
			fv_tool=${fv_tool#*:}
			command -v "$fv_tool" >/dev/null 2>&1 || continue
			printf '%s\n' "$fv_want" | awk -F '\t' -v a="$fv_algo" -v root="$root" '$2 == a && $3 != "" { printf "%s%s%c", root, $6, 0 }' |
				xargs -0 -r "$fv_tool" -- 2>/dev/null | awk -v a="$fv_algo" '
					# The tool writes "\" before the line of a name holding a
					# backslash (systemd escapes "-" as \x2d in unit names)
					# and escapes it in the name: undone here. Names with a
					# line break are never listed.
					{
						esc = (substr($0, 1, 1) == "\\")
						line = esc ? substr($0, 2) : $0
						k = index(line, "  ")
						p = substr(line, k + 2)
						if (esc) { gsub(/\\\\/, "\001", p); gsub(/\001/, "\\", p) }
						print "H\t" a "\t" substr(line, 1, k - 1) "\t" p
					}' || :
		done
	} | awk -F '\t' -v root="$root" '
		$1 == "W" { n++; path[n] = $6; algo[n] = $2; digest[n] = tolower($3); link[n] = $4; ghost[n] = $5; next }
		$1 == "Y" { p = substr($0, length($1 $2 $3) + 4 + length(root)); type[p] = $2; target[p] = $3; next }
		$1 == "H" { p = substr($0, length($1 $2 $3) + 4 + length(root)); got[p] = tolower($3) }
		END {
			for (i = 1; i <= n; i++) {
				p = path[i]
				if (!(p in type)) {
					if (!ghost[i]) print "missing     " p
					continue
				}
				if (link[i] != "") {
					if (type[p] != "l" || target[p] != link[i]) print "....L....  " p
					continue
				}
				if (digest[i] == "") continue
				if (!(p in got)) { print "..?......  " p; continue }
				if (got[p] != digest[i]) print "..5......  " p
			}
		}'
}

# 1. What the package manager reports as changed: one line per path,
# "V", a flag and the path. The flags: m, the content differs from the
# package's; x, missing; u, not checked (the file could not be read);
# d, missing as far as it can tell, for lack of privilege.
verify_ok=0
verified=
# The full check reads every package file: it runs at a low
# priority, so as not to slow the host's own work.
low=$(lemano_low_priority)

# full_split ALL VERIFY...: the full check, in its time budget and at a
# low priority. VERIFY (dpkg --verify, rpm -V) runs on the installed
# packages, 64 at a time and as many runs at once as the host has
# processors, up to 4: the same tool making the same checks, split by
# package. Each run's output is line buffered (stdbuf), so the lines of
# runs at the same time never mix. A run that fails (an exit status
# beyond the one for differences found) fails the check (exit 2).
# Without xargs -P or stdbuf, VERIFY runs once with ALL, its option for
# every package (rpm's -a; empty for dpkg), as before.
full_split() {
	fs_all=$1
	shift
	fs_jobs=1
	if command -v nproc >/dev/null 2>&1; then
		fs_jobs=$(nproc 2>/dev/null) || fs_jobs=1
	fi
	case $fs_jobs in '' | *[!0-9]*) fs_jobs=1 ;; esac
	[ "$fs_jobs" -le 4 ] || fs_jobs=4
	if [ "$fs_jobs" -lt 2 ] || ! command -v stdbuf >/dev/null 2>&1 || ! stdbuf -oL true 2>/dev/null ||
		! printf 'x\n' | xargs -r -P 2 -n 1 true >/dev/null 2>&1; then
		# shellcheck disable=SC2086 # low and ALL are lists of words
		lemano_with_timeout "$verify_time" $low "$@" $fs_all
		return
	fi
	case $1 in
	dpkg)
		# Every package dpkg knows but those not installed, which have no
		# file to check.
		fs_pkgs=$(dpkg-query -W -f '${db:Status-Status}\t${binary:Package}\n' 2>/dev/null |
			awk -F '\t' '$1 != "not-installed" { print $2 }') || return 2
		;;
	*) fs_pkgs=$(rpm -qa 2>/dev/null) || return 2 ;;
	esac
	# dpkg exits 1 when it found differences; rpm -V exits with the number
	# of packages that differ, at most the 64 of one run.
	case $1 in
	dpkg) fs_max=1 ;;
	*) fs_max=64 ;;
	esac
	fs_rc=0
	# shellcheck disable=SC2016,SC2086 # expanded by the shell xargs runs; low is a list of words
	printf '%s\n' "$fs_pkgs" | awk 'NF' |
		LEMANO_VERIFY_MAX=$fs_max lemano_with_timeout "$verify_time" $low xargs -r -n 64 -P "$fs_jobs" \
			sh -c '"$@"; r=$?; [ "$r" -le "$LEMANO_VERIFY_MAX" ] || exit 2' lemano-verify stdbuf -oL "$@" || fs_rc=$?
	case $fs_rc in
	0 | 124 | 137) return "$fs_rc" ;;
	*) return 2 ;;
	esac
}

case $adapter in
debian)
	rc=0
	# shellcheck disable=SC2086 # low is a list of words
	case $check in
	full) out=$(full_split "" dpkg --verify --verify-format rpm 2>/dev/null) || rc=$? ;;
	fast) out=$(fast_verify) || rc=$? ;;
	*) out= ;;
	esac
	# dpkg's path filters, in the order dpkg reads them: the main file,
	# then the fragments whose names are letters, digits, "_" and "-".
	filters=$(
		for f in "$root/etc/dpkg/dpkg.cfg" "$root"/etc/dpkg/dpkg.cfg.d/*; do
			case ${f##*/} in
			*[!0-9a-zA-Z_-]*) [ "$f" = "$root/etc/dpkg/dpkg.cfg" ] || continue ;;
			esac
			[ -f "$f" ] && [ -r "$f" ] || continue
			awk '
				{ sub(/\r$/, ""); sub(/^[ \t]+/, "") }
				/^path-(exclude|include)[ \t=]/ {
					kind = substr($0, 6, 7)
					p = substr($0, 14)
					sub(/^[ \t=]+/, "", p)
					sub(/[ \t]+$/, "", p)
					if (p != "") print (kind == "exclude" ? "-" : "+") p
				}
			' "$f"
		done
	)
	;;
rhel)
	rc=0
	# shellcheck disable=SC2086 # low is a list of words
	case $check in
	full) out=$(full_split -a rpm -V 2>/dev/null) || rc=$? ;;
	fast) out=$(fast_verify) || rc=$? ;;
	*) out= ;;
	esac
	filters=
	;;
*)
	rc=0
	out=
	filters=
	;;
esac
if [ "$adapter" != none ] && [ "$check" != off ]; then
	case $rc in
	0 | 1) verify_ok=1 ;;
	124 | 137) lemano_emit_error File "verify" "the package manager's check stopped after ${verify_time}s" ;;
	*) lemano_emit_error File "verify" "the package manager's check failed" ;;
	esac
fi
if [ "$verify_ok" = 1 ]; then
	verified=$(
		{
			printf '%s\n' "$filters" | awk 'NF { print "F\t" $0 }'
			printf '%s\n' "$out" | awk '{ print "L\t" $0 }'
		} | awk -v family="$adapter" '
			# glob turns a dpkg path filter into a regular expression: "*"
			# and "?" also match "/".
			function glob(p,   i, n, c, r, j, cls) {
				r = "^"
				n = length(p)
				for (i = 1; i <= n; i++) {
					c = substr(p, i, 1)
					if (c == "*") r = r ".*"
					else if (c == "?") r = r "."
					else if (c == "[" && (j = index(substr(p, i + 1), "]")) > 1) {
						cls = substr(p, i + 1, j - 1)
						if (substr(cls, 1, 1) == "!") cls = "^" substr(cls, 2)
						r = r "[" cls "]"
						i += j
					} else if (index("\\.^$+(){}|[]", c)) r = r "\\" c
					else r = r c
				}
				return r "$"
			}
			# filtered reports whether dpkg kept a path from being
			# installed: the last filter that matches decides.
			function filtered(path,   i, skip) {
				skip = 0
				for (i = 1; i <= nf; i++)
					if (path ~ fre[i]) skip = fexcl[i]
				return skip
			}
			/^F\t/ {
				f = substr($0, 3)
				fexcl[++nf] = (substr(f, 1, 1) == "-")
				fre[nf] = glob(substr(f, 2))
				next
			}
			/^L\t/ {
				line = substr($0, 3)
				# Nine characters of checks (or "missing"), spaces, an
				# optional attribute letter (c for a configuration file),
				# then the path.
				attrs = substr(line, 1, 9)
				if (substr(line, 10, 1) != " ") next
				path = substr(line, 10)
				sub(/^ +/, "", path)
				if (path ~ /^[a-z] \//) path = substr(path, 3)
				if (substr(path, 1, 1) != "/") next
				note = ""
				if (attrs == "missing  ") {
					# "missing [c] path (message)": the message tells why.
					if (substr(path, length(path)) == ")" && (k = index(path, " (")) > 0) {
						while ((j = index(substr(path, k + 2), " (")) > 0) k += j + 1
						note = substr(path, k + 2)
						path = substr(path, 1, k - 1)
					}
					if (tolower(note) ~ /permission denied/) { print "V\td\t" path; next }
					if (family == "debian" && filtered(path)) next
					print "V\tx\t" path
					next
				}
				if (attrs !~ /^[.?A-Za-z0-9]+$/) next
				if (substr(attrs, 3, 1) == "?") { print "V\tu\t" path; next }
				if (substr(attrs, 3, 1) == "5" || (family == "rhel" && (substr(attrs, 1, 1) == "S" || substr(attrs, 5, 1) == "L")))
					print "V\tm\t" path
			}
		'
	)
fi

# 2. The places to walk, one path per line.
spool=
if [ -d "$root/var/spool/cron/crontabs" ]; then
	spool=/var/spool/cron/crontabs
elif [ -d "$root/var/spool/cron" ]; then
	spool=/var/spool/cron
fi
places="/etc$nl/usr/local/etc$nl/usr/local/bin$nl/usr/local/sbin"
if [ -n "$spool" ]; then
	places="$places$nl$spool"
fi

# Each user's authorized_keys files: the AuthorizedKeysFile setting of
# sshd's effective configuration, which only root can read, else sshd's
# default. %h is the home directory, %u the user name, %% a "%"; a
# relative path is relative to the home directory.
key_files=".ssh/authorized_keys .ssh/authorized_keys2"
sshd_bin=$(command -v sshd 2>/dev/null) || sshd_bin=
for d in /usr/sbin /sbin; do
	if [ -z "$sshd_bin" ] && [ -x "$d/sshd" ]; then
		sshd_bin=$d/sshd
	fi
done
if [ -n "$sshd_bin" ] && [ -z "$root" ]; then
	if [ "$uid" = 0 ]; then
		v=$(lemano_with_timeout 20 "$sshd_bin" -T 2>/dev/null | awk '$1 == "authorizedkeysfile" { $1 = ""; print substr($0, 2); exit }') || v=
		if [ -n "$v" ]; then
			key_files=$v
		fi
	else
		lemano_emit_denied File "AuthorizedKeysFile"
	fi
fi
if command -v getent >/dev/null 2>&1 && [ -z "$root" ]; then
	users=$(getent passwd 2>/dev/null) || users=
else
	users=$(cat "$root/etc/passwd" 2>/dev/null) || users=
fi
denied_keys=
set -f
saved_ifs=$IFS
IFS=$nl
for entry in $users; do
	IFS=$saved_ifs
	user=${entry%%:*}
	# The sixth field of the passwd line, without a process of its own.
	case $entry in
	*:*:*:*:*:*)
		home=${entry#*:*:*:*:*:}
		home=${home%%:*}
		;;
	*) home= ;;
	esac
	case $home in
	/*) ;;
	*) continue ;;
	esac
	if [ ! -d "$root$home" ]; then
		continue
	fi
	for pattern in $key_files; do
		[ "$pattern" != none ] || continue
		# Only a pattern with a "%" needs the expansion below.
		case $pattern in
		*%*)
			p=$(printf '%s\n' "$pattern" | awk -v h="$home" -v u="$user" '{
				out = ""
				for (i = 1; i <= length($0); i++) {
					c = substr($0, i, 1)
					if (c == "%" && i < length($0)) {
						d = substr($0, ++i, 1)
						if (d == "h") c = h
						else if (d == "u") c = u
						else if (d == "%") c = "%"
						else c = "%" d
					}
					out = out c
				}
				print out
			}')
			;;
		*) p=$pattern ;;
		esac
		case $p in
		/*) ;;
		*) p=$home/$p ;;
		esac
		if [ ! -x "$root$home" ]; then
			# Several accounts may share a home directory: one record each.
			case "$nl$denied_keys$nl" in
			*"$nl$p$nl"*) ;;
			*)
				lemano_emit_denied File "$p"
				denied_keys=$denied_keys$nl$p
				;;
			esac
			continue
		fi
		# Split on line breaks only, so a space in the home or the pattern
		# stays in the path.
		IFS=$nl
		set +f
		for f in $root$p; do
			if [ -e "$f" ] || [ -h "$f" ]; then
				places="$places$nl${f#"$root"}"
			fi
		done
		set -f
		IFS=$saved_ifs
	done
	IFS=$nl
done
IFS=$saved_ifs
set +f
# The paths the target adds may be patterns: "*", "?" and "[...]" match
# within one element of the path.
lemano_include_places
places="$places$lemano_include_out"

# The users' own files the target names: for each user of
# LEMANO_USER_NAMES, the paths of LEMANO_USER_PATHS that exist in the
# home, and the folders between the home and each (user_folders), whose
# own metadata is read so that they can be made again as they were.
user_folders=
if [ -n "${LEMANO_USER_NAMES:-}" ] && [ -n "${LEMANO_USER_PATHS:-}" ]; then
	set -f
	IFS=$nl
	for entry in $users; do
		IFS=$saved_ifs
		user=${entry%%:*}
		case "$nl$LEMANO_USER_NAMES$nl" in
		*"$nl$user$nl"*) ;;
		*)
			IFS=$nl
			continue
			;;
		esac
		case $entry in
		*:*:*:*:*:*)
			home=${entry#*:*:*:*:*:}
			home=${home%%:*}
			;;
		*) home= ;;
		esac
		case $home in
		/?*) ;;
		*)
			IFS=$nl
			continue
			;;
		esac
		if [ ! -d "$root$home" ]; then
			IFS=$nl
			continue
		fi
		if [ ! -x "$root$home" ]; then
			lemano_emit_denied File "$home"
			IFS=$nl
			continue
		fi
		IFS=$nl
		for rel in $LEMANO_USER_PATHS; do
			# Split on line breaks only, so a space in the home or the
			# path stays in the path.
			set +f
			for f in $root$home/$rel; do
				if [ -e "$f" ] || [ -h "$f" ]; then
					p=${f#"$root"}
					places="$places$nl$p"
					d=${p%/*}
					while [ "$d" != "$home" ] && [ -n "$d" ]; do
						case "$nl$user_folders$nl" in
						*"$nl$d$nl"*) ;;
						*) user_folders="$user_folders$nl$d" ;;
						esac
						case $d in
						*/*) d=${d%/*} ;;
						*) d= ;;
						esac
					done
				fi
			done
			set -f
			IFS=$nl
		done
	done
	IFS=$saved_ifs
	set +f
fi

# The signing keys the package sources name directly in /usr/share/keyrings
# that no package owns: part of the configuration like any other file. A
# key a package owns, and any other path a source names, is not read. One
# ownership query covers all the candidates.
source_keys=$(
	for f in "$root"/etc/apt/sources.list "$root"/etc/apt/sources.list.d/*; do
		[ -f "$f" ] || continue
		cat -- "$f" 2>/dev/null || :
		printf '\n'
	done | awk '
		function emit(s,    n, w, i) {
			n = split(s, w, /[ \t,]+/)
			for (i = 1; i <= n; i++) if (w[i] != "") print w[i]
		}
		{ line = $0; low = tolower(line) }
		low ~ /^signed-by:/ { field = 1; sub(/^[^:]*:/, "", line); emit(line); next }
		field && line ~ /^[ \t]/ { emit(line); next }
		{ field = 0 }
		(k = index(low, "signed-by=")) > 0 {
			s = substr(line, k + 10)
			sub(/[] \t].*$/, "", s)
			print s
		}
	' | awk '
		/^\/usr\/share\/keyrings\/[^\/]+$/ && !/\.\./ && !seen[$0]++
	'
)
if [ -n "$source_keys" ]; then
	candidates=
	set -f
	IFS=$nl
	for p in $source_keys; do
		if [ -f "$root$p" ] || [ -h "$root$p" ]; then
			candidates="$candidates$nl$p"
		fi
	done
	IFS=$saved_ifs
	set +f
	candidates=${candidates#"$nl"}
	source_keys=
	if [ -n "$candidates" ]; then
		case $adapter in
		debian)
			# dpkg-query -S answers "package: path" for each file a
			# package owns.
			owned=$(printf '%s\n' "$candidates" | awk '{ gsub(/[][*?\\]/, "\\\\&"); print }' | tr '\n' '\0' |
				lemano_with_timeout "$verify_time" xargs -0 dpkg-query -S 2>/dev/null |
				awk '(k = index($0, ": /")) > 0 { print substr($0, k + 2) }') || owned=
			source_keys=$(printf '%s\n' "$candidates" | awk -v owned="$owned" '
				BEGIN { n = split(owned, o, "\n"); for (i = 1; i <= n; i++) have[o[i]] = 1 }
				!($0 in have)')
			;;
		rhel)
			# rpm answers "file PATH is not owned by any package" for
			# each file no package owns.
			source_keys=$(printf '%s\n' "$candidates" | tr '\n' '\0' |
				lemano_with_timeout "$verify_time" xargs -0 rpm -qf --qf '%{NAME}\n' -- 2>&1 |
				awk '/^file .* is not owned by any package$/ { print substr($0, 6, length($0) - 33) }') || source_keys=
			;;
		esac
	fi
	if [ -n "$source_keys" ]; then
		set -f
		IFS=$nl
		for p in $source_keys; do
			places="$places$nl$p"
		done
		IFS=$saved_ifs
		set +f
	fi
fi

# The changed files outside the places walked, each read on its own.
extra=$(printf '%s\n' "$verified" | awk -F '\t' -v places="$places" '
	BEGIN { n = split(places, pl, "\n") }
	$2 == "m" {
		p = substr($0, 5)
		for (i = 1; i <= n; i++)
			if (p == pl[i] || index(p, pl[i] "/") == 1) next
		print p
	}')

# walk START ETC MODE DEPTH: prints what find sees under START, at most
# DEPTH levels down: with MODE "stat", one S record per entry (and a T
# record after a link, its target); with MODE "hash", the sha256sum line
# of each regular file it can read. ETC is 1 for /etc, whose
# version-control folders are not walked. Plain paths the target
# excludes are not walked.
walk() {
	w_start=$1
	w_etc=$2
	w_mode=$3
	w_depth=$4
	if [ "$w_etc" = 1 ]; then
		set -- \( -name .git -o -name .hg -o -name .svn -o -name .bzr -o -name .etckeeper \)
	else
		set -- -false
	fi
	set -f
	IFS=$nl
	for x in ${LEMANO_EXCLUDE_PATHS:-}; do
		case $x in
		*[*?[\\]*) ;;
		*) set -- "$@" -o -path "$root$x" ;;
		esac
	done
	# The files that hold credentials are never opened: no hash.
	if [ "$w_mode" != stat ]; then
		for x in ${LEMANO_REFUSED_NAMES:-}; do
			case $x in
			*/*) set -- "$@" -o -type f -ipath "*/$x" ;;
			*) set -- "$@" -o -type f -iname "$x" ;;
			esac
		done
	fi
	IFS=$saved_ifs
	set +f
	if [ "$w_mode" = stat ]; then
		find "$w_start" -maxdepth "$w_depth" \( "$@" \) -prune -o -name "*$nl*" -printf 'N\n' -prune -o \
			-type d ! \( -readable -executable \) -printf 'S\tD\td\t%u\t%g\t%m\t0\t%T@\t%A@\t%p\n' -prune -o \
			-type f -readable -printf 'S\tr\tf\t%u\t%g\t%m\t%s\t%T@\t%A@\t%p\n' -o \
			-type f -printf 'S\tu\tf\t%u\t%g\t%m\t%s\t%T@\t%A@\t%p\n' -o \
			-type d -printf 'S\t-\td\t%u\t%g\t%m\t0\t%T@\t%A@\t%p\n' -o \
			-type l -printf 'S\t-\tl\t%u\t%g\t%m\t0\t%T@\t%A@\t%p\n' -printf 'T\t%l\n' \
			2>/dev/null || :
	elif [ "$as_root" != 1 ]; then
		find "$w_start" -maxdepth "$w_depth" \( "$@" \) -prune -o -name "*$nl*" -prune -o \
			-type d ! \( -readable -executable \) -prune -o \
			-type f -readable -exec sha256sum -- {} + 2>/dev/null || :
	else
		# Root hashes the files whose folders only root can change. A
		# folder an ordinary user may change (not root's, or its group or
		# others may write to it) is left out of this walk: there the user
		# could swap a file for a link between find and sha256sum's open,
		# so it is hashed by hash_open, as lemano_folder_owner decides. The
		# folders above the start are checked first, in one command.
		w_up=
		w_p=${w_start%/*}
		while [ -n "$w_p" ]; do
			w_up="$w_up$nl$w_p"
			w_p=${w_p%/*}
		done
		w_open=$(
			set -f
			IFS=$nl
			# shellcheck disable=SC2086 # one folder per line
			find / $w_up -maxdepth 0 \( ! -uid 0 -o -perm /022 \) -print 2>/dev/null
		) || w_open=
		if [ -n "$w_open" ]; then
			if [ -d "$w_start" ] && [ ! -h "$w_start" ]; then
				[ "$w_depth" = 0 ] || hash_open "$w_start" "$w_depth" "$@"
			else
				hash_folder "$w_start" "$w_start" 0 "$@"
			fi
			return 0
		fi
		w_out=$(find "$w_start" -maxdepth "$w_depth" \( "$@" \) -prune -o -name "*$nl*" -prune -o \
			-type d ! \( -readable -executable \) -prune -o \
			-type d \( ! -uid 0 -o -perm /022 \) -exec printf 'P\t%s\n' {} \; -prune -o \
			-type f -readable -exec sha256sum -- {} + 2>/dev/null) || :
		case $w_out in
		*"P	"*)
			printf '%s\n' "$w_out" | grep -v '^P	' || :
			set -f
			IFS=$nl
			for w_p in $(printf '%s\n' "$w_out" | sed -n 's/^P	//p'); do
				IFS=$saved_ifs
				hash_open "$w_p" "$w_depth" "$@"
				IFS=$nl
			done
			IFS=$saved_ifs
			set +f
			;;
		*) [ -z "$w_out" ] || printf '%s\n' "$w_out" ;;
		esac
	fi
}

# hash_open DIR DEPTH PRUNE...: hashes the files under DIR, a folder an
# ordinary user may change, leaving out what PRUNE matches (DEPTH 0: none,
# DIR's own files being below it). Each folder of the queue, DIR first,
# is walked whole by hash_tree, which hands back the subfolders that need
# a decision of their own; those join the queue.
hash_open() {
	ho_queue=$1
	[ "$2" != 0 ] || return 0
	shift 2
	while [ -n "$ho_queue" ]; do
		ho_p=${ho_queue%%"$nl"*}
		case $ho_queue in
		*"$nl"*) ho_queue=${ho_queue#*"$nl"} ;;
		*) ho_queue= ;;
		esac
		ho_out=$(hash_tree "$ho_p" "$@") || :
		case $ho_out in
		*"P	"*)
			printf '%s\n' "$ho_out" | grep -v '^P	' || :
			ho_more=$(printf '%s\n' "$ho_out" | sed -n 's/^P	//p')
			ho_queue=$ho_queue${ho_queue:+$nl}$ho_more
			;;
		*) [ -z "$ho_out" ] || printf '%s\n' "$ho_out" ;;
		esac
	done
}

# hash_tree DIR PRUNE...: one decision for DIR (lemano_folder_owner on
# its files), then one walk of its whole subtree as the account decided,
# hashing every file that account can read. The walk leaves out, as
# "P path" records, only the subfolders that could change the decision:
# owned by neither root nor that account, writable by others, sticky and
# writable by its group, or writable by a group not known to hold that
# account alone. A root folder inside the account's folder stays in the
# walk: the account can rename it anyway, and reading as the account
# gives nothing beyond its own rights. In a sticky folder that its group
# or others may write to, each file's owner may rename that file, so
# each file gets its own decision (hash_folder) and each subfolder its
# own walk.
hash_tree() {
	ht_p=$1
	shift
	if [ -n "$(find "$ht_p" -maxdepth 0 -perm -1000 -perm /022 2>/dev/null)" ]; then
		ht_files=$(find "$ht_p" -mindepth 1 -maxdepth 1 \( "$@" \) -prune -o -name "*$nl*" -prune -o \
			-type f -print 2>/dev/null) || :
		set -f
		IFS=$nl
		for ht_x in $ht_files; do
			IFS=$saved_ifs
			hash_folder "$ht_x" "$ht_x" 0
			IFS=$nl
		done
		IFS=$saved_ifs
		set +f
		find "$ht_p" -mindepth 1 -maxdepth 1 \( "$@" \) -prune -o -name "*$nl*" -prune -o \
			-type d ! \( -readable -executable \) -prune -o -type d -printf 'P\t%p\n' 2>/dev/null || :
		return 0
	fi
	if ! lemano_folder_owner "$ht_p/."; then
		printf 'R\t%s\t%s\t%s\n' "$lemano_fo_reason" "$lemano_fo_folder" "$ht_p"
		return 0
	fi
	# The groups whose members are known to be the account alone, or no
	# one: the folder's own group when it may write (the decision checked
	# it), and the account's primary group.
	ht_safe=
	if [ -n "$(find "$ht_p" -maxdepth 0 -perm /020 2>/dev/null)" ]; then
		ht_safe=$(stat -c '%g' -- "$ht_p" 2>/dev/null) || ht_safe=
	fi
	if [ -z "$lemano_fo_uid" ]; then
		[ "$(readlink -f -- "$ht_p" 2>/dev/null)" = "$ht_p" ] || return 0
		ht_as=
		ht_owner="! -uid 0"
	else
		printf 'A\t%s\n' "$ht_p"
		ht_as=$lemano_fo_as
		ht_uid=$lemano_fo_uid
		ht_owner="! -uid 0 ! -uid $ht_uid"
		ht_gid=$lemano_fo_gid
		# shellcheck disable=SC2034 # read by lemano_fo_group_members
		lemano_fo_users=
		# shellcheck disable=SC2034 # read by lemano_fo_group_members
		lemano_fo_groups_seen=
		if [ "$ht_gid" != "$ht_safe" ] && lemano_fo_group_members "$ht_gid" "$ht_uid"; then
			ht_safe="$ht_safe $ht_gid"
		fi
	fi
	ht_gids=
	for ht_g in $ht_safe; do
		ht_gids="$ht_gids ! -gid $ht_g"
	done
	# find starts from /: it fails when the account cannot enter the
	# folder the step runs in (the login user's home, often 0700).
	# shellcheck disable=SC2086 # the words that run a command as the account, and plain tests
	(cd / && $ht_as find "$ht_p" -mindepth 1 \( "$@" \) -prune -o -name "*$nl*" -prune -o \
		-type d ! \( -readable -executable \) -prune -o \
		-type d \( $ht_owner -o -perm /002 -o -perm -1000 -perm /020 -o -perm /020 $ht_gids \) \
		-exec printf 'P\t%s\n' {} \; -prune -o \
		-type f -readable -exec sha256sum -- {} + 2>/dev/null </dev/null) || :
}

# hash_folder PATH START DEPTH PRUNE...: hashes START (DEPTH 0, a file)
# or the files directly in the folder START (DEPTH 1), as the account
# lemano_folder_owner names for PATH (START, or "START/." for a folder's
# files). Root acts itself only when the folder's resolved path is the
# one walked: otherwise a folder on the way was swapped for a link since
# the walk. A refused START prints "R reason folder START" (folder is
# the one that failed the check, or empty), and one read as
# another account "A START", so that its files are reported with a
# reason.
hash_folder() {
	hf_path=$1
	hf_start=$2
	hf_depth=$3
	shift 3
	[ $# -gt 0 ] || set -- -false
	if ! lemano_folder_owner "$hf_path"; then
		printf 'R\t%s\t%s\t%s\n' "$lemano_fo_reason" "$lemano_fo_folder" "$hf_start"
		return 0
	fi
	if [ -z "$lemano_fo_uid" ]; then
		[ "$(readlink -f -- "${hf_path%/*}" 2>/dev/null)" = "${hf_path%/*}" ] || return 0
		hf_as=
	else
		printf 'A\t%s\n' "$hf_start"
		hf_as=$lemano_fo_as
	fi
	# find starts from / (hash_tree says why).
	# shellcheck disable=SC2086 # the words that run a command as the account
	(cd / && $hf_as find "$hf_start" -mindepth "$hf_depth" -maxdepth "$hf_depth" \( "$@" \) -prune -o -name "*$nl*" -prune -o \
		-type f -readable -exec sha256sum -- {} + 2>/dev/null </dev/null) || :
}

# scan MODE: walks every place, then each changed file outside them.
scan() {
	set -f
	IFS=$nl
	for p in $places; do
		IFS=$saved_ifs
		if [ -e "$root$p" ] || [ -h "$root$p" ]; then
			if [ "$p" = /etc ]; then
				walk "$root$p" 1 "$1" 4096
			else
				walk "$root$p" 0 "$1" 4096
			fi
		fi
		IFS=$nl
	done
	for p in $extra $user_folders; do
		IFS=$saved_ifs
		if [ -e "$root$p" ] || [ -h "$root$p" ]; then
			walk "$root$p" 0 "$1" 0
		fi
		IFS=$nl
	done
	IFS=$saved_ifs
	set +f
}

inventory=$(scan stat)
# sha256sum writes "\" before the line of a name holding a backslash or a
# line break, and escapes them in the name. The R and A records of
# hash_folder pass as they are.
hashes=$(scan hash | awk '/^[RA]\t/ { print; next } {
	esc = (substr($0, 1, 1) == "\\")
	line = esc ? substr($0, 2) : $0
	h = substr(line, 1, 64)
	p = substr(line, 67)
	if (esc) { gsub(/\\\\/, "\001", p); gsub(/\\n/, "\n", p); gsub(/\001/, "\\", p) }
	print "H\t" h "\t" p
}')

# 3. The owner of each file and link, and of each missing file.
owners=
paths=$(
	printf '%s\n' "$inventory" | awk -F '\t' -v root="$root" '
		$1 == "S" && ($3 == "f" || $3 == "l") {
			p = $0
			for (i = 0; i < 9; i++) p = substr(p, index(p, "\t") + 1)
			print substr(p, length(root) + 1)
		}'
	printf '%s\n' "$verified" | awk -F '\t' '$2 == "x" { print substr($0, 5) }'
)
case $adapter in
debian)
	if [ -n "$paths" ]; then
		# dpkg-query -S reads "*", "?", "[" and "\" in a name as a pattern;
		# they are escaped so that each name matches only itself.
		owners=$(printf '%s\n' "$paths" | awk '{ gsub(/[][*?\\]/, "\\\\&"); print }' | tr '\n' '\0' |
			lemano_with_timeout "$verify_time" xargs -0 dpkg-query -S 2>/dev/null | awk '
				/^(local )?diversion by / { next }
				(k = index($0, ": /")) > 0 { print "O\t" substr($0, k + 2) "\t" substr($0, 1, k - 1) }
			') || owners=
	fi
	;;
rhel)
	if [ -n "$paths" ]; then
		owners=$(lemano_with_timeout "$verify_time" rpm -qa --qf '[%{FILENAMES}\t%{=NAME}\n]' 2>/dev/null | awk '{ print "O\t" $0 }') || owners=
	fi
	;;
esac

# The files a git checkout's index tracks belong to the checkout (the
# Checkout kind) and are not printed here. Untracked and ignored files
# are. A checkout whose index cannot be read keeps all its files here.
tracked=$(
	set -f
	IFS=$nl
	# shellcheck disable=SC2086 # one place per line
	lemano_checkouts $places | while IFS="$(printf '\t')" read -r t_vcs t_dir t_meta; do
		[ "$t_vcs" = git ] && [ -f "$root$t_meta/index" ] || continue
		lemano_git_index "$root$t_meta/index" | awk -F '\t' -v d="$t_dir" '
			$1 == "I" && $7 == 0 && ($2 == "100644" || $2 == "100755" || $2 == "120000") {
				p = $0
				for (i = 0; i < 7; i++) p = substr(p, index(p, "\t") + 1)
				print "X\t" d "/" p
			}'
	done
)

# The birth time of each file and link, where the file system keeps one
# (stat prints 0 otherwise; find cannot print it), and whether it was
# made and last changed (content, or owner and mode) before the host's
# first boot: such a file came with the system image. The modification
# and change times are volatile or not kept; this says it once.
births=
first_boot=$(lemano_first_boot | cut -f 1)
if [ -n "$paths" ]; then
	births=$(printf '%s\n' "$paths" | awk -v root="$root" 'NF { print root $0 }' | tr '\n' '\0' |
		xargs -0 stat -c 'B	%W	%Y	%Z	%n' -- 2>/dev/null) || :
fi

# 4. One object per path.
{
	printf '%s\n' "$tracked"
	printf '%s\n' "$births"
	printf '%s\n' "$verified"
	printf '%s\n' "$owners"
	printf '%s\n' "$hashes"
	printf '%s\n' "$inventory"
} | awk -F '\t' -v root="$root" -v adapter="$adapter" -v verify_ok="$verify_ok" -v first_boot="$first_boot" "$lemano_awk"'
	function after(s, n,   i) {
		for (i = 0; i < n; i++) s = substr(s, index(s, "\t") + 1)
		return s
	}
	# walked_by: for a file without a hash, the nearest of the file and its
	# folders that was refused (the reason) or walked as another account
	# ("A"), or "" when neither.
	function walked_by(path,   d) {
		d = path
		while (d != "") {
			if (d in refused) return refused[d]
			if (d in asuser) return "A"
			if (!sub(/\/[^\/]*$/, "", d)) break
		}
		return ""
	}
	function under_closed(path,   d) {
		d = path
		while (sub(/\/[^\/]*$/, "", d) && d != "")
			if (d in closed) return 1
		return 0
	}
	function own(path) {
		if (adapter == "none") { lemano_o("File", path, "ownership", "unknown"); return }
		if (!(path in owner)) { lemano_o("File", path, "ownership", "none"); return }
		lemano_o("File", path, "ownership", "package")
		lemano_o("File", path, "packageOwner", owner[path])
		if (vflag[path] == "m" || vflag[path] == "x") lemano_o("File", path, "packageModified", "true")
		else if (verify_ok && vflag[path] != "u") lemano_o("File", path, "packageModified", "false")
	}
	$1 == "V" {
		p = after($0, 2)
		vflag[p] = $2
		if ($2 == "x") missing[++nmissing] = p
		next
	}
	$1 == "O" {
		p = $2
		pkg = after($0, 2)
		if (!((p, pkg) in seenown)) {
			seenown[p, pkg] = 1
			# Several packages may own one path: their names, sorted.
			if (p in owner) {
				n = split(owner[p] ", " pkg, list, ", ")
				for (i = 2; i <= n; i++)
					for (j = i; j > 1 && list[j] < list[j - 1]; j--) { t = list[j]; list[j] = list[j - 1]; list[j - 1] = t }
				owner[p] = list[1]
				for (i = 2; i <= n; i++) owner[p] = owner[p] ", " list[i]
			} else owner[p] = pkg
		}
		next
	}
	$1 == "X" { tracked[after($0, 1)] = 1; next }
	$1 == "B" {
		if ($2 !~ /^[1-9][0-9]*$/) next
		p = substr(after($0, 4), length(root) + 1)
		btime[p] = $2
		if (first_boot != "" && $2 + 0 < first_boot + 0 && $3 + 0 < first_boot + 0 && $4 + 0 < first_boot + 0) image[p] = 1
		next
	}
	$1 == "H" { hash[substr(after($0, 2), length(root) + 1)] = $2; next }
	$1 == "R" { refused[substr(after($0, 3), length(root) + 1)] = ($3 == "") ? $2 : $2 ": " substr($3, (index($3, root) == 1) ? length(root) + 1 : 1); next }
	$1 == "A" { asuser[substr(after($0, 1), length(root) + 1)] = 1; next }
	$1 == "N" { newline_names++; next }
	$1 == "T" { if (last != "") lemano_o("File", last, "target", after($0, 1)); last = ""; next }
	$1 == "S" {
		last = ""
		p = substr(after($0, 9), length(root) + 1)
		if (p == "" || p in seen || p in tracked) next
		seen[p] = 1
		type = ($3 == "f") ? "file" : ($3 == "d") ? "dir" : "symlink"
		mode = $6
		while (length(mode) < 4) mode = "0" mode
		lemano_o("File", p, "type", type)
		lemano_o("File", p, "owner", $4)
		lemano_o("File", p, "group", $5)
		lemano_o("File", p, "mode", mode)
		lemano_o("File", p, "mtime", int($8))
		lemano_o("File", p, "atime", int($9))
		# Only for a file no package owns, the one the image rule reads.
		if (adapter != "none" && !(p in owner) && (p in btime)) lemano_o("File", p, "birthTime", btime[p])
		if (adapter != "none" && !(p in owner) && (p in image)) lemano_o("File", p, "beforeFirstBoot", "true")
		if (type == "file") {
			lemano_o("File", p, "size", $7)
			why = (p in hash) ? "" : walked_by(p)
			if (ENVIRON["LEMANO_REFUSED_RE"] != "" && tolower(p) ~ ENVIRON["LEMANO_REFUSED_RE"]) lemano_e("File", p, "not read: a file that holds credentials")
			else if (p in hash) lemano_o("File", p, "sha256", hash[p])
			else if (why != "" && why != "A") lemano_e("File", p, "not read: " why)
			else if ($2 == "u") lemano_e("File", p, "permission denied")
			else if (why == "A") lemano_e("File", p, "not read: the user who can change its folder cannot read it")
			else lemano_e("File", p, "the content could not be read")
		}
		if (type == "dir" && $2 == "D") {
			lemano_e("File", p, "permission denied")
			closed[p] = 1
		}
		if (type != "dir") own(p)
		if (type == "symlink") last = p
		next
	}
	END {
		for (i = 1; i <= nmissing; i++) {
			p = missing[i]
			if (p in seen) continue
			seen[p] = 1
			lemano_o("File", p, "type", "missing")
			own(p)
		}
		# What the package manager could not check for lack of privilege,
		# unless a directory above it was already reported.
		for (p in vflag) {
			if (p in seen || (vflag[p] != "d" && vflag[p] != "u") || under_closed(p)) continue
			lemano_e("File", p, "permission denied")
		}
		if (newline_names) lemano_e("File", "find", newline_names " path(s) with a line break in their name are not read")
	}
'
