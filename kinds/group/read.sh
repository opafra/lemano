# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The Group kind's read step. With LEMANO_OP=discover it prints one object
# per local group in /etc/group: its ID, whether the ID is outside the
# range of ordinary groups (GID_MIN to GID_MAX in /etc/login.defs, 1000 to
# 60000 when the file does not set them) and the accounts it lists as
# members.
#
# Groups are read from the file, not through the name service, so that
# directory groups (LDAP, SSSD) are not taken for groups of the host. The
# group password field and /etc/gshadow are not read.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error Group "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

lemano_need awk || exit 0

group=${LEMANO_ROOT:-}/etc/group
if [ ! -e "$group" ]; then
	lemano_emit_error Group /etc/group "file not found"
	exit 0
fi
if [ ! -r "$group" ]; then
	lemano_emit_denied Group /etc/group
	exit 0
fi

LEMANO_LOGINDEFS=${LEMANO_ROOT:-}/etc/login.defs
export LEMANO_LOGINDEFS
if [ -r "$LEMANO_LOGINDEFS" ]; then
	set -- "$LEMANO_LOGINDEFS" "$group"
else
	set -- "$group"
fi

awk "$lemano_awk"'
	BEGIN { FS = ":"; gidmin = 1000; gidmax = 60000 }
	FILENAME == ENVIRON["LEMANO_LOGINDEFS"] {
		line = $0
		sub(/^[ \t]+/, "", line)
		n = split(line, w, /[ \t]+/)
		if (n >= 2 && w[2] ~ /^[0-9]+$/) {
			if (w[1] == "GID_MIN") gidmin = w[2] + 0
			if (w[1] == "GID_MAX") gidmax = w[2] + 0
		}
		next
	}
	{
		name = $1
		if (name == "" || substr(name, 1, 1) == "#") next
		if (substr(name, 1, 1) == "+" || substr(name, 1, 1) == "-") {
			if (!compat++) lemano_e("Group", "/etc/group", "entries that refer to the name service (+ or -) are not read")
			next
		}
		if (name in seen) {
			lemano_e("Group", name, "listed more than once in /etc/group; the first entry is read")
			next
		}
		seen[name] = 1
		if (NF < 4 || $3 !~ /^[0-9]+$/) {
			lemano_e("Group", name, "not a valid /etc/group entry")
			next
		}
		lemano_o("Group", name, "gid", $3)
		lemano_o("Group", name, "system", ($3 + 0 < gidmin || $3 + 0 > gidmax) ? "true" : "false")
		n = split($4, m, ",")
		k = 0
		split("", once)
		for (i = 1; i <= n; i++) {
			if (m[i] == "" || (m[i] in once)) continue
			once[m[i]] = 1
			mem[++k] = m[i]
		}
		# Sort the names (insertion sort; lists are short).
		for (i = 2; i <= k; i++) {
			v = mem[i]
			for (j = i - 1; j >= 1 && mem[j] > v; j--) mem[j + 1] = mem[j]
			mem[j + 1] = v
		}
		for (i = 1; i <= k; i++) lemano_o("Group", name, "members." (i - 1), mem[i])
	}
' "$@"
