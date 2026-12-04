# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The evidence step: after a pass found changes, it prints what the host's
# own logs recorded since LEMANO_EVIDENCE_SINCE (seconds since the epoch,
# by the host's clock), for the engine to attribute the changes. It runs
# inside the frame (lemano_text, lemano_emit_denied) and each source is
# sent as text under its name. The engine parses each source and keeps
# only what falls in the period; the logs are cut here by day, to keep
# the transfer small:
#
#   clock             the host's time (seconds since the epoch) and UTC offset
#   apt-history[.1]   /var/log/apt/history.log, whole entries
#   dpkg[.1]          /var/log/dpkg.log
#   dnf-rpm[.1]       /var/log/dnf.rpm.log
#   journal           sudo and sshd messages from the journal, only those
#                     the programs themselves logged (a message another
#                     program sent under their name is not read)
#   journal-sudo      the messages logged under sudo's name, in the
#                     journal's export format with the sender's user ID:
#                     the journal loses the program of a process that
#                     exited before its message was stored, and the
#                     engine keeps such a message only when it names the
#                     user who sent it
#   audit             SYSCALL, CWD and PATH records of auditd's log, only
#                     when auditd runs with rules already loaded; EXECVE and
#                     PROCTITLE records, which hold command lines, never
#                     leave the host
#
# Reading the journal and the audit log needs root: without it each is an
# E record "permission denied". Nothing is written on the host.
# shellcheck disable=SC2154 # LEMANO_* are set before the step
# shellcheck disable=SC2016 # awk programs, not shell

lemano_ev_since=${LEMANO_EVIDENCE_SINCE:-0}
lemano_ev_uid=$(id -u)
lemano_ev_day=$(date -d "@$lemano_ev_since" +%Y-%m-%d 2>/dev/null) || lemano_ev_day=0000-00-00

# The zone's name (Europe/Paris) as /etc/localtime names it, when it is a
# link into a zoneinfo folder: the logs' local times of another season
# have another offset than today's.
lemano_ev_zone=$(readlink -f /etc/localtime 2>/dev/null) || lemano_ev_zone=
case $lemano_ev_zone in
*/zoneinfo/*) lemano_ev_zone=${lemano_ev_zone#*/zoneinfo/} ;;
*) lemano_ev_zone= ;;
esac
printf '%s\n%s\n%s\n' "$(date +%s)" "$(date +%z)" "$lemano_ev_zone" | lemano_text clock

# lemano_ev_log NAME PATH AWK: sends the lines of PATH that AWK keeps, when
# PATH exists. AWK sees the variables day and since.
lemano_ev_log() {
	if [ ! -e "$2" ]; then
		return 0
	fi
	if [ ! -r "$2" ]; then
		lemano_emit_denied attribution "$2"
		return 0
	fi
	lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" awk -v day="$lemano_ev_day" -v since="$lemano_ev_since" "$3" "$2" </dev/null |
		lemano_text "$1"
}

# apt's history: entries begin with "Start-Date: YYYY-MM-DD  HH:MM:SS".
lemano_ev_apt='/^Start-Date: / { keep = (substr($0, 13, 10) >= day) } keep { print }'
# dpkg's and dnf's logs: one line per event, beginning with the date.
lemano_ev_line='substr($0, 1, 10) >= day && $0 ~ /^[0-9][0-9][0-9][0-9]-/ { print }'
for lemano_ev_suffix in "" .1; do
	lemano_ev_log "apt-history$lemano_ev_suffix" "/var/log/apt/history.log$lemano_ev_suffix" "$lemano_ev_apt"
	lemano_ev_log "dpkg$lemano_ev_suffix" "/var/log/dpkg.log$lemano_ev_suffix" "$lemano_ev_line"
	lemano_ev_log "dnf-rpm$lemano_ev_suffix" "/var/log/dnf.rpm.log$lemano_ev_suffix" "$lemano_ev_line"
done

if command -v journalctl >/dev/null 2>&1; then
	if [ "$lemano_ev_uid" -ne 0 ]; then
		# An ordinary user sees only part of the journal, if any.
		lemano_emit_denied attribution journal
	else
		# Only messages of the programs themselves: the identifier of a
		# message is chosen by whoever sends it (logger -t sudo), the
		# process and its executable are set by the journal. The paths are
		# those of the installed programs, which an ordinary user cannot
		# write.
		set --
		for lemano_ev_exe in /usr/bin/sudo /usr/sbin/sudo /usr/lib/cargo/bin/sudo /usr/sbin/sshd \
			/usr/lib/openssh/sshd-session /usr/libexec/openssh/sshd-session /usr/sbin/sshd-session \
			"$(command -v sudo 2>/dev/null)" "$(command -v sshd 2>/dev/null)"; do
			[ -n "$lemano_ev_exe" ] || continue
			lemano_ev_exe=$(readlink -f "$lemano_ev_exe" 2>/dev/null) || continue
			[ -x "$lemano_ev_exe" ] || continue
			set -- "$@" "_EXE=$lemano_ev_exe"
		done
		if [ "$#" -gt 0 ]; then
			# A message just sent may not be stored yet: --sync returns once
			# every message sent before it is. Without it the query still
			# runs.
			lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" journalctl --sync </dev/null >/dev/null 2>&1 || :
			lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" journalctl -q --no-pager -o short-unix \
				--since "@$lemano_ev_since" _COMM=sudo _COMM=sshd _COMM=sshd-session "$@" </dev/null 2>/dev/null |
				lemano_text journal
		fi
		lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" journalctl -q --no-pager -o export \
			--output-fields=_UID,_COMM,_EXE,_SOURCE_REALTIME_TIMESTAMP,MESSAGE \
			--since "@$lemano_ev_since" SYSLOG_IDENTIFIER=sudo </dev/null 2>/dev/null |
			lemano_text journal-sudo
	fi
fi

if command -v auditctl >/dev/null 2>&1; then
	if [ "$lemano_ev_uid" -ne 0 ]; then
		lemano_emit_denied attribution audit
	else
		lemano_ev_rules=$(lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" auditctl -l </dev/null 2>/dev/null) || lemano_ev_rules=
		case $lemano_ev_rules in
		"" | "No rules") ;;
		*)
			lemano_ev_file=$(awk -F '=' '$1 ~ /^[ \t]*log_file[ \t]*$/ { v = $2; gsub(/^[ \t]+|[ \t]+$/, "", v); print v }' /etc/audit/auditd.conf 2>/dev/null)
			lemano_ev_log audit "${lemano_ev_file:-/var/log/audit/audit.log}" '
				/^type=(SYSCALL|CWD|PATH) msg=audit\([0-9]+/ {
					t = $0; sub(/^type=[A-Z]+ msg=audit\(/, "", t); sub(/[.:].*/, "", t)
					if (t + 0 >= since) print
				}'
			;;
		esac
	fi
fi
