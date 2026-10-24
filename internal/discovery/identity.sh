# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The identity pass: prints the facts that identify a Linux host as a
# wire version 1 record stream. The engine sends this script on standard
# input to `sh -s`, so nothing is written to the host's disk. It uses only
# POSIX sh and tools found on minimal Debian, Ubuntu and RHEL-family
# systems (coreutils, awk); anything it cannot read becomes an E record,
# never a failed pass.
#
# The engine prepends an assignment of LEMANO_PASS_ID before running it.

set -eu
LC_ALL=C
export LC_ALL

wire_version=1
script_version=0.1.0
# Lemano's application ID for systemd's app-specific IDs. It never changes:
# a host keeps the same Lemano machine ID in every store.
app_id=0f7d9373-9495-4824-be3c-62f987e548b0
pass_id=${LEMANO_PASS_ID:--}

n_f=0
n_e=0

b64() {
	printf '%s' "$1" | base64 | tr -d '\n'
}

now() {
	date -u +%Y-%m-%dT%H:%M:%SZ
}

# fact NAME VALUE
fact() {
	printf 'F\t%s\t%s\n' "$1" "$(b64 "$2")"
	n_f=$((n_f + 1))
}

# fail SCOPE MESSAGE: an E record for a fact. Messages are fixed text, never
# command output, so no value read on the host can leak into them.
fail() {
	printf 'E\tfact\t%s\t%s\n' "$(b64 "$1")" "$(b64 "$2")"
	n_e=$((n_e + 1))
}

# app_specific FACT RAW_FACT SYSTEMD_COMMAND RAW_FILE
#
# systemd's manual asks applications not to use the machine ID or boot ID
# directly but an application-specific ID derived from it. systemd-id128
# derives it on the host (systemd 240 and later; --uuid from 244), so the
# raw ID never leaves the host. Without it, the raw ID is sent under a
# separate fact name and the engine derives the same value at once and
# discards the raw one.
app_specific() {
	if command -v systemd-id128 >/dev/null 2>&1; then
		if v=$(systemd-id128 "$3" -u -a "$app_id" 2>/dev/null) ||
			v=$(systemd-id128 "$3" -a "$app_id" 2>/dev/null); then
			if [ -n "$v" ]; then
				fact "$1" "$v"
				return 0
			fi
		fi
	fi
	if [ -r "$4" ] && v=$(cat "$4" 2>/dev/null) && [ -n "$v" ]; then
		fact "$2" "$v"
		return 0
	fi
	fail "$1" "cannot read $4"
}

# os_value KEY FILE: the value of KEY in an os-release file, unquoted as a
# shell would, without sourcing the file. The last assignment wins.
os_value() {
	awk -v key="$1" '
		index($0, key "=") == 1 {
			v = substr($0, length(key) + 2)
			sub(/[ \t\r]+$/, "", v)
			found = 1
		}
		END {
			if (!found) exit 0
			q = substr(v, 1, 1)
			if (length(v) >= 2 && q == "\047" && substr(v, length(v), 1) == q) {
				v = substr(v, 2, length(v) - 2)
			} else if (length(v) >= 2 && q == "\"" && substr(v, length(v), 1) == q) {
				s = substr(v, 2, length(v) - 2)
				v = ""
				for (i = 1; i <= length(s); i++) {
					c = substr(s, i, 1)
					if (c == "\\" && i < length(s)) {
						i++
						c = substr(s, i, 1)
					}
					v = v c
				}
			}
			printf "%s", v
		}
	' "$2"
}

printf 'H\t%s\t%s\t%s\t%s\n' "$wire_version" "$script_version" "$pass_id" "$(now)"

app_specific machineAppId machineIdRaw machine-id /etc/machine-id

if v=$(uname -n 2>/dev/null) && [ -n "$v" ]; then
	fact hostname "$v"
else
	fail hostname "uname -n failed"
fi

# The os-release standard: use /etc/os-release if it exists, else
# /usr/lib/os-release, never a mix of both.
if [ -e /etc/os-release ]; then
	osr=/etc/os-release
else
	osr=/usr/lib/os-release
fi
if ! command -v awk >/dev/null 2>&1; then
	for f in os.id os.versionId os.idLike os.prettyName; do
		fail "$f" "awk not found"
	done
elif [ -r "$osr" ]; then
	fact os.id "$(os_value ID "$osr")"
	fact os.versionId "$(os_value VERSION_ID "$osr")"
	fact os.idLike "$(os_value ID_LIKE "$osr")"
	fact os.prettyName "$(os_value PRETTY_NAME "$osr")"
else
	for f in os.id os.versionId os.idLike os.prettyName; do
		fail "$f" "cannot read $osr"
	done
fi

if v=$(uname -m 2>/dev/null) && [ -n "$v" ]; then
	fact arch "$v"
else
	fail arch "uname -m failed"
fi

if v=$(uname -r 2>/dev/null) && [ -n "$v" ]; then
	fact kernel.running "$v"
else
	fail kernel.running "uname -r failed"
fi

app_specific bootAppId bootIdRaw boot-id /proc/sys/kernel/random/boot_id

up=
if [ -r /proc/uptime ]; then
	read -r up _ </proc/uptime || :
fi
up=${up%%.*}
case $up in
'' | *[!0-9]*) fail uptimeSeconds "cannot read /proc/uptime" ;;
*) fact uptimeSeconds "$up" ;;
esac

printf 'Z\tE=%d,F=%d,H=1\t%s\n' "$n_e" "$n_f" "$(now)"
