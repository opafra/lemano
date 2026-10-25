# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The User kind's read step. With LEMANO_OP=discover it prints one object
# per local account in /etc/passwd: its IDs, groups, home and shell, and
# the state of its password.
#
# The password field (in /etc/shadow, or in /etc/passwd when that field is
# not "x") is classified on the host, inside awk, and only the result
# leaves it: locked (the field starts with "!"), hasPassword (what remains
# is a password hash) and emptyPassword (the field is empty). The field
# itself is never printed, never put in an error and never hashed. Only
# root can read /etc/shadow: without it, the three fields are left out and
# one "permission denied" error says why.
#
# Accounts are read from the files, not through the name service, so that
# directory accounts (LDAP, SSSD) and accounts a service manager creates
# while a service runs are not taken for accounts of the host.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error User "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

lemano_need awk || exit 0

root=${LEMANO_ROOT:-}
LEMANO_PASSWD=$root/etc/passwd
LEMANO_SHADOW=$root/etc/shadow
LEMANO_GROUP=$root/etc/group
LEMANO_LOGINDEFS=$root/etc/login.defs
export LEMANO_PASSWD LEMANO_SHADOW LEMANO_GROUP LEMANO_LOGINDEFS

if [ ! -e "$LEMANO_PASSWD" ]; then
	lemano_emit_error User /etc/passwd "file not found"
	exit 0
fi
if [ ! -r "$LEMANO_PASSWD" ]; then
	lemano_emit_denied User /etc/passwd
	exit 0
fi

# The files awk reads, in this order: login.defs, shadow and group when
# they can be read, then the last logins on standard input, then passwd.
set --
if [ -r "$LEMANO_LOGINDEFS" ]; then
	set -- "$@" "$LEMANO_LOGINDEFS"
fi
LEMANO_SHADOW_READ=0
if [ -r "$LEMANO_SHADOW" ]; then
	set -- "$@" "$LEMANO_SHADOW"
	LEMANO_SHADOW_READ=1
elif [ -e "$LEMANO_SHADOW" ]; then
	lemano_emit_denied User /etc/shadow
fi
export LEMANO_SHADOW_READ
if [ -r "$LEMANO_GROUP" ]; then
	set -- "$@" "$LEMANO_GROUP"
elif [ -e "$LEMANO_GROUP" ]; then
	lemano_emit_denied User /etc/group
fi
set -- "$@" - "$LEMANO_PASSWD"

# The last logins, when the host has lastlog. They are volatile, so a
# host without the tool simply shows none.
{
	if command -v lastlog >/dev/null 2>&1; then
		lemano_with_timeout 20 lastlog 2>/dev/null || :
	fi
} | awk "$lemano_awk"'
	BEGIN {
		FS = ":"
		uidmin = 1000
		uidmax = 60000
		split("Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec", m, " ")
		for (i = 1; i <= 12; i++) month[m[i]] = sprintf("%02d", i)
	}

	# hashlike(s): whether s is the output of crypt(3), as opposed to a
	# marker such as "*" that no password matches: the modular form
	# ("$id$..."), the traditional 13 characters, or the extended form
	# ("_" and 19 characters).
	function hashlike(s) {
		if (substr(s, 1, 1) == "$") return length(s) > 3
		if (length(s) == 13 && s ~ /^[.\/0-9A-Za-z]+$/) return 1
		if (length(s) == 20 && s ~ /^_[.\/0-9A-Za-z]+$/) return 1
		return 0
	}
	# classify(field): the state of a password field, as three letters:
	# locked, has a password, empty (each "1" or "0").
	function classify(field,   locked, rest) {
		if (field == "") return "001"
		locked = substr(field, 1, 1) == "!"
		rest = field
		while (substr(rest, 1, 1) == "!") rest = substr(rest, 2)
		return (locked ? "1" : "0") (hashlike(rest) ? "1" : "0") "0"
	}
	function emit_password(name, code) {
		lemano_o("User", name, "locked", substr(code, 1, 1) == "1" ? "true" : "false")
		lemano_o("User", name, "hasPassword", substr(code, 2, 1) == "1" ? "true" : "false")
		lemano_o("User", name, "emptyPassword", substr(code, 3, 1) == "1" ? "true" : "false")
	}

	FILENAME == ENVIRON["LEMANO_LOGINDEFS"] {
		line = $0
		sub(/^[ \t]+/, "", line)
		n = split(line, w, /[ \t]+/)
		if (n >= 2 && w[2] ~ /^[0-9]+$/) {
			if (w[1] == "UID_MIN") uidmin = w[2] + 0
			if (w[1] == "UID_MAX") uidmax = w[2] + 0
		}
		next
	}
	FILENAME == ENVIRON["LEMANO_SHADOW"] {
		# The first entry of a name counts, as for the C library.
		if ($1 != "" && !($1 in pwstate)) pwstate[$1] = classify($2)
		$0 = ""
		next
	}
	FILENAME == ENVIRON["LEMANO_GROUP"] {
		if ($1 == "" || ($1 in groupseen)) next
		groupseen[$1] = 1
		n = split($4, mem, ",")
		for (i = 1; i <= n; i++) {
			if (mem[i] == "") continue
			if ((mem[i], $1) in member) continue
			member[mem[i], $1] = 1
			groups[mem[i]] = groups[mem[i]] "\n" $1
		}
		next
	}
	FILENAME == "-" || FILENAME == "" {
		# lastlog: "name [port] [from] Sat Oct 25 15:54:00 +0000 2026",
		# or "**Never logged in**".
		n = split($0, w, " ")
		if (n >= 7 && w[n] ~ /^[0-9][0-9][0-9][0-9]$/ && w[n-1] ~ /^[+-][0-9][0-9][0-9][0-9]$/ &&
			(w[n-4] in month) && w[n-2] ~ /^[0-9][0-9]:[0-9][0-9]:[0-9][0-9]$/) {
			last[w[1]] = sprintf("%s-%s-%02dT%s%s:%s", w[n], month[w[n-4]], w[n-3], w[n-2],
				substr(w[n-1], 1, 3), substr(w[n-1], 4, 2))
		}
		next
	}
	FILENAME == ENVIRON["LEMANO_PASSWD"] {
		name = $1
		if (name == "" || substr(name, 1, 1) == "#") next
		if (substr(name, 1, 1) == "+" || substr(name, 1, 1) == "-") {
			if (!compat++) lemano_e("User", "/etc/passwd", "entries that refer to the name service (+ or -) are not read")
			next
		}
		if (name in seen) {
			lemano_e("User", name, "listed more than once in /etc/passwd; the first entry is read")
			next
		}
		seen[name] = 1
		if (NF < 7 || $3 !~ /^[0-9]+$/ || $4 !~ /^[0-9]+$/) {
			lemano_e("User", name, "not a valid /etc/passwd entry")
			next
		}
		uid = $3 + 0
		lemano_o("User", name, "uid", $3)
		lemano_o("User", name, "gid", $4)
		lemano_o("User", name, "home", $6)
		lemano_o("User", name, "shell", $7)
		lemano_o("User", name, "system", (uid < uidmin || uid > uidmax) ? "true" : "false")
		if (name in groups) {
			n = split(substr(groups[name], 2), g, "\n")
			# Sort the names (insertion sort; lists are short).
			for (i = 2; i <= n; i++) {
				v = g[i]
				for (j = i - 1; j >= 1 && g[j] > v; j--) g[j + 1] = g[j]
				g[j + 1] = v
			}
			for (i = 1; i <= n; i++) lemano_o("User", name, "groups." (i - 1), g[i])
		}
		if ($2 != "x") {
			emit_password(name, classify($2))
		} else if (name in pwstate) {
			emit_password(name, pwstate[name])
		} else if (ENVIRON["LEMANO_SHADOW_READ"] == "1") {
			lemano_e("User", name, "no entry in /etc/shadow")
		}
		$0 = ""
		if (name in last) lemano_o("User", name, "lastLogin", last[name])
		next
	}
' "$@"
