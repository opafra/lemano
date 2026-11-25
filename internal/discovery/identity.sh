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

# cpu_limit: the whole processors the lowest CPU quota allows the shell's
# cgroup, rounded up; nothing when no quota is set. The quota of the
# cgroup the shell is in and of each cgroup above it counts: control
# groups v2 keep it in cpu.max ("quota period", or "max"), v1 in
# cpu.cfs_quota_us and cpu.cfs_period_us (-1 for none).
cpu_limit() {
	root=${LEMANO_ROOT:-}
	[ -r "$root/proc/self/cgroup" ] || return 0
	while IFS=: read -r _ ctl dir; do
		while :; do
			if [ -z "$ctl" ]; then
				if [ -r "$root/sys/fs/cgroup$dir/cpu.max" ]; then
					cat "$root/sys/fs/cgroup$dir/cpu.max" 2>/dev/null || :
				fi
			else
				case ",$ctl," in
				*,cpu,*)
					for base in "$root/sys/fs/cgroup/cpu,cpuacct" "$root/sys/fs/cgroup/cpu"; do
						if [ -r "$base$dir/cpu.cfs_quota_us" ] && [ -r "$base$dir/cpu.cfs_period_us" ]; then
							printf '%s %s\n' "$(cat "$base$dir/cpu.cfs_quota_us" 2>/dev/null)" "$(cat "$base$dir/cpu.cfs_period_us" 2>/dev/null)"
							break
						fi
					done
					;;
				esac
			fi
			[ -n "$dir" ] || break
			dir=${dir%/*}
		done
	done <"$root/proc/self/cgroup" | awk '
		$1 ~ /^[0-9]+$/ && $2 ~ /^[0-9]+$/ && $2 > 0 {
			n = int(($1 + $2 - 1) / $2)
			if (n < 1) n = 1
			if (best == "" || n < best) best = n
		}
		END { if (best != "") print best }
	'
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
	for f in os.id os.versionId os.idLike os.prettyName os.versionCodename; do
		fail "$f" "awk not found"
	done
elif [ -r "$osr" ]; then
	fact os.id "$(os_value ID "$osr")"
	fact os.versionId "$(os_value VERSION_ID "$osr")"
	fact os.idLike "$(os_value ID_LIKE "$osr")"
	fact os.prettyName "$(os_value PRETTY_NAME "$osr")"
	fact os.versionCodename "$(os_value VERSION_CODENAME "$osr")"
else
	for f in os.id os.versionId os.idLike os.prettyName os.versionCodename; do
		fail "$f" "cannot read $osr"
	done
fi

if v=$(uname -m 2>/dev/null) && [ -n "$v" ]; then
	fact arch "$v"
else
	fail arch "uname -m failed"
fi

kernel_running=
if v=$(uname -r 2>/dev/null) && [ -n "$v" ]; then
	kernel_running=$v
	fact kernel.running "$v"
else
	fail kernel.running "uname -r failed"
fi

# Installed kernels, in the form uname -r prints, one per line: the
# versioned kernel image packages of dpkg, or rpm's kernel packages.
kernel_installed=
kernel_known=0
if command -v dpkg-query >/dev/null 2>&1; then
	# dpkg-query exits with 1 when a pattern matches no package, which is
	# not a failure here: most hosts have no linux-image-unsigned package.
	rc=0
	v=$(dpkg-query -W -f '${db:Status-Abbrev} ${Package}\n' 'linux-image-[0-9]*' 'linux-image-unsigned-[0-9]*' 2>/dev/null) || rc=$?
	if [ "$rc" -le 1 ]; then
		kernel_installed=$(printf '%s\n' "$v" |
			awk '$1 == "ii" { sub(/^linux-image-(unsigned-)?/, "", $2); print $2 }' | sort -u)
		kernel_known=1
		fact kernel.installed "$kernel_installed"
	else
		fail kernel.installed "dpkg-query failed"
	fi
elif command -v rpm >/dev/null 2>&1; then
	if v=$(rpm -qa --qf '%{NAME} %{VERSION}-%{RELEASE}.%{ARCH}\n' 2>/dev/null); then
		kernel_installed=$(printf '%s\n' "$v" |
			awk '$1 == "kernel" || $1 == "kernel-core" { print $2 }' | sort -u)
		kernel_known=1
		fact kernel.installed "$kernel_installed"
	else
		fail kernel.installed "rpm -qa failed"
	fi
else
	# A host outside the Debian and RHEL families: no package manager
	# this step reads, so no installed kernel is known. That is no
	# failure; the Package kind says the same thing as "not supported on
	# this host", and the pass stays complete.
	fact kernel.installed ""
fi

app_specific bootAppId bootIdRaw boot-id /proc/sys/kernel/random/boot_id

# The first boot (lemano_first_boot in the helper library). Without
# anything that marks it, the fact is not sent and no object is taken for
# part of the system image.
fb=$(lemano_first_boot)
if [ -n "$fb" ]; then
	fact firstBoot "${fb%%	*}"
	fact firstBootSource "${fb#*	}"
fi
unset fb

# The running containers, by what a container engine's command line says
# (read only; images and project names only: no names, IDs, states, times,
# environment or command lines). Without an engine, or when it does not
# answer, nothing is sent.
for ce in docker podman; do
	command -v "$ce" >/dev/null 2>&1 || continue
	ce_images=$(lemano_with_timeout 10 "$ce" ps --format '{{.Image}}' 2>/dev/null </dev/null) || continue
	ce_n=0
	ce_list=
	if [ -n "$ce_images" ]; then
		ce_n=$(printf '%s\n' "$ce_images" | wc -l | tr -d ' ')
		ce_list=$(printf '%s\n' "$ce_images" | sort -u | tr '\n' ',')
		ce_list=${ce_list%,}
	fi
	ce_groups=$(lemano_with_timeout 10 "$ce" ps --format '{{.Label "com.docker.compose.project"}}' 2>/dev/null </dev/null | sort -u | tr '\n' ',')
	ce_groups=${ce_groups#,}
	ce_groups=${ce_groups%,}
	ce_swarm=0
	[ "$(lemano_with_timeout 10 "$ce" info --format '{{.Swarm.LocalNodeState}}' 2>/dev/null </dev/null)" = active ] && ce_swarm=1
	ce_vol=$(lemano_with_timeout 10 "$ce" volume ls -q 2>/dev/null </dev/null | wc -l | tr -d ' ')
	ce_net=$(lemano_with_timeout 10 "$ce" network ls --format '{{.Name}}' 2>/dev/null </dev/null | grep -cvxE 'bridge|host|none|podman|docker_gwbridge|ingress' || :)
	ce_tab=$(printf '\t')
	fact containers "$ce$ce_tab$ce_n$ce_tab$ce_swarm$ce_tab$ce_vol$ce_tab$ce_net$ce_tab$ce_list$ce_tab$ce_groups"
	break
done
unset ce ce_images ce_n ce_list ce_groups ce_swarm ce_vol ce_net ce_tab

up=
if [ -r /proc/uptime ]; then
	read -r up _ </proc/uptime || :
fi
up=${up%%.*}
case $up in
'' | *[!0-9]*) fail uptimeSeconds "cannot read /proc/uptime" ;;
*) fact uptimeSeconds "$up" ;;
esac

# The load average over 1, 5 and 15 minutes, when the kernel gives it.
la1=
la5=
la15=
if [ -r /proc/loadavg ]; then
	read -r la1 la5 la15 _ </proc/loadavg || :
fi
case "$la1 $la5 $la15" in
*[!0-9.\ ]* | '  ' | *' ' | ' '*) ;;
*) fact loadAverage "$la1 $la5 $la15" ;;
esac

# Whether a reboot is pending. Debian's marker file says yes when it is
# there; its absence says nothing, because the file only exists where
# update-notifier-common is installed. The running kernel against the
# newest installed one gives the other answer: yes when a newer kernel is
# installed, no when the running one is the newest. Kernels of another
# flavour do not compete on the Debian family (the part of the name after
# the version: -amd64, -cloud-amd64, -generic); on the RHEL family all
# kernel packages do. When the running kernel is not among the installed
# ones (a container on the host's kernel, a removed package) or sort cannot
# order versions, and there is no marker, the answer is unknown. Nothing
# here writes on the host: needs-restarting belongs to dnf, which does.
reboot=unknown
if [ -e "${LEMANO_ROOT:-}/var/run/reboot-required" ]; then
	reboot=true
elif [ "$kernel_known" = 1 ] && [ -n "$kernel_running" ] && printf '1\n2\n' | sort -V >/dev/null 2>&1; then
	flavour_of() {
		if command -v dpkg-query >/dev/null 2>&1; then
			printf '%s\n' "$1" | sed 's/^[0-9][0-9.]*-[0-9][0-9.]*//'
		else
			printf '\n'
		fi
	}
	running_flavour=$(flavour_of "$kernel_running")
	same=
	while IFS= read -r k; do
		[ -n "$k" ] || continue
		if [ "$(flavour_of "$k")" = "$running_flavour" ]; then
			same="$same$k
"
		fi
	done <<EOF
$kernel_installed
EOF
	case "
$same" in
	*"
$kernel_running
"*)
		newest=$(printf '%s' "$same" | sort -V | tail -n 1)
		if [ "$newest" = "$kernel_running" ]; then
			reboot=false
		else
			reboot=true
		fi
		;;
	esac
fi
fact rebootRequired "$reboot"

# dnf_count: the number of packages lemano_dnf_out lists, one per line as
# "name.arch version repository", up to the section of obsoleting packages.
# shellcheck disable=SC2154 # lemano_dnf_out is set by lemano_dnf_run, in the helper library
dnf_count() {
	printf '%s\n' "$lemano_dnf_out" | awk '
		/^Obsoleting Packages/ { exit }
		NF >= 3 && $1 ~ /^[^ \t:]+\.[A-Za-z0-9_]+$/ && $2 ~ /^[0-9]/ { n++ }
		END { print n + 0 }
	'
}

# dnf_updates: the pending update counts on the RHEL family, from dnf's
# cache. dnf check-update exits with 100 when updates are available and 0
# when there are none. The reasons it cannot count: NeedsDnf, no account to
# run it as; NoDnfCache, no repository metadata (nothing ran a dnf that
# fetches it), never refreshed here since that is a download and a write.
dnf_updates() {
	rc=0
	lemano_dnf_run check-update || rc=$?
	case $rc in
	0 | 100)
		fact updates.pending "$(dnf_count)"
		rc=0
		lemano_dnf_run check-update --security || rc=$?
		case $rc in
		0 | 100) fact updates.security "$(dnf_count)" ;;
		*) fact updates.security unknown ;;
		esac
		;;
	125)
		fact updates.pending NeedsDnf
		fact updates.security NeedsDnf
		;;
	*)
		case $lemano_dnf_out in
		*"no cache for"*)
			fact updates.pending NoDnfCache
			fact updates.security NoDnfCache
			;;
		*)
			fact updates.pending unknown
			fact updates.security unknown
			;;
		esac
		;;
	esac
}

# Pending updates on the Debian family, from apt's local lists only:
# nothing is downloaded. The simulation is an apt-get that changes
# nothing; as root it would still write its planner log, so the log and
# the cache files are turned off. A package counts as a security update
# when the archive that provides its candidate version ends in -security
# (Debian's stable-security, Ubuntu's noble-security and the ESM archives).
# On the RHEL family the counts come from dnf's cache (dnf_updates).
if command -v apt-get >/dev/null 2>&1; then
	if v=$(lemano_apt_run 30 apt-get -s -q -o Dir::Log::Planner= upgrade 2>/dev/null); then
		counts=$(printf '%s\n' "$v" | awk '
			/^Inst / {
				pending++
				p = index($0, " (")
				if (p == 0) next
				rest = substr($0, p + 2)
				sub(/^[^ ]+ /, "", rest)
				sub(/ \[[^]]*\]\)$/, "", rest)
				n = split(rest, rel, ", ")
				for (i = 1; i <= n; i++) {
					if (rel[i] ~ /-security$/) { security++; break }
				}
			}
			END { print pending + 0, security + 0 }
		')
		fact updates.pending "${counts% *}"
		fact updates.security "${counts#* }"
	else
		fact updates.pending unknown
		fact updates.security unknown
	fi
elif command -v dnf >/dev/null 2>&1; then
	dnf_updates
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
	# nproc ignores a CPU quota, which cuts the processors a busy pass gets
	# without hiding any: it is a separate fact, and only when lower.
	l=$(cpu_limit) || l=
	case $l in
	'' | *[!0-9]*) ;;
	*)
		if [ "$l" -lt "$v" ]; then
			fact cpuLimit "$l"
		fi
		;;
	esac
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

# sshd's effective configuration, from sshd -T: whether root may log in,
# and every setting as sshd resolves it from its files and their includes
# (Match blocks are not applied without a connection to match). It needs
# root, because sshd reads the host keys. Every setting is sent as sshd
# prints it; the engine keeps those that hold a command or free text as
# keyed hashes, so that nothing a command line carries is stored and a
# change still shows.
sshd_bin=$(command -v sshd 2>/dev/null) || sshd_bin=
for d in /usr/sbin /sbin; do
	if [ -z "$sshd_bin" ] && [ -x "$d/sshd" ]; then
		sshd_bin=$d/sshd
	fi
done
if [ -z "$sshd_bin" ]; then
	fail ssh.permitRootLogin "sshd not found"
	fail ssh.effective "sshd not found"
elif [ "$(id -u)" -ne 0 ]; then
	fail ssh.permitRootLogin "permission denied"
	fail ssh.effective "permission denied"
elif v=$(lemano_with_timeout 20 "$sshd_bin" -T 2>/dev/null) && [ -n "$v" ]; then
	root_login=$(printf '%s\n' "$v" | awk '$1 == "permitrootlogin" { print $2; exit }')
	if [ -n "$root_login" ]; then
		fact ssh.permitRootLogin "$root_login"
	else
		fail ssh.permitRootLogin "sshd -T did not report permitrootlogin"
	fi
	# When systemd's socket for sshd is active, it owns the listening
	# sockets and sshd only inherits them: the Port and ListenAddress
	# settings sshd -T prints are then not where the server listens. The
	# addresses are those of the socket unit as systemd merged them from its
	# files and drop-ins (a reset by an empty assignment included), and they
	# stand in for sshd's own port and listenaddress settings. A wildcard
	# IPv6 address takes IPv4 only when the socket is not IPv6-only, so that
	# setting is sent as socketbindipv6only. A socket that is enabled but
	# not active is not used: then the service listens by its own
	# configuration, which sshd -T prints.
	sock_listen=
	sock_v6=
	for u in ssh.socket sshd.socket; do
		if [ -z "$sock_listen" ] && systemctl is-active --quiet "$u" 2>/dev/null; then
			sock_show=$(systemctl show -p Listen -p BindIPv6Only "$u" 2>/dev/null) || sock_show=
			sock_listen=$(printf '%s\n' "$sock_show" | awk '
				sub(/^Listen=/, "") && $2 == "(Stream)" && $1 ~ /^(\[[0-9a-fA-F:.]*\]|[0-9.]+):[0-9]+$/ { print $1 }
			')
			sock_v6=$(printf '%s\n' "$sock_show" | awk -F= '$1 == "BindIPv6Only" { print $2; exit }')
		fi
	done
	fact ssh.effective "$(printf '%s\n' "$v" | LEMANO_SOCK_LISTEN="$sock_listen" LEMANO_SOCK_V6="$sock_v6" awk '
		BEGIN {
			n = split(ENVIRON["LEMANO_SOCK_LISTEN"], addrs, "\n")
		}
		NF >= 2 && $1 ~ /^[a-z0-9]+$/ {
			key = $1
			if (n > 0 && (key == "port" || key == "listenaddress")) {
				next
			}
			print key " " substr($0, length(key) + 2)
		}
		END {
			if (n > 0 && ENVIRON["LEMANO_SOCK_V6"] != "") {
				print "socketbindipv6only " ENVIRON["LEMANO_SOCK_V6"]
			}
			for (i = 1; i <= n; i++) {
				port = addrs[i]
				sub(/^.*:/, "", port)
				print "listenaddress " addrs[i]
				if (!(port in seen)) {
					seen[port] = 1
					print "port " port
				}
			}
		}
	')"
else
	fail ssh.permitRootLogin "sshd -T failed"
	fail ssh.effective "sshd -T failed"
fi

# lemano.unfinishedTrials: the trials of a revert that nothing will
# finish: the folder still has its pending marker and no timer is left to
# undo it, as after a reboot during the window; or its undo began and did
# not end (marker failed, or running for more than five minutes). The
# second kind is also named in lemano.failedUndos. Only root can see the
# folder; the facts are sent only when there is such a trial, and nothing
# is changed.
trial_ids=
trial_failed=
if [ "$(id -u)" -eq 0 ] && [ -d /var/lib/lemano/trial ]; then
	for trial_dir in /var/lib/lemano/trial/*/; do
		trial_id=${trial_dir%/}
		trial_id=${trial_id##*/}
		case $trial_id in
		'' | *[!a-z0-9]*) continue ;;
		esac
		if [ -f "${trial_dir}failed" ] || { [ -f "${trial_dir}running" ] && [ -n "$(find "${trial_dir}running" -cmin +5 2>/dev/null)" ]; }; then
			trial_ids="$trial_ids $trial_id"
			trial_failed="$trial_failed $trial_id"
			continue
		fi
		[ -f "${trial_dir}pending" ] || continue
		trial_how=$(cat "${trial_dir}how" 2>/dev/null) || trial_how=
		case $trial_how in
		systemd)
			if systemctl is-active --quiet "lemano-trial-$trial_id.timer" 2>/dev/null; then
				continue
			fi
			;;
		at)
			trial_job=$(cat "${trial_dir}atjob" 2>/dev/null) || trial_job=
			if [ -n "$trial_job" ] && atq 2>/dev/null | awk -v j="$trial_job" '$1 == j { f = 1 } END { exit !f }'; then
				continue
			fi
			;;
		esac
		trial_ids="$trial_ids $trial_id"
	done
fi
if [ -n "$trial_ids" ]; then
	fact lemano.unfinishedTrials "${trial_ids# }"
fi
if [ -n "$trial_failed" ]; then
	fact lemano.failedUndos "${trial_failed# }"
fi
