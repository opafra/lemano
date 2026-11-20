# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The Service kind's read step. With LEMANO_OP=discover it prints one
# object per systemd service unit: its state, the unit file and drop-ins
# that define it, the units that start it on demand, the services it is
# ordered after and before, and the settings systemd merged from them.
#
# The units come from two lists, because each misses some: systemctl
# list-units knows the units loaded in memory (instances such as
# getty@tty1 among them), systemctl list-unit-files knows the unit files
# (loaded or not). systemctl show then reads every unit by name, which
# gives the same fields for a unit whether or not it happens to be loaded.
# Templates (getty@) cannot be shown; they keep the state of their file.
#
# Left out: units that are not found (a name some other unit mentions),
# transient units (systemd-run, scopes), aliases (the unit they point to
# is read), per-connection instances of a socket (sshd@3-...), and the
# per-login instances user@ and user-runtime-dir@, which come and go with
# sessions.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error Service "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

# A host that does not run systemd has no services to read: not a failure
# and not a gap. systemd itself tests for a running instance by the
# existence of /run/systemd/system (sd_booted(3)). A missing systemctl
# means the same: this kind reads only what systemd reports.
root=${LEMANO_ROOT:-}
if ! command -v systemctl >/dev/null 2>&1 || [ ! -d "$root/run/systemd/system" ]; then
	lemano_emit_unsupported Service
	exit 0
fi

# systemd is running but would not list its units: that is a failure.
if ! units=$(lemano_with_timeout 30 systemctl list-units --type=service --all --plain --no-legend --no-pager 2>/dev/null); then
	lemano_emit_error Service "systemctl list-units" "systemctl could not list the units"
	exit 0
fi
if ! files=$(lemano_with_timeout 30 systemctl list-unit-files --type=service --no-legend --no-pager 2>/dev/null); then
	files=
	lemano_emit_error Service "systemctl list-unit-files" "systemctl could not list the unit files"
fi

props=Id,LoadState,ActiveState,SubState,UnitFileState,FragmentPath,DropInPaths,TriggeredBy,After,Before,NeedDaemonReload,Restart,Type,User,Transient,NRestarts,ExecMainStartTimestamp

# The names to read, one per line: from list-units "L name load state",
# from list-unit-files "F name state".
names=$(
	{
		printf '%s\n' "$units" | awk 'NF >= 3 { print "L\t" $1 "\t" $2 }'
		printf '%s\n' "$files" | awk 'NF >= 2 { print "F\t" $1 "\t" $2 }'
	} | awk -F '\t' '
		$2 !~ /^[A-Za-z0-9:_.\\@-]+\.service$/ || $2 ~ /^-/ { next }
		# Left out by design: per-login and per-connection instances.
		$2 ~ /^user@/ || $2 ~ /^user-runtime-dir@/ || $2 ~ /@[0-9]+-/ { next }
		$1 == "L" && $3 == "not-found" { next }
		$1 == "F" && ($2 ~ /@\.service$/ || $3 == "alias") { next }
		{ print $2 }
	' | sort -u
)

# show_units UNIT...: prints the properties of the units as systemctl show
# does, a blank line after each block. A failure of one name stops the
# whole call, so a failed batch is read again unit by unit; a unit that
# still fails is printed as a line "!UNIT".
show_units() {
	if out=$(lemano_with_timeout 30 systemctl show --no-pager -p "$props" -- "$@" 2>/dev/null); then
		printf '%s\n\n' "$out"
		return 0
	fi
	for u in "$@"; do
		if out=$(lemano_with_timeout 30 systemctl show --no-pager -p "$props" -- "$u" 2>/dev/null); then
			printf '%s\n\n' "$out"
		else
			printf '!%s\n\n' "$u"
		fi
	done
}

{
	printf '%s\n' "$names" | {
		set --
		n=0
		while IFS= read -r name; do
			[ -n "$name" ] || continue
			set -- "$@" "$name"
			n=$((n + 1))
			if [ "$n" -ge 100 ]; then
				show_units "$@"
				set --
				n=0
			fi
		done
		if [ "$n" -gt 0 ]; then
			show_units "$@"
		fi
	}
} | awk "$lemano_awk"'
	# list(id, field, text, sorted): the space-separated words of text as
	# an array field. The drop-ins keep systemd order, which is the order
	# they apply in; the triggering units are a set, whose order systemd
	# changes after a reload, so they are sorted.
	function list(id, field, text, sorted,   n, parts, i, j, t) {
		n = split(text, parts, " ")
		if (sorted) {
			for (i = 2; i <= n; i++) {
				t = parts[i]
				for (j = i - 1; j >= 1 && parts[j] > t; j--) parts[j + 1] = parts[j]
				parts[j + 1] = t
			}
		}
		for (i = 1; i <= n; i++) lemano_o("Service", id, field "." (i - 1), parts[i])
	}
	# order(name, text, after): keeps the services among the words of text
	# as "first, then" relations; other unit types are not objects.
	function order(name, text, after,   n, parts, i) {
		n = split(text, parts, " ")
		for (i = 1; i <= n; i++) {
			if (parts[i] !~ /\.service$/ || parts[i] == name) continue
			if (after) rel[parts[i], name] = 1
			else rel[name, parts[i]] = 1
		}
	}
	# orders(): prints the after and before of each service, sorted. systemd
	# shows a relation only while the unit declaring it is loaded, so each
	# relation goes to both sides; only services this step prints count.
	function orders(   k, u, a, b) {
		for (k in rel) {
			split(k, u, SUBSEP)
			if (!(u[1] in named) || !(u[2] in named)) continue
			a[u[2]] = a[u[2]] " " u[1]
			b[u[1]] = b[u[1]] " " u[2]
		}
		for (k in a) list(named[k], "after", a[k], 1)
		for (k in b) list(named[k], "before", b[k], 1)
	}
	function flush(   id, name) {
		id = p["Id"]
		if (id ~ /\.service$/ && !(id in seen) && p["LoadState"] != "not-found" && p["Transient"] != "yes") {
			seen[id] = 1
			name = substr(id, 1, length(id) - 8)
			if (p["LoadState"] != "") lemano_o("Service", name, "loadState", p["LoadState"])
			if (p["ActiveState"] != "") lemano_o("Service", name, "activeState", p["ActiveState"])
			if (p["SubState"] != "") lemano_o("Service", name, "subState", p["SubState"])
			if (p["UnitFileState"] != "") lemano_o("Service", name, "unitFileState", p["UnitFileState"])
			if (p["FragmentPath"] != "") lemano_o("Service", name, "fragmentPath", p["FragmentPath"])
			if (p["DropInPaths"] != "") list(name, "dropIns", p["DropInPaths"], 0)
			if (p["TriggeredBy"] != "") list(name, "triggeredBy", p["TriggeredBy"], 1)
			named[id] = name
			order(id, p["After"], 1)
			order(id, p["Before"], 0)
			if (p["NeedDaemonReload"] == "yes") lemano_o("Service", name, "needsDaemonReload", "true")
			if (p["NeedDaemonReload"] == "no") lemano_o("Service", name, "needsDaemonReload", "false")
			if (p["Restart"] != "") lemano_o("Service", name, "restart", p["Restart"])
			if (p["Type"] != "") lemano_o("Service", name, "type", p["Type"])
			if (p["User"] != "") lemano_o("Service", name, "user", p["User"])
			if (p["NRestarts"] ~ /^[0-9]+$/) lemano_o("Service", name, "nRestarts", p["NRestarts"])
			if (p["ExecMainStartTimestamp"] != "") lemano_o("Service", name, "execMainStartTimestamp", p["ExecMainStartTimestamp"])
		}
		delete p
	}
	/^!/ { lemano_e("Service", substr($0, 2), "systemctl show could not read the unit"); next }
	/^$/ { flush(); next }
	{
		eq = index($0, "=")
		if (eq > 1) p[substr($0, 1, eq - 1)] = substr($0, eq + 1)
	}
	END { flush(); orders() }
'

# Templates keep the state of their unit file.
printf '%s\n' "$files" | awk "$lemano_awk"'
	NF >= 2 && $1 ~ /^[A-Za-z0-9:_.\\@-]+@\.service$/ && $1 !~ /^-/ && $2 != "alias" {
		lemano_o("Service", substr($1, 1, length($1) - 8), "unitFileState", $2)
	}
'
