# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The SshAuthorizedKey kind's read step. With LEMANO_OP=discover it prints
# one object per public key that lets someone log in as a local account:
# each key line of each file sshd reads for that account.
#
# The files are the ones sshd uses: for each account in /etc/passwd,
# AuthorizedKeysFile from sshd -T -C user=NAME, so that Match blocks for
# the user or the user's groups apply (blocks that depend on the client's
# address or host name are not evaluated and count as not matching). The
# tokens %%, %h, %u and %U are expanded as sshd expands them, a relative
# path is taken from the home directory, and glob patterns are expanded
# (OpenSSH 10.0 and later read them; earlier versions take the name
# literally, where such a file rarely exists). With AuthorizedKeysCommand
# set, keys can also come from a program, which is not run: the fact
# ssh.effective shows the setting, and the step reports no error for it,
# since it would make every pass of such a host partial.
#
# sshd -T reads the host keys, so the kind needs root.
#
# Each key is identified by the account and its fingerprint (the SHA-256
# form ssh-keygen prints). A key listed twice for one account is reported
# once more for each repetition, with "#2", "#3"... after the fingerprint;
# sshd uses the first. The options and the comment are taken from the line
# itself. The setting of an environment="NAME=value" option stays in the
# list as environment="NAME", and its text NAME=value, unquoted as sshd
# reads it, is sent as a field of its own, in the order of the options.
# The command of a command="..." option is sent the same way and the
# option stays in the list as "command". The engine keeps both fields as
# keyed hashes: such texts can hold credentials.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error SshAuthorizedKey "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

lemano_need sshd ssh-keygen awk || exit 0

if [ "$(id -u)" -ne 0 ]; then
	lemano_emit_denied SshAuthorizedKey ""
	exit 0
fi

root=${LEMANO_ROOT:-}
passwd=$root/etc/passwd
if [ ! -r "$passwd" ]; then
	lemano_emit_error SshAuthorizedKey /etc/passwd "cannot read /etc/passwd"
	exit 0
fi

tab=$(printf '\t')
nl='
'

# expand PATTERN HOME USER UID: PATTERN with sshd's tokens expanded.
expand() {
	LEMANO_P=$1 LEMANO_H=$2 LEMANO_U=$3 LEMANO_I=$4 awk 'BEGIN {
		p = ENVIRON["LEMANO_P"]
		out = ""
		n = length(p)
		for (i = 1; i <= n; i++) {
			c = substr(p, i, 1)
			if (c != "%" || i == n) { out = out c; continue }
			d = substr(p, ++i, 1)
			if (d == "%") out = out "%"
			else if (d == "h") out = out ENVIRON["LEMANO_H"]
			else if (d == "u") out = out ENVIRON["LEMANO_U"]
			else if (d == "U") out = out ENVIRON["LEMANO_I"]
			else out = out "%" d
		}
		print out
	}'
}

# parse FILE SHOWN USER: one P record per key line of FILE, in order:
# P, user, file, line number, key type, key, options and comment in
# base64, the command of a command="..." option as "=" and its base64
# (empty without one), and the texts of the environment options, one to a
# line, in base64. Lines that hold no key give an E record.
parse() {
	LEMANO_SHOWN=$2 LEMANO_USER=$3 awk "$lemano_awk"'
		BEGIN { shown = ENVIRON["LEMANO_SHOWN"]; user = ENVIRON["LEMANO_USER"] }
		function iskeytype(s) {
			return s ~ /^(ssh|ecdsa|sk)-[A-Za-z0-9@.+_-]+$/
		}
		{
			line = $0
			sub(/\r$/, "", line)
			sub(/^[ \t]+/, "", line)
			if (line == "" || substr(line, 1, 1) == "#") next
			opts = ""
			first = line
			sub(/[ \t].*/, "", first)
			if (!iskeytype(first)) {
				# The options run to the first space or tab outside double
				# quotes; a backslash quotes a double quote inside them.
				n = length(line)
				q = 0
				for (i = 1; i <= n; i++) {
					c = substr(line, i, 1)
					if (q && c == "\\" && i < n) { i++; continue }
					if (c == "\"") q = !q
					else if (!q && (c == " " || c == "\t")) break
				}
				opts = substr(line, 1, i - 1)
				line = substr(line, i)
				sub(/^[ \t]+/, "", line)
			}
			type = line
			sub(/[ \t].*/, "", type)
			rest = substr(line, length(type) + 1)
			sub(/^[ \t]+/, "", rest)
			blob = rest
			sub(/[ \t].*/, "", blob)
			comment = substr(rest, length(blob) + 1)
			sub(/^[ \t]+/, "", comment)
			sub(/[ \t]+$/, "", comment)
			if (!iskeytype(type) || blob == "" || blob !~ /^[A-Za-z0-9+\/]+=*$/) {
				lemano_e("SshAuthorizedKey", shown ":" NR, "not a public key line")
				next
			}
			# Split the options at commas outside double quotes.
			list = ""
			command = ""
			envs = ""
			hascommand = 0
			n = length(opts)
			q = 0
			cur = ""
			for (i = 1; i <= n + 1; i++) {
				c = (i <= n) ? substr(opts, i, 1) : ","
				if (q && c == "\\" && i < n) { cur = cur c substr(opts, ++i, 1); continue }
				if (c == "\"") q = !q
				if (c == "," && !q) {
					if (tolower(substr(cur, 1, 13)) == "environment=\"") {
						inner = substr(cur, 14)
						sub(/"$/, "", inner)
						gsub(/\\"/, "\"", inner)
						envs = envs "\n" inner
						eq = index(substr(cur, 14), "=")
						if (eq > 0) cur = substr(cur, 1, 13 + eq - 1) "\""
					}
					# The command of command="..." goes to a field of its
					# own, unquoted as sshd reads it; the option keeps its
					# name and place.
					if (tolower(substr(cur, 1, 9)) == "command=\"") {
						if (!hascommand) {
							command = substr(cur, 10)
							sub(/"$/, "", command)
							gsub(/\\"/, "\"", command)
							hascommand = 1
						}
						cur = "command"
					}
					if (cur != "") list = list "\n" cur
					cur = ""
					continue
				}
				cur = cur c
			}
			printf "P\t%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", lemano_b64(user), lemano_b64(shown), NR, type, blob,
				lemano_b64(substr(list, 2)), lemano_b64(comment), hascommand ? "=" lemano_b64(command) : "", lemano_b64(substr(envs, 2))
		}
	' "$1"
}

ifs_default=$IFS
awk -F : '$1 != "" && $1 !~ /^[#+-]/ && $3 ~ /^[0-9]+$/ && !seen[$1]++ { printf "%s\t%s\t%s\n", $1, $3, $6 }' "$passwd" |
	while IFS="$tab" read -r user uid home; do
		case $user in
		*,* | *=* | *' '*)
			lemano_emit_error SshAuthorizedKey "$user" "a user name sshd -T cannot be asked about"
			continue
			;;
		esac
		if ! cfg=$(lemano_with_timeout 20 sshd -T -C "user=$user" 2>/dev/null); then
			lemano_emit_error SshAuthorizedKey "sshd -T" "sshd -T failed"
			exit 0
		fi
		akf=$(printf '%s\n' "$cfg" | awk '$1 == "authorizedkeysfile" { sub(/^[^ ]+ /, ""); print; exit }')
		[ -n "$akf" ] && [ "$akf" != none ] || continue
		base=${home%/}
		done_files=
		set -f
		for pattern in $akf; do
			p=$(expand "$pattern" "$home" "$user" "$uid")
			case $p in
			/*) ;;
			*) p=$base/$p ;;
			esac
			case $p in
			*'*'* | *'?'* | *'['*)
				matches=$(
					set +f
					IFS=$nl
					for f in $root$p; do printf '%s\n' "$f"; done
				)
				;;
			*) matches=$root$p ;;
			esac
			IFS=$nl
			for f in $matches; do
				IFS=$ifs_default
				[ -e "$f" ] || continue
				shown=${f#"$root"}
				case "$nl$done_files$nl" in
				*"$nl$shown$nl"*) continue ;;
				esac
				done_files=$done_files$nl$shown
				if [ ! -r "$f" ]; then
					lemano_emit_denied SshAuthorizedKey "$shown"
					continue
				fi
				[ -f "$f" ] || continue
				parsed=$(parse "$f" "$shown" "$user")
				[ -n "$parsed" ] || continue
				printf '%s\n' "$parsed"
				# Fingerprints and sizes, one ssh-keygen per file; each key
				# carries its line number as comment to find its line again.
				printf '%s\n' "$parsed" |
					awk -F "$tab" '$1 == "P" { print $5, $6, "L" $4 }' |
					{ lemano_with_timeout 20 ssh-keygen -l -f - 2>/dev/null || :; } |
					LEMANO_USER=$user LEMANO_SHOWN=$shown awk "$lemano_awk"'
						$3 ~ /^L[0-9]+$/ && $1 ~ /^[0-9]+$/ {
							printf "F\t%s\t%s\t%s\t%s\t%s\n", lemano_b64(ENVIRON["LEMANO_USER"]),
								lemano_b64(ENVIRON["LEMANO_SHOWN"]), substr($3, 2), $1, $2
						}
					'
			done
			IFS=$ifs_default
		done
		set +f
	done |
	awk "$lemano_awk"'
		BEGIN {
			FS = "\t"
			chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
			for (i = 1; i <= 64; i++) val[substr(chars, i, 1)] = i - 1
		}
		# d64(s): s decoded from base64.
		function d64(s,   n, i, a, b, c, d, v, out) {
			n = length(s)
			out = ""
			for (i = 1; i + 3 <= n; i += 4) {
				a = val[substr(s, i, 1)]; b = val[substr(s, i + 1, 1)]
				c = substr(s, i + 2, 1); d = substr(s, i + 3, 1)
				v = a * 262144 + b * 4096 + (c == "=" ? 0 : val[c]) * 64 + (d == "=" ? 0 : val[d])
				out = out sprintf("%c", int(v / 65536))
				if (c != "=") out = out sprintf("%c", int(v / 256) % 256)
				if (d != "=") out = out sprintf("%c", v % 256)
			}
			return out
		}
		/^E\t/ { print; next }
		/^F\t/ { bits[$2, $3, $4] = $5; fp[$2, $3, $4] = $6; next }
		/^P\t/ { order[++n] = $0; next }
		END {
			for (i = 1; i <= n; i++) {
				split(order[i], r, "\t")
				user = d64(r[2])
				file = d64(r[3])
				if (!((r[2], r[3], r[4]) in fp)) {
					lemano_e("SshAuthorizedKey", file ":" r[4], "not a valid public key")
					continue
				}
				id = user "/" fp[r[2], r[3], r[4]]
				c = ++count[id]
				if (c > 1) id = id "#" c
				lemano_o("SshAuthorizedKey", id, "type", r[5])
				lemano_o("SshAuthorizedKey", id, "bits", bits[r[2], r[3], r[4]])
				lemano_o("SshAuthorizedKey", id, "key", r[6])
				lemano_o("SshAuthorizedKey", id, "file", file)
				if (r[7] != "") {
					k = split(d64(r[7]), o, "\n")
					for (j = 1; j <= k; j++) lemano_o("SshAuthorizedKey", id, "options." (j - 1), o[j])
				}
				if (r[8] != "") lemano_o("SshAuthorizedKey", id, "comment", d64(r[8]))
				if (r[9] != "") lemano_o("SshAuthorizedKey", id, "command", d64(substr(r[9], 2)))
				if (r[10] != "") {
					k = split(d64(r[10]), o, "\n")
					for (j = 1; j <= k; j++) lemano_o("SshAuthorizedKey", id, "environment." (j - 1), o[j])
				}
			}
		}
	'
