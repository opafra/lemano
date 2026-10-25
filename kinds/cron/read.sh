# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The Cron kind's read step. With LEMANO_OP=discover it prints one object
# per scheduled command:
#
#   - every entry of /etc/crontab and of the files in /etc/cron.d (with a
#     user column);
#   - every entry of the users' crontabs in the cron spool, which only
#     root can read: /var/spool/cron/crontabs (Debian's cron) or
#     /var/spool/cron (cronie), one file per user;
#   - every script of /etc/cron.hourly, daily, weekly, monthly and yearly,
#     run by run-parts.
#
# The files are read directly, not through crontab -l -u: no command is
# needed, both implementations are read by the same code, and a crontab
# the user cannot read is told apart from an empty one by the file's
# permissions, not by a tool's message.
#
# Which files count follows the implementation that reads them. Debian's
# cron (recognised by /var/spool/cron/crontabs) takes only names made of
# letters, digits, underscores and hyphens, in /etc/cron.d and in the
# periodic directories. cronie ignores names that start with a dot or a
# hash, end with ~, .rpmsave, .rpmorig or .rpmnew, and its run-parts also
# ignores ,v, .swp and .cfsaved. Both run-parts take only executable files.
#
# An entry is named by its scope (the user, or the path of the file) and
# the SHA-256 of its schedule, user and command, so that the name never
# repeats a command line, which can hold a credential. The engine keeps a
# short keyed hash of that SHA-256 in its place (keyedIdentity), so no
# stored name holds a plain hash of the command either. The same entry
# twice in one file gets #2, #3...
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error Cron "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

root=${LEMANO_ROOT:-}

if [ -d "$root/var/spool/cron/crontabs" ]; then
	flavour=debian
else
	flavour=cronie
fi

# name_ok NAME: whether the implementation reads a file of this name in
# /etc/cron.d.
name_ok() {
	case $flavour in
	debian)
		case $1 in
		'' | *[!A-Za-z0-9_-]*) return 1 ;;
		esac
		;;
	*)
		case $1 in
		'' | .* | '#'* | *'~' | *.rpmsave | *.rpmorig | *.rpmnew) return 1 ;;
		esac
		;;
	esac
	return 0
}

# script_ok NAME: whether run-parts runs a file of this name.
script_ok() {
	case $flavour in
	debian)
		case $1 in
		'' | *[!A-Za-z0-9_-]*) return 1 ;;
		esac
		;;
	*)
		case $1 in
		'' | .* | *'~' | *, | *,v | *.rpmsave | *.rpmorig | *.rpmnew | *.swp | *.cfsaved) return 1 ;;
		esac
		;;
	esac
	return 0
}

# parse_crontab FILE SHOWN SCOPE SOURCE SYSTEM USER: prints the entries of
# one crontab. SYSTEM is 1 when each line has a user column. The values go
# through the environment: awk -v would read backslashes in them as
# escapes.
parse_crontab() {
	LEMANO_FILE=$2 LEMANO_SCOPE=$3 LEMANO_SOURCE=$4 LEMANO_SYSTEM=$5 LEMANO_USER=$6 awk "$lemano_awk"'
		# shq(s): s in single quotes, for a shell command line.
		function shq(s,   out, i) {
			out = ""
			while ((i = index(s, "\047")) > 0) {
				out = out substr(s, 1, i - 1) "\047\\\047\047"
				s = substr(s, i + 1)
			}
			return "\047" out s "\047"
		}
		function digest(s,   cmd, h) {
			cmd = "printf %s " shq(s) " | sha256sum"
			h = ""
			cmd | getline h
			close(cmd)
			return substr(h, 1, 64)
		}
		# fieldok(i, tok): whether tok can be time field number i: numbers,
		# "*", "?", ranges, lists and steps; month and weekday also take
		# their three-letter names.
		function fieldok(i, tok,   parts, n, j, p, names) {
			if (tok !~ /^[0-9A-Za-z*,\/?-]+$/) return 0
			names = (i == 4) ? " jan feb mar apr may jun jul aug sep oct nov dec " : (i == 5) ? " sun mon tue wed thu fri sat " : ""
			n = split(tok, parts, /[,\/-]/)
			for (j = 1; j <= n; j++) {
				p = parts[j]
				if (p ~ /^[0-9]+$/ || p == "*" || p == "?") continue
				if (names != "" && index(names, " " tolower(p) " ")) continue
				return 0
			}
			return 1
		}
		function trim(s) {
			sub(/^[ \t]+/, "", s)
			sub(/[ \t]+$/, "", s)
			return s
		}
		BEGIN {
			file = ENVIRON["LEMANO_FILE"]
			scope = ENVIRON["LEMANO_SCOPE"]
			source = ENVIRON["LEMANO_SOURCE"]
			system_format = ENVIRON["LEMANO_SYSTEM"] == "1"
			owner = ENVIRON["LEMANO_USER"]
			keep = " SHELL PATH MAILTO CRON_TZ HOME LOGNAME "
			specials = " @reboot @yearly @annually @monthly @weekly @daily @midnight @hourly "
		}
		{
			sub(/\r$/, "")
			l = $0
			sub(/^[ \t]+/, "", l)
			if (l == "" || substr(l, 1, 1) == "#") next
			# An environment setting: NAME=value, spaces around it ignored,
			# one pair of quotes around the value removed.
			if (l ~ /^[A-Za-z_][A-Za-z0-9_]*[ \t]*=/) {
				eq = index(l, "=")
				name = trim(substr(l, 1, eq - 1))
				value = trim(substr(l, eq + 1))
				if (value ~ /^".*"$/ || value ~ /^\047.*\047$/) value = substr(value, 2, length(value) - 2)
				if (index(keep, " " name " ")) env[name] = value
				next
			}
			# A leading "-" asks cron not to log the command.
			if (substr(l, 1, 1) == "-") l = substr(l, 2)
			if (substr(l, 1, 1) == "@") {
				n = 1
			} else {
				n = 5
			}
			schedule = ""
			rest = l
			bad = 0
			for (i = 1; i <= n; i++) {
				if (!match(rest, /^[^ \t]+/)) { bad = 1; break }
				tok = substr(rest, 1, RLENGTH)
				rest = substr(rest, RLENGTH + 1)
				sub(/^[ \t]+/, "", rest)
				if (n == 1) {
					if (!index(specials, " " tok " ")) bad = 1
				} else if (!fieldok(i, tok)) {
					bad = 1
				}
				schedule = (schedule == "" ? tok : schedule " " tok)
			}
			who = owner
			if (!bad && system_format) {
				if (!match(rest, /^[^ \t]+/)) {
					bad = 1
				} else {
					who = substr(rest, 1, RLENGTH)
					rest = substr(rest, RLENGTH + 1)
					sub(/^[ \t]+/, "", rest)
					if (who !~ /^[A-Za-z_][A-Za-z0-9_.-]*\$?$/) bad = 1
				}
			}
			command = rest
			sub(/[ \t]+$/, "", command)
			if (bad || command == "") { malformed++; next }
			h = digest(schedule "\t" who "\t" command)
			id = scope "/" h
			dup[id]++
			if (dup[id] > 1) id = id "#" dup[id]
			lemano_o("Cron", id, "source", source)
			lemano_o("Cron", id, "user", who)
			lemano_o("Cron", id, "file", file)
			lemano_o("Cron", id, "schedule", schedule)
			lemano_o("Cron", id, "command", command)
			for (name in env) lemano_o("Cron", id, "env." name, env[name])
		}
		END {
			if (malformed) lemano_e("Cron", file, malformed " line(s) could not be parsed")
		}
	' "$1"
}

# A readable file or a gap: returns 0 when FILE can be read; otherwise
# reports the gap and returns 1.
readable() {
	if [ -r "$1" ]; then
		return 0
	fi
	lemano_emit_denied Cron "$2"
	return 1
}

# A directory the login cannot list holds entries that are not read: a gap,
# never an empty directory. Returns 0 when DIR (from the root) can be
# listed; otherwise reports the gap and returns 1.
listable() {
	if [ -r "$root$1" ] && [ -x "$root$1" ]; then
		return 0
	fi
	lemano_emit_denied Cron "$1"
	return 1
}

# The system crontab and /etc/cron.d.
if [ -f "$root/etc/crontab" ] && readable "$root/etc/crontab" /etc/crontab; then
	parse_crontab "$root/etc/crontab" /etc/crontab /etc/crontab crontab 1 root
fi
if [ -d "$root/etc/cron.d" ] && listable /etc/cron.d; then
	for f in "$root"/etc/cron.d/*; do
		[ -f "$f" ] || continue
		base=${f##*/}
		name_ok "$base" || continue
		shown=${f#"$root"}
		readable "$f" "$shown" || continue
		parse_crontab "$f" "$shown" "$shown" cron.d 1 root
	done
fi

# The users' crontabs. A spool that cannot be listed is one gap for all
# of them.
for dir in /var/spool/cron/crontabs /var/spool/cron; do
	[ -d "$root$dir" ] || continue
	if [ ! -r "$root$dir" ] || [ ! -x "$root$dir" ]; then
		lemano_emit_denied Cron "$dir"
		continue
	fi
	for f in "$root$dir"/*; do
		[ -f "$f" ] || continue
		user=${f##*/}
		case $user in
		tmp.* | *[!A-Za-z0-9_.-]*) continue ;;
		esac
		shown=${f#"$root"}
		readable "$f" "$shown" || continue
		parse_crontab "$f" "$shown" "$user" usercrontab 0 "$user"
	done
done

# The scripts run by run-parts.
for period in hourly daily weekly monthly yearly; do
	[ -d "$root/etc/cron.$period" ] || continue
	listable "/etc/cron.$period" || continue
	for f in "$root/etc/cron.$period"/*; do
		[ -f "$f" ] || continue
		base=${f##*/}
		script_ok "$base" || continue
		[ -x "$f" ] || continue
		shown=${f#"$root"}
		lemano_emit_object Cron "$shown" source periodic user root file "$shown" period "$period" command "$shown"
	done
done
