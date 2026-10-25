# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The facts step of the discovery script: prints the facts that describe
# a Linux host as F records. It runs like a kind's step, under the
# per-command time limit with set -eu and LC_ALL=C, after the helper
# library. It uses only POSIX sh and tools found on minimal Debian, Ubuntu
# and RHEL-family systems; anything it cannot read becomes an E record,
# never a failed pass.

# Lemano's application ID for systemd's app-specific IDs. It never changes:
# a host keeps the same Lemano machine ID in every store.
app_id=0f7d9373-9495-4824-be3c-62f987e548b0

# fact NAME VALUE
fact() {
	printf 'F\t%s\t%s\n' "$1" "$(lemano_b64 "$2")"
}

# fail SCOPE MESSAGE: an E record for a fact. Messages are fixed text, never
# command output, so no value read on the host can leak into them.
fail() {
	lemano_emit_error fact "$1" "$2"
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

# Installed kernels, in the form uname -r prints, one per line: the
# versioned kernel image packages of dpkg, or rpm's kernel packages.
if command -v dpkg-query >/dev/null 2>&1; then
	if v=$(dpkg-query -W -f '${db:Status-Abbrev} ${Package}\n' 'linux-image-[0-9]*' 2>/dev/null |
		awk '$1 == "ii" { sub(/^linux-image-/, "", $2); print $2 }' | sort -u); then
		fact kernel.installed "$v"
	else
		fail kernel.installed "dpkg-query failed"
	fi
elif command -v rpm >/dev/null 2>&1; then
	if v=$(rpm -qa --qf '%{NAME} %{VERSION}-%{RELEASE}.%{ARCH}\n' 2>/dev/null |
		awk '$1 == "kernel" || $1 == "kernel-core" { print $2 }' | sort -u); then
		fact kernel.installed "$v"
	else
		fail kernel.installed "rpm -qa failed"
	fi
else
	fail kernel.installed "no package manager found (dpkg or rpm)"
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

# Whether a reboot is pending: Debian's marker file, or the RHEL family's
# needs-restarting (dnf-utils), which exits 1 when one is. Without either
# tool the answer is unknown, which is not an error.
if command -v dpkg-query >/dev/null 2>&1; then
	if [ -e /var/run/reboot-required ]; then
		fact rebootRequired true
	else
		fact rebootRequired false
	fi
elif command -v needs-restarting >/dev/null 2>&1; then
	rc=0
	lemano_with_timeout 20 needs-restarting -r >/dev/null 2>&1 || rc=$?
	case $rc in
	0) fact rebootRequired false ;;
	1) fact rebootRequired true ;;
	*) fact rebootRequired unknown ;;
	esac
else
	fact rebootRequired unknown
fi

# Pending updates, from the package manager's local cache only: nothing is
# downloaded. Without a cache the counts are unknown.
if command -v apt-get >/dev/null 2>&1; then
	if v=$(lemano_with_timeout 30 apt-get -s -q upgrade 2>/dev/null); then
		fact updates.pending "$(printf '%s\n' "$v" | awk '/^Inst /' | wc -l | tr -d ' ')"
		fact updates.security "$(printf '%s\n' "$v" | awk '/^Inst / && /-security/' | wc -l | tr -d ' ')"
	else
		fact updates.pending unknown
		fact updates.security unknown
	fi
elif command -v dnf >/dev/null 2>&1; then
	rc=0
	v=$(lemano_with_timeout 30 dnf -q -C check-update 2>/dev/null) || rc=$?
	case $rc in
	0 | 100)
		fact updates.pending "$(printf '%s\n' "$v" | awk 'NF == 3 && $1 ~ /\./ { n++ } /^Obsoleting/ { exit } END { print n + 0 }')"
		if s=$(lemano_with_timeout 30 dnf -q -C updateinfo list --security 2>/dev/null); then
			fact updates.security "$(printf '%s\n' "$s" | awk 'NF >= 3 { print $3 }' | sort -u | wc -l | tr -d ' ')"
		else
			fact updates.security unknown
		fi
		;;
	*)
		fact updates.pending unknown
		fact updates.security unknown
		;;
	esac
else
	fact updates.pending unknown
	fact updates.security unknown
fi

if command -v systemd-detect-virt >/dev/null 2>&1; then
	v=$(systemd-detect-virt 2>/dev/null) || :
	if [ -n "$v" ]; then
		fact virtualization "$v"
	else
		fail virtualization "systemd-detect-virt failed"
	fi
else
	fail virtualization "systemd-detect-virt not found"
fi

if v=$(nproc 2>/dev/null) && [ -n "$v" ]; then
	fact cpus "$v"
else
	fail cpus "nproc failed"
fi

v=
if [ -r /proc/meminfo ]; then
	v=$(awk '$1 == "MemTotal:" && $3 == "kB" { printf "%.0f", $2 * 1024 }' /proc/meminfo)
fi
case $v in
'' | *[!0-9]*) fail memoryBytes "cannot read /proc/meminfo" ;;
*) fact memoryBytes "$v" ;;
esac

# Whether root may log in over SSH, from sshd's effective configuration.
# sshd -T reads the host keys, so it needs root.
sshd_bin=$(command -v sshd 2>/dev/null) || sshd_bin=
for d in /usr/sbin /sbin; do
	if [ -z "$sshd_bin" ] && [ -x "$d/sshd" ]; then
		sshd_bin=$d/sshd
	fi
done
if [ -z "$sshd_bin" ]; then
	fail ssh.permitRootLogin "sshd not found"
elif [ "$(id -u)" -ne 0 ]; then
	fail ssh.permitRootLogin "permission denied"
elif v=$(lemano_with_timeout 20 "$sshd_bin" -T 2>/dev/null | awk '$1 == "permitrootlogin" { print $2; exit }') && [ -n "$v" ]; then
	fact ssh.permitRootLogin "$v"
else
	fail ssh.permitRootLogin "sshd -T failed"
fi
