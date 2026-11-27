# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The Sysctl kind's read step. With LEMANO_OP=discover it prints one
# object per kernel parameter: its live value (sysctl -a) and the value
# the configuration files set at boot, with the files that set it.
#
# The files are read in the order sysctl --system and systemd-sysctl
# apply them: every *.conf in /etc/sysctl.d, /run/sysctl.d,
# /usr/local/lib/sysctl.d, /usr/lib/sysctl.d and /lib/sysctl.d, sorted by
# file name, a name in an earlier directory hiding the same name in a
# later one; then /etc/sysctl.conf. The last value set wins. A file that
# is a link to one already read (Debian's 99-sysctl.conf links to
# /etc/sysctl.conf) is read once, under its real path.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error Sysctl "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

lemano_need sysctl || exit 0

# Live values. Errors (keys the login user may not read) come on standard
# error, which is merged and told apart by its "sysctl: " prefix.
if ! sysctl_live=$(lemano_with_timeout 30 sysctl -a 2>&1); then
	case $sysctl_live in
	'')
		lemano_emit_error Sysctl "sysctl -a" "sysctl -a failed"
		exit 0
		;;
	esac
fi

# The persisted files, one per line, in the order they apply. Paths are
# read under LEMANO_ROOT, which is empty on a host and points to a test
# tree in the kind's tests.
root=${LEMANO_ROOT:-}
tab=$(printf '\t')
sysctl_files=$(
	for d in /etc/sysctl.d /run/sysctl.d /usr/local/lib/sysctl.d /usr/lib/sysctl.d /lib/sysctl.d; do
		for f in "$root$d"/*.conf; do
			[ -e "$f" ] || continue
			printf '%s\t%s\n' "${f##*/}" "$f"
		done
	done | awk -F "$tab" '!seen[$1]++' | sort -t "$tab" -k 1,1 | cut -f 2
	if [ -e "$root/etc/sysctl.conf" ]; then
		printf '%s\n' "$root/etc/sysctl.conf"
	fi
)

# A parameter whose file shows the overflow owner belongs to the host's
# kernel, outside this user namespace: it is not a privilege gap.
overflow_uid=$(cat "$root/proc/sys/kernel/overflowuid" 2>/dev/null) || overflow_uid=
host_kernel=
if [ -n "$overflow_uid" ]; then
	host_kernel=$(
		printf '%s\n' "$sysctl_live" |
			sed -n "s/^sysctl: permission denied on key '\(.*\)'\$/\1/p" |
			while IFS= read -r key; do
				# The key's dots are the path's slashes, and its slashes dots.
				path=$(printf '%s' "$key" | tr './' '/.')
				owner=$(stat -L -c %u "$root/proc/sys/$path" 2>/dev/null) || continue
				if [ "$owner" = "$overflow_uid" ]; then
					printf '%s\n' "$key"
				fi
			done
	)
fi

{
	seen_paths=
	printf '%s\n' "$sysctl_files" | while IFS= read -r f; do
		[ -n "$f" ] || continue
		real=$(readlink -f -- "$f" 2>/dev/null) || real=$f
		case "
$seen_paths
" in
		*"
$real
"*) continue ;;
		esac
		seen_paths="$seen_paths
$real"
		shown=${real#"$root"}
		if [ ! -r "$real" ]; then
			lemano_emit_denied Sysctl "$shown"
			continue
		fi
		# One line per setting: P, the file, the key, the value. The path
		# goes through the environment: awk -v would read backslashes in it
		# as escapes.
		LEMANO_FILE=$shown awk '
			BEGIN { file = ENVIRON["LEMANO_FILE"] }
			{
				sub(/\r$/, "")
				line = $0
				sub(/^[ \t]+/, "", line)
				if (line == "" || substr(line, 1, 1) == "#" || substr(line, 1, 1) == ";") next
				if (substr(line, 1, 1) == "-") line = substr(line, 2)
				eq = index(line, "=")
				if (eq == 0) next
				key = substr(line, 1, eq - 1)
				value = substr(line, eq + 1)
				sub(/[ \t]+$/, "", key)
				sub(/^[ \t]+/, "", value)
				sub(/[ \t]+$/, "", value)
				if (key == "") next
				# A key whose first separator is "/" uses "/" between its
				# parts; "." inside a part is then literal and is written
				# "/" in the dotted form sysctl -a prints.
				s = index(key, "/")
				d = index(key, ".")
				if (s > 0 && (d == 0 || s < d)) {
					gsub(/\./, "\001", key)
					gsub(/\//, ".", key)
					gsub(/\001/, "/", key)
				}
				printf "P\t%s\t%s\t%s\n", file, key, value
			}
		' "$real"
	done
	if [ -n "$host_kernel" ]; then
		printf '%s\n' "$host_kernel" | awk '{ print "H\t" $0 }'
	fi
	printf '%s\n' "$sysctl_live" | awk '{ print "L\t" $0 }'
} | awk "$lemano_awk"'
	# Parameters that are counters, identifiers or status rather than
	# settings: their values change on every read or with the hardware
	# (dev.cdrom.info lists the drives), and kernel.random.boot_id and
	# net.ipv4.tcp_fastopen_key must never leave the host.
	function excluded(key) {
		return key == "kernel.random.boot_id" || key == "kernel.random.uuid" ||
			key == "dev.cdrom.info" ||
			key == "kernel.random.entropy_avail" || key == "kernel.ns_last_pid" ||
			key == "kernel.pty.nr" || key == "net.ipv4.tcp_fastopen_key" ||
			key == "net.netfilter.nf_conntrack_count" ||
			key == "fs.dentry-state" || key == "fs.file-nr" || key == "fs.inode-nr" ||
			key == "fs.inode-state" || key == "fs.aio-nr" || key ~ /^fs\.quota\./
	}
	# The kernel computes these from the memory it finds at boot and again
	# when memory is added or removed: a live value no file sets is not a
	# setting, and moves with the memory, not with a change on the host.
	function computed(key) {
		return key == "vm.user_reserve_kbytes" || key == "vm.admin_reserve_kbytes"
	}
	function rest(s, n,   i) {
		# The text after the first n tab-separated fields.
		for (i = 0; i < n; i++) s = substr(s, index(s, "\t") + 1)
		return s
	}
	/^P\t/ {
		line = rest($0, 1)
		file = substr(line, 1, index(line, "\t") - 1)
		line = rest(line, 1)
		key = substr(line, 1, index(line, "\t") - 1)
		value = rest(line, 1)
		if (excluded(key)) next
		if (!(key in nsrc)) order[++nkeys] = key
		n = ++nsrc[key]
		srcfile[key, n] = file
		srcval[key, n] = value
		next
	}
	/^H\t/ {
		hostkernel[rest($0, 1)] = 1
		next
	}
	/^L\t/ {
		line = rest($0, 1)
		if (substr(line, 1, 8) == "sysctl: ") {
			if (line ~ /permission denied/) {
				key = line
				if (sub(/^sysctl: permission denied on key \047/, "", key) && sub(/\047$/, "", key) && (key in hostkernel)) {
					lemano_e("Sysctl", key, "not readable in a user namespace: owned by the host kernel")
					next
				}
				denied++
			} else failed++
			next
		}
		eq = index(line, " = ")
		if (eq == 0) {
			# "key =" with an empty value.
			if (substr(line, length(line) - 1) == " =") { key = substr(line, 1, length(line) - 2); value = "" }
			else next
		} else {
			key = substr(line, 1, eq - 1)
			value = substr(line, eq + 3)
		}
		if (excluded(key)) next
		if (key in live) {
			# A value of several lines comes as several lines with the same key.
			live[key] = live[key] "\n" value
			next
		}
		if (!(key in nsrc)) order[++nkeys] = key
		live[key] = value
		next
	}
	END {
		for (i = 1; i <= nkeys; i++) {
			key = order[i]
			n = nsrc[key] + 0
			if (key in live && (n > 0 || !computed(key))) lemano_o("Sysctl", key, "live", live[key])
			if (n > 0) {
				lemano_o("Sysctl", key, "persisted", srcval[key, n])
				lemano_o("Sysctl", key, "source", srcfile[key, n])
				for (j = 1; j <= n; j++) {
					lemano_o("Sysctl", key, "sources." (j - 1) ".file", srcfile[key, j])
					lemano_o("Sysctl", key, "sources." (j - 1) ".value", srcval[key, j])
				}
			}
		}
		if (denied) lemano_e("Sysctl", "sysctl -a", denied " parameter(s) could not be read: permission denied")
		if (failed) lemano_e("Sysctl", "sysctl -a", failed " parameter(s) could not be read")
	}
'
