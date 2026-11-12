# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The Package kind's read step. With LEMANO_OP=discover it prints one
# object per installed package, read from the package manager's own
# database:
#
#   Debian family: dpkg-query -W (version, architecture, state, hold,
#   priority, section), the installer's initial-status.gz
#   (installedWithSystem),
#   apt-mark showmanual (manual), apt-cache policy (origin, candidate);
#   RHEL family: rpm -qa, the versionlock plugin's list for held, and
#   dnf check-update, from dnf's cache, for candidate.
#
# A read leaves nothing on the host except, on the RHEL family, the small
# dnf folder under /var/tmp named below. apt-mark and apt-cache rebuild
# apt's cache files under /var/cache/apt when they run as root and the
# files are out of date. lemano_apt_run therefore reads a current cache as
# an ordinary account, which cannot write one, and turns the cache files
# off when the cache is not current. dnf never runs as root: it writes
# its history database and its logs even when it only reads from its
# cache. lemano_dnf_run runs it as an ordinary account, whose only trace
# is a small folder under /var/tmp; without such an account, or without a
# cache, candidate is recorded as unavailable, with the reason NeedsDnf
# or NoDnfCache. manual, origin and installedWithSystem are in dnf's
# history database, which the engine reads: the step records them as
# unavailable with the reason NeedsDnf for the engine to fill.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library
# shellcheck disable=SC2016 # format strings for dpkg-query and rpm, not shell

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error Package "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

root=${LEMANO_ROOT:-}
nl='
'
step_time=${LEMANO_COMMAND_TIMEOUT:-60}
# Each tool may use a third of the step's time, so a slow one leaves
# time for the others.
tool_time=$((step_time / 3))
if [ "$tool_time" -lt 5 ]; then
	tool_time=5
fi

# read_debian: dpkg's database, apt's marks and apt's policy.
read_debian() {
	native=$(dpkg --print-architecture 2>/dev/null) || native=
	rc=0
	list=$(lemano_with_timeout "$tool_time" dpkg-query -W -f '${Package}\t${Architecture}\t${Version}\t${Status}\t${Priority}\t${Section}\n' 2>/dev/null) || rc=$?
	if [ "$rc" -ne 0 ]; then
		lemano_emit_error Package "dpkg-query" "dpkg-query -W failed"
		return 0
	fi

	# The packages the installer put on the system, when it kept their
	# list. A package of priority required, important or standard also
	# comes with the system: installers and images install those.
	initial=
	if [ -r "$root/var/log/installer/initial-status.gz" ]; then
		initial=$(gzip -dc "$root/var/log/installer/initial-status.gz" 2>/dev/null) || initial=
	fi

	manual_ok=1
	rc=0
	manual=$(lemano_apt_run "$tool_time" apt-mark showmanual 2>/dev/null) || rc=$?
	if [ "$rc" -ne 0 ]; then
		manual_ok=0
		manual=
		lemano_emit_error Package "apt-mark" "apt-mark showmanual failed"
	fi

	# The names apt knows the packages by: the plain name for the host's
	# own architecture, name:arch for another one.
	names=$(printf '%s\n' "$list" | awk -F '\t' -v native="$native" '
		$1 != "" && $4 !~ / not-installed$/ {
			if ($2 == native || $2 == "all" || native == "") print $1
			else print $1 ":" $2
		}')

	policy_ok=1
	policy=
	if [ -n "$names" ]; then
		rc=0
		policy=$(printf '%s\n' "$names" | lemano_apt_run "$tool_time" -x apt-cache policy 2>/dev/null) || rc=$?
		if [ "$rc" -ne 0 ]; then
			policy_ok=0
			policy=
			lemano_emit_error Package "apt-cache" "apt-cache policy failed"
		fi
	fi

	# When each package was first installed: the earliest "install" line
	# of dpkg's logs, rotated ones included, and the birth time of its
	# folder in /usr/share/doc (or the link there), which an upgrade or a
	# reinstall keeps; the earlier of the two. The time of a package's
	# file list is not used: every upgrade rewrites it. A log line's local
	# time is read as the host reads it.
	first=
	logs=$(
		for f in "$root"/var/log/dpkg.log*; do
			case $f in
			*.gz) gzip -dc "$f" 2>/dev/null || : ;;
			*) cat "$f" 2>/dev/null || : ;;
			esac
		done | awk '$3 == "install" && NF >= 4 {
			p = $4; sub(/:.*/, "", p); t = $1 " " $2
			if (!(p in m) || t < m[p]) m[p] = t
		} END { for (p in m) print p "\t" m[p] }'
	) || logs=
	if [ -n "$logs" ]; then
		epochs=$(printf '%s\n' "$logs" | cut -f 2 | date -f - +%s 2>/dev/null) || epochs=
		if [ -n "$epochs" ] && [ "$(printf '%s\n' "$epochs" | wc -l)" -eq "$(printf '%s\n' "$logs" | wc -l)" ]; then
			first=$({
				printf '%s\n' "$logs" | cut -f 1 | sed 's/^/N	/'
				printf '%s\n' "$epochs" | sed 's/^/E	/'
			} | awk -F '\t' '$1 == "N" { name[++n] = $2; next } { print "G\t" name[++e] "\t" $2 }')
		fi
	fi
	if [ -d "$root/usr/share/doc" ]; then
		births=$(find "$root/usr/share/doc" -mindepth 1 -maxdepth 1 -exec stat -c '%W	%n' -- {} + 2>/dev/null |
			awk -F '\t' '$1 ~ /^[1-9][0-9]*$/ { n = $2; sub(/.*\//, "", n); print "D\t" n "\t" $1 }') || births=
		first="$first$nl$births"
	fi

	# The marks and the policy come first: the packages are printed as
	# they are read.
	{
		printf '%s\n' "$first"
		printf '%s\n' "$manual" | awk 'NF { print "M\t" $1 }'
		printf '%s\n' "$initial" | awk '/^Package: / { print "I\t" $2 }'
		printf '%s\n' "$policy" | awk '{ print "P\t" $0 }'
		printf '%s\n' "$list" | awk '{ print "L\t" $0 }'
	} | awk -v native="$native" -v manual_ok="$manual_ok" -v policy_ok="$policy_ok" "$lemano_awk"'
		function rest(s) { return substr(s, 3) }
		function earliest(name, t, src) {
			if (!(name in ftime) || t + 0 < ftime[name] + 0) { ftime[name] = t; fsrc[name] = src }
		}
		/^G\t/ { split($0, g, "\t"); earliest(g[2], g[3], "dpkgLog"); next }
		/^D\t/ { split($0, g, "\t"); earliest(g[2], g[3], "docFolder"); next }
		/^M\t/ { manual[rest($0)] = 1; next }
		/^I\t/ { initial[rest($0)] = 1; next }
		/^P\t/ {
			line = rest($0)
			if (line ~ /^[^ ].*:$/) {
				# The heading of one package: its name and a colon.
				pkg = substr(line, 1, length(line) - 1)
				installed_seen = 0
				in_installed = 0
				next
			}
			if (line ~ /^  Candidate: /) {
				c = substr(line, 14)
				if (c != "(none)") candidate[pkg] = c
				next
			}
			if (line ~ /^ \*\*\* /) { in_installed = 1; installed_seen = 1; seen_installed[pkg] = 1; next }
			if (line ~ /^     [^ ]/) { in_installed = 0; next }
			if (line ~ /^        [^ ]/ && in_installed) {
				split(line, f, " ")
				# f[1] is the priority, f[2] the URI or the status file, f[3]
				# the suite and component.
				if (f[2] != "/var/lib/dpkg/status" && !(pkg in origin)) origin[pkg] = f[2] " " f[3]
			}
			next
		}
		/^L\t/ {
			n = split(rest($0), f, "\t")
			if (n < 4 || f[1] == "") next
			split(f[4], st, " ")
			want = st[1]
			state = st[3]
			if (state == "not-installed" || state == "") next
			id = f[1]
			if (!(f[2] == native || f[2] == "all" || native == "")) id = f[1] ":" f[2]
			if (f[3] == "") next
			lemano_o("Package", id, "version", f[3])
			lemano_o("Package", id, "arch", f[2])
			lemano_o("Package", id, "state", state)
			lemano_o("Package", id, "held", (want == "hold") ? "true" : "false")
			if (manual_ok) lemano_o("Package", id, "manual", (id in manual) ? "true" : "false")
			lemano_o("Package", id, "installedWithSystem", (f[5] == "required" || f[5] == "important" || f[5] == "standard" || f[1] in initial) ? "true" : "false")
			if (f[6] != "") lemano_o("Package", id, "section", f[6])
			if (f[1] in ftime) {
				lemano_o("Package", id, "firstInstalled", ftime[f[1]])
				lemano_o("Package", id, "firstInstalledFrom", fsrc[f[1]])
			}
			if (policy_ok) {
				if (id in candidate) lemano_o("Package", id, "candidate", candidate[id])
				if (id in origin) lemano_o("Package", id, "origin", origin[id])
				else if (id in seen_installed) lemano_o("Package", id, "origin", "local")
			}
		}
	'
}

# read_rhel: rpm's database and the versionlock plugin's list.
read_rhel() {
	rc=0
	list=$(lemano_with_timeout "$tool_time" rpm -qa --qf '%{NAME}\t%{ARCH}\t%{EPOCH}\t%{VERSION}\t%{RELEASE}\t%{INSTALLTIME}\n' 2>/dev/null) || rc=$?
	if [ "$rc" -ne 0 ]; then
		lemano_emit_error Package "rpm" "rpm -qa failed"
		return 0
	fi
	main_arch=$(uname -m 2>/dev/null) || main_arch=

	# The versionlock plugin: its settings, then its list of locks. Without
	# the plugin nothing is locked.
	locks=
	locks_ok=1
	conf=$root/etc/dnf/plugins/versionlock.conf
	if [ -e "$conf" ]; then
		if [ ! -r "$conf" ]; then
			lemano_emit_denied Package "/etc/dnf/plugins/versionlock.conf"
			locks_ok=0
		else
			settings=$(awk '
				/^[ \t]*\[/ { section = $0; gsub(/[ \t\[\]]/, "", section); next }
				section == "main" && /^[ \t]*(enabled|locklist)[ \t]*=/ {
					key = $0; sub(/[ \t]*=.*/, "", key); gsub(/[ \t]/, "", key)
					value = $0; sub(/^[^=]*=[ \t]*/, "", value); sub(/[ \t\r]+$/, "", value)
					v[key] = value
				}
				END { printf "%s\t%s\n", v["enabled"], v["locklist"] }
			' "$conf")
			enabled=${settings%%"	"*}
			locklist=${settings#*"	"}
			case $enabled in
			0 | [Ff]alse | [Nn]o | [Oo]ff) ;;
			*)
				if [ -n "$locklist" ]; then
					if [ -e "$root$locklist" ] && [ ! -r "$root$locklist" ]; then
						lemano_emit_denied Package "$locklist"
						locks_ok=0
					elif [ -r "$root$locklist" ]; then
						locks=$(awk '
							{ sub(/\r$/, ""); sub(/^[ \t]+/, ""); sub(/[ \t]+$/, "") }
							$0 == "" || substr($0, 1, 1) == "#" || substr($0, 1, 1) == "!" { next }
							{ print }
						' "$root$locklist")
					fi
				fi
				;;
			esac
		fi
	fi

	# The versions dnf would upgrade to, from its cache: one line per
	# package, "name.arch version repository". Without an account to run
	# dnf as, or without a cache, candidate is unavailable; another failure
	# is an error and leaves candidate out.
	cand=
	cand_state=ok
	rc=0
	lemano_dnf_run check-update || rc=$?
	case $rc in
	0 | 100) cand=$lemano_dnf_out ;;
	125) cand_state=NeedsDnf ;;
	*)
		case $lemano_dnf_out in
		*"no cache for"*) cand_state=NoDnfCache ;;
		*)
			cand_state=failed
			lemano_emit_error Package "dnf" "dnf check-update failed"
			;;
		esac
		;;
	esac

	{
		printf '%s\n' "$locks" | awk 'NF { print "K\t" $0 }'
		# The listing ends where the obsoleting packages begin.
		printf '%s\n' "$cand" | awk '
			/^Obsoleting Packages/ { exit }
			NF >= 3 && $1 ~ /^[^ \t:]+\.[A-Za-z0-9_]+$/ && $2 ~ /^[0-9]/ { print "U\t" $1 "\t" $2 }'
		printf '%s\n' "$list" | awk '{ print "L\t" $0 }'
	} | awk -v main_arch="$main_arch" -v locks_ok="$locks_ok" -v cand_state="$cand_state" "$lemano_awk"'
		# glob turns a versionlock pattern into a regular expression: "*"
		# matches any text, "?" one character, "[...]" a class.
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
		# locked reports whether a lock names this package, in any of the
		# forms the plugin accepts for a package.
		function locked(name, arch, e, v, r,   i, forms, k) {
			forms[1] = name
			forms[2] = name "." arch
			forms[3] = name "-" v
			forms[4] = name "-" v "-" r
			forms[5] = name "-" e ":" v
			forms[6] = name "-" v "-" r "." arch
			forms[7] = name "-" e ":" v "-" r
			forms[8] = e ":" name "-" v "-" r "." arch
			forms[9] = name "-" e ":" v "-" r "." arch
			for (i = 1; i <= nlocks; i++)
				for (k = 1; k <= 9; k++)
					if (forms[k] ~ lockre[i]) return 1
			return 0
		}
		/^K\t/ { lockre[++nlocks] = glob(substr($0, 3)); next }
		# A version dnf offers, by name.arch; the last line wins.
		/^U\t/ { split(substr($0, 3), u, "\t"); cand[u[1]] = u[2]; next }
		/^L\t/ {
			n = split(substr($0, 3), f, "\t")
			if (n < 6 || f[1] == "") next
			# Imported signing keys are listed by rpm as packages named
			# gpg-pubkey; they are keys, not packages.
			if (f[1] == "gpg-pubkey") next
			id = f[1]
			if (f[2] != "noarch" && f[2] != main_arch && main_arch != "") id = f[1] "." f[2]
			epoch = (f[3] == "(none)" || f[3] == "") ? "" : f[3]
			ver = (epoch == "" ? "" : epoch ":") f[4] "-" f[5]
			if (!(id in count)) order[++nids] = id
			k = ++count[id]
			vers[id, k] = ver
			when[id, k] = f[6] + 0
			arch[id] = f[2]
			pkgname[id] = f[1]
			if (locks_ok && locked(f[1], f[2], (epoch == "" ? "0" : epoch), f[4], f[5])) held[id] = 1
			next
		}
		END {
			for (i = 1; i <= nids; i++) {
				id = order[i]
				n = count[id]
				# Oldest first, by install time.
				for (a = 2; a <= n; a++)
					for (b = a; b > 1 && when[id, b] < when[id, b - 1]; b--) {
						t = vers[id, b]; vers[id, b] = vers[id, b - 1]; vers[id, b - 1] = t
						t = when[id, b]; when[id, b] = when[id, b - 1]; when[id, b - 1] = t
					}
				lemano_o("Package", id, "version", vers[id, n])
				if (n > 1)
					for (a = 1; a <= n; a++) lemano_o("Package", id, "versions." (a - 1), vers[id, a])
				lemano_o("Package", id, "arch", arch[id])
				lemano_o("Package", id, "state", "installed")
				if (locks_ok) lemano_o("Package", id, "held", (id in held) ? "true" : "false")
				lemano_o("Package", id, "unavailable.manual", "NeedsDnf")
				lemano_o("Package", id, "unavailable.origin", "NeedsDnf")
				lemano_o("Package", id, "unavailable.installedWithSystem", "NeedsDnf")
				lemano_o("Package", id, "unavailable.firstInstalled", "NeedsDnf")
				if (cand_state == "ok") {
					k = pkgname[id] "." arch[id]
					if (k in cand) lemano_o("Package", id, "candidate", cand[k])
				} else if (cand_state != "failed") {
					lemano_o("Package", id, "unavailable.candidate", cand_state)
				}
			}
		}
	'
}

if command -v dpkg-query >/dev/null 2>&1; then
	read_debian
elif command -v rpm >/dev/null 2>&1; then
	read_rhel
else
	# Neither dpkg nor rpm: the kind has nothing to read here, which is not
	# a failure.
	lemano_emit_unsupported Package
fi
