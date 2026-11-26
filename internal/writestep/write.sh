# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The write step: the only script of Lemano that changes a host. The engine
# sends it as one script on the session's standard input, made of a few
# assignments (the trial folder, the folder whose existence says systemd runs
# as init, the folder of persistent units, the helper library in lemano_lib,
# the file helpers of writefile.sh in lemano_wlib, the undo script in
# lemano_undo_body), this
# file, a function lemano_w_records that
# prints the requests, and a last line that calls lemano_w_main,
# lemano_w_confirm or lemano_w_undo:
#
#   lemano_w_records() {
#   	printf '%s\n' 'T<TAB>3f9c...<TAB>600'
#   	printf '%s\n' 'W<TAB>L2V0Yy9o...<TAB>0644<TAB>root<TAB>root<TAB>...'
#   }
#   lemano_w_main
#
# The requests are printed by a function and read from a pipe, so that they
# are the step's standard input and never part of a command line, and so
# that the step can read them twice: once to prepare a trial, once to apply.
#
# Requests, one per line, fields separated by a tab. Free text (a path, a
# value, a file's content) is base64; an empty field is written "-".
#
#   T ID SECONDS                      arm a trial before anything is written
#   W PATH MODE OWNER GROUP EXPECT VALIDATOR SHA CONTENT
#                                     write a file; EXPECT is the SHA-256 the
#                                     file must have now or "absent"; VALIDATOR
#                                     is "sshd", "sudoers" or "-"; SHA is the
#                                     SHA-256 of CONTENT, which the file
#                                     written must have
#   D PATH EXPECT                     delete a file that has this SHA-256
#   S KEY VALUE                       sysctl -w KEY=VALUE
#   R UNIT [PORT [ADDRESS]]           systemctl reload UNIT, once something
#                                     was changed (ufw.service: ufw reload,
#                                     as its unit has no reload action)
#
# Answers on standard output, one per request, in the order of the requests
# (T first), between a header and a footer:
#
#   H write 1 SCRIPT_VERSION          first line
#   A OP SUBJECT STATUS SHA REASON    OP is T, W, D, S, R (C and U for the two
#                                     other entry points); SUBJECT the path
#                                     in base64 for W and D, else the
#                                     trial ID, key or unit; STATUS applied,
#                                     skipped or failed; SHA the new SHA-256
#                                     for an applied W; REASON fixed text in
#                                     base64, or a note on an applied one
#   E MESSAGE                         the requests were refused before any
#                                     change (MESSAGE in base64)
#   Z N                               last line; N answers were printed
#
# A fixed text, never content read on the host, is the only free text: a
# secret cannot reach an answer. Nothing but the paths named, the sysctl
# keys named and the trial folder is written.
#
# The step is not run with set -e: every failure is looked at.
# shellcheck disable=SC2154 # lemano_lib, lemano_wlib, lemano_undo_body, lemano_trial_dir, lemano_systemd_dir and lemano_unit_dir are set before this file

set -u

# The reasons of a reload that found the SSH server not listening where the
# target connects (the engine reads them by these texts).
lemano_listen_lost='the SSH server does not listen on the target port after the restart; no trial is armed to undo it'
lemano_listen_undone='the SSH server did not listen on the target port after the restart; the host undid the trial at once'
lemano_listen_undo_failed='the SSH server did not listen on the target port after the restart; the undo of the trial failed and its timer was stopped'
LC_ALL=C
export LC_ALL
# A login user's PATH often lacks the sbin directories, where sshd, sysctl
# and visudo live.
PATH=${PATH:-/usr/bin:/bin}:/usr/local/sbin:/usr/sbin:/sbin
export PATH
umask 077

eval "$lemano_lib"
eval "$lemano_wlib"

lemano_tab=$(printf '\t')

# lemano_w_text TEXT: TEXT in base64, or "-" when it is empty.
lemano_w_text() {
	if [ -z "$1" ]; then
		printf '%s' -
	else
		lemano_b64 "$1"
	fi
}

# lemano_w_answer OP SUBJECT STATUS SHA REASON [UNDO_IN]: prints one answer.
# The answer to a trial armed with at carries UNDO_IN, the seconds from now
# until the job runs.
lemano_w_answer() {
	printf 'A\t%s\t%s\t%s\t%s\t%s' "$1" "$2" "$3" "${4:--}" "$(lemano_w_text "$5")"
	if [ -n "${6:-}" ]; then
		printf '\t%s' "$6"
	fi
	printf '\n'
}

# lemano_w_decode B64: decodes into lemano_w_value; returns 1 on bad input.
lemano_w_decode() {
	case $1 in
	*[!A-Za-z0-9+/=]*) return 1 ;;
	esac
	lemano_w_value=$(printf '%s' "$1" | base64 -d && printf x) || return 1
	lemano_w_value=${lemano_w_value%x}
}

# lemano_w_path B64: decodes a path into lemano_w_value; returns 1 unless it
# is an absolute path without control characters.
lemano_w_path() {
	lemano_w_decode "$1" || return 1
	case $lemano_w_value in
	/?*) ;;
	*) return 1 ;;
	esac
	case $lemano_w_value in
	*[[:cntrl:]]*) return 1 ;;
	esac
	return 0
}

# lemano_w_unit UNIT: returns 0 when UNIT is the name of a service unit.
lemano_w_unit() {
	case $1 in
	-* | *[!A-Za-z0-9_.@:-]*) return 1 ;;
	?*.service) return 0 ;;
	esac
	return 1
}

# lemano_w_key KEY: returns 0 when KEY is a sysctl key.
lemano_w_key() {
	case $1 in
	'' | -* | .* | *[!A-Za-z0-9_./-]*) return 1 ;;
	esac
	return 0
}

# lemano_w_id ID: returns 0 when ID is a trial ID: 8 to 32 lower-case letters
# and digits.
lemano_w_id() {
	case $1 in
	*[!a-z0-9]*) return 1 ;;
	esac
	[ "${#1}" -ge 8 ] && [ "${#1}" -le 32 ]
}

# lemano_w_nonneg N: returns 0 when N is a number of 1 to 5 digits.
lemano_w_nonneg() {
	case $1 in
	'' | *[!0-9]*) return 1 ;;
	esac
	[ "${#1}" -le 5 ]
}

# lemano_w_check: reads the requests and refuses them all, with an E record,
# when one is malformed. It returns 1 then.
lemano_w_check() {
	lemano_wc_bad=
	lemano_wc_n=0
	lemano_wc_trials=0
	while IFS=$lemano_tab read -r lemano_wc_op lemano_wc_1 lemano_wc_2 lemano_wc_3 lemano_wc_4 lemano_wc_5 lemano_wc_6 lemano_wc_7 lemano_wc_8 lemano_wc_9; do
		lemano_wc_n=$((lemano_wc_n + 1))
		case $lemano_wc_op in
		T)
			lemano_wc_trials=$((lemano_wc_trials + 1))
			[ "$lemano_wc_n" -eq 1 ] && lemano_w_id "$lemano_wc_1" && lemano_w_nonneg "$lemano_wc_2" &&
				[ "$lemano_wc_2" -ge 1 ] && [ "$lemano_wc_2" -le 3600 ] && [ -z "$lemano_wc_3" ] || lemano_wc_bad="malformed trial request"
			;;
		W)
			lemano_w_path "$lemano_wc_1" && lemano_wf_token mode "$lemano_wc_2" &&
				lemano_wf_token name "$lemano_wc_3" && lemano_wf_token name "$lemano_wc_4" &&
				{ [ "$lemano_wc_5" = absent ] || lemano_wf_token sha "$lemano_wc_5"; } &&
				case $lemano_wc_6 in - | sshd | sudoers) true ;; *) false ;; esac &&
				lemano_wf_token sha "$lemano_wc_7" &&
				case $lemano_wc_8 in '' | *[!A-Za-z0-9+/=-]*) false ;; *) true ;; esac &&
				[ -z "$lemano_wc_9" ] || lemano_wc_bad="malformed write request"
			;;
		D)
			lemano_w_path "$lemano_wc_1" && lemano_wf_token sha "$lemano_wc_2" && [ -z "$lemano_wc_3" ] || lemano_wc_bad="malformed delete request"
			;;
		S)
			lemano_w_key "$lemano_wc_1" && lemano_w_decode "$lemano_wc_2" && [ -z "$lemano_wc_3" ] || lemano_wc_bad="malformed sysctl request"
			case $lemano_w_value in
			*'
'*) lemano_wc_bad="malformed sysctl request" ;;
			esac
			;;
		R)
			lemano_w_unit "$lemano_wc_1" && lemano_w_listen_fields "$lemano_wc_2" "$lemano_wc_3" && [ -z "$lemano_wc_4" ] || lemano_wc_bad="malformed reload request"
			;;
		*) lemano_wc_bad="unknown request" ;;
		esac
		[ -z "$lemano_wc_bad" ] || break
	done
	if [ -z "$lemano_wc_bad" ] && [ "$lemano_wc_trials" -gt 1 ]; then
		lemano_wc_bad="more than one trial request"
	fi
	if [ -n "$lemano_wc_bad" ]; then
		printf 'E\t%s\n' "$(lemano_b64 "$lemano_wc_bad")"
		return 1
	fi
	return 0
}

# lemano_w_trial_fail ID REASON: answers that the trial could not be armed
# and removes what was made of it.
lemano_w_trial_fail() {
	lemano_w_answer T "$1" failed "" "$2"
	lemano_wf_boot_unit_remove "$1" || :
	[ -d "$lemano_trial_dir/$1" ] && rm -rf -- "${lemano_trial_dir:?}/$1"
	lemano_w_trial_tidy
	return 1
}

# lemano_w_trial_tidy: removes the trial folder and the folder above it when
# they are empty.
lemano_w_trial_tidy() {
	if [ -d "$lemano_trial_dir" ] && [ -z "$(ls -A "$lemano_trial_dir")" ]; then
		rmdir -- "$lemano_trial_dir"
		lemano_wt_parent=${lemano_trial_dir%/*}
		case $lemano_wt_parent in
		*/lemano)
			if [ -d "$lemano_wt_parent" ] && [ -z "$(ls -A "$lemano_wt_parent")" ]; then
				rmdir -- "$lemano_wt_parent"
			fi
			;;
		esac
	fi
}

# lemano_w_trial_prepare ID SECONDS: reads the requests and arms the trial: a
# root-only folder holding the current version of each file the requests
# will touch (content, owner, group, mode), the previous live value of each
# sysctl key, the units to reload, an undo script, and a timer that runs the
# undo script after SECONDS. It answers for the T request and returns 1 when
# it could not.
lemano_w_trial_prepare() {
	lt_id=$1
	lt_secs=$2
	lt_dir=$lemano_trial_dir/$lt_id
	if [ "$(id -u)" != 0 ]; then
		lemano_w_trial_fail "$lt_id" "a trial needs root"
		return 1
	fi
	for lt_tool in sha256sum stat cp base64 tr; do
		if ! command -v "$lt_tool" >/dev/null 2>&1; then
			lemano_w_trial_fail "$lt_id" "a trial needs $lt_tool, which is not installed on the host"
			return 1
		fi
	done
	if [ -d "$lemano_systemd_dir" ] && command -v systemd-run >/dev/null 2>&1; then
		lt_how=systemd
	elif command -v at >/dev/null 2>&1 && command -v atrm >/dev/null 2>&1 && lemano_w_atd_running; then
		lt_how="at"
	else
		lemano_w_trial_fail "$lt_id" "a trial needs a timer on the host: systemd-run under systemd, or at with atd running, and neither is available"
		return 1
	fi
	if [ ! -d "$lemano_trial_dir" ] && ! mkdir -p -- "$lemano_trial_dir"; then
		lemano_w_trial_fail "$lt_id" "could not create the trial folder"
		return 1
	fi
	if [ -e "$lt_dir" ] || [ -h "$lt_dir" ]; then
		lemano_w_answer T "$lt_id" failed "" "a trial with this ID exists"
		return 1
	fi
	if ! mkdir -m 0700 -- "$lt_dir"; then
		lemano_w_trial_fail "$lt_id" "could not create the trial folder"
		return 1
	fi

	lt_i=0
	: >"$lt_dir/reload"
	while IFS=$lemano_tab read -r lt_op lt_1 _ _; do
		case $lt_op in
		W | D | S) lt_i=$((lt_i + 1)) ;;
		esac
		case $lt_op in
		W | D)
			lemano_w_path "$lt_1"
			lt_path=$lemano_w_value
			if [ -h "$lt_path" ] || { [ -e "$lt_path" ] && [ ! -f "$lt_path" ]; }; then
				# Nothing will be written over it: the write is refused.
				continue
			fi
			if [ ! -e "$lt_path" ]; then
				printf 'lemano_m_path=%s\nlemano_m_kind=absent\n' "$lt_1" >"$lt_dir/e$lt_i.meta"
				continue
			fi
			# In a folder another user can change, the copy is read as
			# that user: a name swapped for a symbolic link gives only what
			# that user could read already. Where no account may act, the
			# write is refused and nothing is copied.
			if ! lemano_folder_owner "$lt_path"; then
				continue
			fi
			if ! lt_stat=$(stat -c '%u %g %a' -- "$lt_path" </dev/null); then
				lemano_w_trial_fail "$lt_id" "could not read the owner and mode of a file"
				return 1
			fi
			# shellcheck disable=SC2086 # three plain numbers
			set -- $lt_stat
			lt_mode=$(printf '%04d' "$3")
			if ! $lemano_fo_as cat -- "$lt_path" >"$lt_dir/e$lt_i.data"; then
				lemano_w_trial_fail "$lt_id" "could not copy a file"
				return 1
			fi
			# The copy is of the file only if it is still a regular file of
			# the same owner after it was read.
			if [ -h "$lt_path" ] || [ ! -f "$lt_path" ] ||
				[ "$(stat -c '%u %g %a' -- "$lt_path" </dev/null 2>/dev/null)" != "$lt_stat" ]; then
				lemano_w_trial_fail "$lt_id" "a file changed while it was copied"
				return 1
			fi
			printf 'lemano_m_path=%s\nlemano_m_kind=file\nlemano_m_uid=%s\nlemano_m_gid=%s\nlemano_m_mode=%s\n' \
				"$lt_1" "$1" "$2" "$lt_mode" >"$lt_dir/e$lt_i.meta"
			;;
		S)
			if lt_old=$(sysctl -n -- "$lt_1" </dev/null 2>/dev/null); then
				printf 'lemano_m_key=%s\nlemano_m_value=%s\n' "$lt_1" "$(lemano_b64 "$lt_old")" >"$lt_dir/s$lt_i.meta"
			fi
			;;
		R)
			printf '%s\n' "$lt_1" >>"$lt_dir/reload"
			;;
		esac
	done

	{
		printf '%s\n' "$lemano_lib"
		printf '%s\n' "$lemano_wlib"
		printf 'lemano_undo_dir=%s\nlemano_undo_id=%s\nlemano_unit_dir=%s\n' "'$lt_dir'" "'$lt_id'" "'$lemano_unit_dir'"
		printf '%s\n' "$lemano_undo_body"
	} >"$lt_dir/undo.sh"
	chmod 0700 "$lt_dir/undo.sh"
	: >"$lt_dir/pending"
	printf '%s\n' "$lt_how" >"$lt_dir/how"

	case $lt_how in
	systemd)
		# The boot unit first: a trial that cannot be undone at boot is
		# not armed.
		if ! lemano_wf_boot_unit_add "$lt_id" "$lt_dir"; then
			lemano_w_trial_fail "$lt_id" "could not make the unit that undoes the trial at boot"
			return 1
		fi
		if ! systemd-run --quiet --on-active="${lt_secs}s" --unit="lemano-trial-$lt_id" --collect \
			--description="Lemano trial $lt_id: undo" -- /bin/sh "$lt_dir/undo.sh" </dev/null; then
			lemano_w_trial_fail "$lt_id" "systemd-run could not start the timer"
			return 1
		fi
		;;
	at)
		# at counts from the start of the current minute (it drops the
		# seconds of "now"), so a job N minutes ahead can run up to a
		# minute early: one more minute keeps it from running before
		# SECONDS have passed.
		lt_minutes=$(((lt_secs + 59) / 60 + 1))
		if ! lt_out=$(printf '%s\n' "/bin/sh '$lt_dir/undo.sh'" | at now + "$lt_minutes" minutes 2>&1); then
			lemano_w_trial_fail "$lt_id" "at could not queue the job"
			return 1
		fi
		lt_job=$(printf '%s\n' "$lt_out" | awk '/^job [0-9]+ / { print $2; exit }')
		if [ -z "$lt_job" ]; then
			lemano_w_trial_fail "$lt_id" "at did not give a job number"
			return 1
		fi
		printf '%s\n' "$lt_job" >"$lt_dir/atjob"
		# The job runs at the minute at printed ("job 3 at Thu Feb 20
		# 14:50:00 1997"); the answer says how many seconds from now that
		# is, so the engine does not compare two clocks. When the time
		# cannot be read, the latest the job can run is given, never an
		# earlier time.
		lt_in=$((lt_minutes * 60))
		lt_when=$(printf '%s\n' "$lt_out" | awk '/^job [0-9]+ at / { sub(/^job [0-9]+ at /, ""); print; exit }')
		if [ -n "$lt_when" ] && lt_at=$(LC_ALL=C date -d "$lt_when" +%s </dev/null 2>/dev/null) &&
			lt_now=$(date +%s </dev/null 2>/dev/null); then
			case $lt_at$lt_now in
			*[!0-9]*) ;;
			*)
				if [ "$lt_at" -gt "$lt_now" ] && [ "$((lt_at - lt_now))" -le "$lt_in" ]; then
					lt_in=$((lt_at - lt_now))
				fi
				;;
			esac
		fi
		lemano_w_answer T "$lt_id" applied "" "" "$lt_in"
		return 0
		;;
	esac
	lemano_w_answer T "$lt_id" applied "" ""
	return 0
}

# lemano_w_atd_running: returns 0 when a process named atd runs.
lemano_w_atd_running() {
	for lemano_wa_c in /proc/[0-9]*/comm; do
		[ -r "$lemano_wa_c" ] || continue
		if [ "$(cat "$lemano_wa_c" 2>/dev/null)" = atd ]; then
			return 0
		fi
	done
	return 1
}

# lemano_w_drop_entry TRIAL_ID INDEX: takes entry INDEX out of the trial's
# undo plan, because the request did not change the host.
lemano_w_drop_entry() {
	[ -n "$1" ] || return 0
	rm -f -- "$lemano_trial_dir/$1/e$2.meta" "$lemano_trial_dir/$1/s$2.meta"
}

# lemano_w_apply SKIP TRIAL_ID: reads the requests and applies them in order,
# one answer each. A non-empty SKIP answers "skipped" to every one with that
# reason (the trial could not be armed).
lemano_w_apply() {
	la_skip=$1
	la_trial=$2
	la_i=0
	la_changed=0
	# shellcheck disable=SC2034 # read by lemano_wf_end, which the trap runs
	lemano_wf_tmp=
	trap 'lemano_wf_end failed "interrupted"; exit 129' HUP INT TERM PIPE
	while IFS=$lemano_tab read -r la_op la_1 la_2 la_3 la_4 la_5 la_6 la_7 la_8; do
		case $la_op in
		W | D | S) la_i=$((la_i + 1)) ;;
		esac
		case $la_op in
		T) continue ;;
		W | D | S | R)
			if [ -n "$la_skip" ]; then
				la_subject=$la_1
				lemano_w_answer "$la_op" "$la_subject" skipped "" "$la_skip"
				continue
			fi
			;;
		esac
		case $la_op in
		W)
			lemano_w_path "$la_1"
			if lemano_write_file "$lemano_w_value" "$la_3" "$la_4" "$la_2" "$la_6" "$la_5" "$la_7" "$la_8" </dev/null; then
				la_changed=1
				lemano_w_answer W "$la_1" applied "$lemano_wf_sha" "$lemano_wf_reason"
			else
				lemano_w_drop_entry "$la_trial" "$la_i"
				lemano_w_answer W "$la_1" "$lemano_wf_status" "" "$lemano_wf_reason"
			fi
			;;
		D)
			lemano_w_path "$la_1"
			if lemano_delete_file "$lemano_w_value" "$la_2" </dev/null; then
				la_changed=1
				lemano_w_answer D "$la_1" applied "" "$lemano_wf_reason"
			else
				lemano_w_drop_entry "$la_trial" "$la_i"
				lemano_w_answer D "$la_1" "$lemano_wf_status" "" "$lemano_wf_reason"
			fi
			;;
		S)
			lemano_w_decode "$la_2"
			la_value=$lemano_w_value
			if [ "$(id -u)" != 0 ]; then
				lemano_w_drop_entry "$la_trial" "$la_i"
				lemano_w_answer S "$la_1" skipped "" "needs root"
			elif ! command -v sysctl >/dev/null 2>&1; then
				lemano_w_drop_entry "$la_trial" "$la_i"
				lemano_w_answer S "$la_1" failed "" "sysctl is not installed on the host"
			else
				la_rc=0
				sysctl -w "$la_1=$la_value" </dev/null >/dev/null 2>&1 || la_rc=$?
				if [ "$la_rc" = 0 ]; then
					la_changed=1
					lemano_w_answer S "$la_1" applied "" ""
				else
					lemano_w_drop_entry "$la_trial" "$la_i"
					lemano_w_answer S "$la_1" failed "" "sysctl -w refused the value (exit status $la_rc)"
				fi
			fi
			;;
		R)
			lemano_w_reload "$la_1" "$la_changed" "$la_2" "$la_3" "$la_trial" </dev/null
			;;
		esac
	done
}

# lemano_w_listen_fields PORT ADDRESS: returns 0 when the two optional fields
# of a reload request are well formed: a port (digits) and an address (an IP
# address), each possibly empty.
lemano_w_listen_fields() {
	case $1 in
	*[!0-9]*) return 1 ;;
	esac
	[ "${#1}" -le 5 ] || return 1
	case $2 in
	*[!0-9A-Fa-f:.]*) return 1 ;;
	esac
	[ "${#2}" -le 45 ]
}

# lemano_w_reload UNIT CHANGED [PORT ADDRESS TRIAL_ID]: reloads UNIT if
# something was changed. A reload of sshd comes after sshd -t passes on the
# configuration as it is now. When the request names the port (and the
# address) the target connects to, and the SSH server listened there before,
# the host checks after the restart that it still does; if not, and a trial
# is armed, the host undoes the trial at once, applying what it restores, and
# says so: nobody can log in to ask for it.
lemano_w_reload() {
	if [ "$2" = 0 ]; then
		lemano_w_answer R "$1" skipped "" "nothing was changed, so there is nothing to reload"
		return 0
	fi
	if [ "$1" = ufw.service ]; then
		lemano_wr_rc=0
		lemano_wf_ufw_reload || lemano_wr_rc=$?
		case $lemano_wr_rc in
		0) lemano_w_answer R "$1" applied "" "" ;;
		2) lemano_w_answer R "$1" applied "" "ufw is not enabled: its rules apply when it is" ;;
		*) lemano_w_answer R "$1" failed "" "ufw reload failed" ;;
		esac
		return 0
	fi
	if ! command -v systemctl >/dev/null 2>&1; then
		lemano_w_answer R "$1" failed "" "systemctl is not installed on the host"
		return 0
	fi
	case $1 in
	ssh.service | sshd.service)
		if ! command -v sshd >/dev/null 2>&1 || ! lemano_wf_sshd_t; then
			lemano_w_answer R "$1" failed "" "sshd -t does not pass on the configuration as it is now: not reloaded"
			return 0
		fi
		;;
	esac
	lemano_wr_port=${3:-}
	lemano_wr_before=0
	if [ -n "$lemano_wr_port" ] && lemano_wf_listens "$lemano_wr_port" "${4:-}"; then
		lemano_wr_before=1
	fi
	lemano_wr_rc=0
	case $1 in
	ssh.service | sshd.service)
		lemano_wf_restart_ssh "$1" || lemano_wr_rc=$?
		;;
	*)
		lemano_with_timeout 30 systemctl reload -- "$1" >/dev/null 2>&1 || lemano_wr_rc=$?
		;;
	esac
	if [ "$lemano_wr_rc" != 0 ]; then
		lemano_w_answer R "$1" failed "" "the reload or restart failed (exit status $lemano_wr_rc)"
		return 0
	fi
	if [ "$lemano_wr_before" = 1 ]; then
		lemano_wr_i=0
		while ! lemano_wf_listens "$lemano_wr_port" "${4:-}"; do
			lemano_wr_i=$((lemano_wr_i + 1))
			if [ "$lemano_wr_i" -gt 10 ]; then
				lemano_w_listen_lost "$1" "${5:-}"
				return 0
			fi
			sleep 1
		done
	fi
	lemano_w_answer R "$1" applied "" ""
}

# lemano_w_listen_lost UNIT TRIAL_ID: the SSH server no longer listens where
# the target connects. With a trial armed, the host undoes it now (the undo
# restores the files and restarts the server as the write did).
lemano_w_listen_lost() {
	if [ -z "$2" ] || [ ! -f "$lemano_trial_dir/$2/pending" ]; then
		lemano_w_answer R "$1" failed "" "$lemano_listen_lost"
		return 0
	fi
	if ! lemano_w_stop_timer "$2"; then
		lemano_w_answer R "$1" failed "" "$lemano_listen_lost"
		return 0
	fi
	if /bin/sh "$lemano_trial_dir/$2/undo.sh" </dev/null >/dev/null 2>&1; then
		lemano_w_answer R "$1" failed "" "$lemano_listen_undone"
	else
		lemano_w_answer R "$1" failed "" "$lemano_listen_undo_failed"
	fi
}

# lemano_w_footer: passes the answers through and prints the footer.
lemano_w_footer() {
	awk '
		/^[HAE]\t/ { print; if (substr($0, 1, 1) == "A") n++; next }
		{ dropped++ }
		END {
			if (dropped) { print "E\tZHJvcHBlZCBvdXRwdXQ="; }
			printf "Z\t%d\n", n
		}
	'
}

# lemano_w_main: reads the requests that lemano_w_records prints, checks
# them, arms the trial if one is asked, and applies them.
lemano_w_main() {
	{
		printf 'H\twrite\t1\t%s\n' "$LEMANO_WRITE_VERSION"
		if lemano_w_records | lemano_w_check; then
			lemano_wm_trial=$(lemano_w_records | awk -F '\t' '$1 == "T" { print $2 " " $3; exit }')
			lemano_wm_skip=
			lemano_wm_id=
			if [ -n "$lemano_wm_trial" ]; then
				lemano_wm_id=${lemano_wm_trial% *}
				if ! lemano_w_records | lemano_w_trial_prepare "$lemano_wm_id" "${lemano_wm_trial#* }"; then
					lemano_wm_skip="not applied: the trial could not be armed"
					lemano_wm_id=
				fi
			fi
			lemano_w_records | lemano_w_apply "$lemano_wm_skip" "$lemano_wm_id"
		fi
	} | lemano_w_footer
}

# lemano_w_stop_timer ID: stops the trial's timer or removes its job. It
# returns 1 when the timer is still there.
lemano_w_stop_timer() {
	lst_dir=$lemano_trial_dir/$1
	lst_how=$(cat "$lst_dir/how" 2>/dev/null) || lst_how=
	case $lst_how in
	systemd)
		# The units are collected once the timer has fired, so a missing
		# unit is a timer that is gone.
		if systemctl is-active --quiet "lemano-trial-$1.timer"; then
			systemctl stop "lemano-trial-$1.timer" || return 1
		fi
		;;
	at)
		lst_job=$(cat "$lst_dir/atjob") || return 1
		if atq | awk -v j="$lst_job" '$1 == j { found = 1 } END { exit !found }'; then
			atrm "$lst_job" || return 1
		fi
		;;
	esac
	return 0
}

# lemano_w_confirm ID: keeps the changes of a trial: stops the timer and
# removes the trial folder. A trial whose undo has begun or ended cannot be
# confirmed.
lemano_w_confirm() {
	{
		printf 'H\twrite\t1\t%s\n' "$LEMANO_WRITE_VERSION"
		lemano_w_confirm_one "$1"
	} | lemano_w_footer
}

lemano_w_confirm_one() {
	lc_id=$1
	lc_dir=$lemano_trial_dir/$lc_id
	if ! lemano_w_id "$lc_id"; then
		printf 'E\t%s\n' "$(lemano_b64 "malformed trial request")"
		return 0
	fi
	if [ ! -d "$lc_dir" ]; then
		lemano_w_answer C "$lc_id" skipped "" "there is no such trial: it was undone by the timer, or confirmed already"
		return 0
	fi
	# Taking the marker makes the undo script, if the timer fires now, stop
	# at once; if the undo has taken it, this fails. A confirmation that
	# stopped after taking it (the boot unit could not be removed) is
	# finished by the next one.
	if [ ! -f "$lc_dir/confirmed" ] && ! mv -- "$lc_dir/pending" "$lc_dir/confirmed"; then
		if [ -f "$lc_dir/failed" ]; then
			lemano_w_answer C "$lc_id" skipped "" "the undo of the trial did not finish; run it again to finish it"
			return 0
		fi
		lemano_w_answer C "$lc_id" skipped "" "the undo of the trial has begun"
		return 0
	fi
	if ! lemano_w_stop_timer "$lc_id"; then
		lemano_w_answer C "$lc_id" failed "" "the timer could not be stopped"
		return 0
	fi
	if ! lemano_wf_boot_unit_remove "$lc_id"; then
		lemano_w_answer C "$lc_id" failed "" "the unit that undoes the trial at boot could not be removed; the trial folder was kept"
		return 0
	fi
	rm -rf -- "${lemano_trial_dir:?}/$lc_id"
	lemano_w_trial_tidy
	lemano_w_answer C "$lc_id" applied "" ""
}

# lemano_w_undo ID: undoes a trial now instead of waiting for the timer.
lemano_w_undo() {
	{
		printf 'H\twrite\t1\t%s\n' "$LEMANO_WRITE_VERSION"
		lemano_w_undo_one "$1"
	} | lemano_w_footer
}

lemano_w_undo_one() {
	lu_id=$1
	lu_dir=$lemano_trial_dir/$lu_id
	if ! lemano_w_id "$lu_id"; then
		printf 'E\t%s\n' "$(lemano_b64 "malformed trial request")"
		return 0
	fi
	# An undo that began and did not finish is taken up again: the files it
	# left are put back by the same script. One marked failed is taken up
	# at once; one marked running only after five minutes, as discovery
	# calls it stuck, so that two undos never restore the same files.
	if [ ! -f "$lu_dir/pending" ]; then
		if [ -f "$lu_dir/failed" ]; then
			mv -- "$lu_dir/failed" "$lu_dir/pending" 2>/dev/null || :
		elif [ -f "$lu_dir/running" ]; then
			if [ -z "$(find "$lu_dir/running" -cmin +5 2>/dev/null)" ]; then
				lemano_w_answer U "$lu_id" skipped "" "an undo of this trial is still running; try again in a few minutes"
				return 0
			fi
			mv -- "$lu_dir/running" "$lu_dir/pending" 2>/dev/null || :
		fi
	fi
	if [ ! -f "$lu_dir/pending" ]; then
		lemano_w_answer U "$lu_id" skipped "" "there is no pending trial with this ID"
		return 0
	fi
	if ! lemano_w_stop_timer "$lu_id"; then
		lemano_w_answer U "$lu_id" failed "" "the timer could not be stopped"
		return 0
	fi
	lu_rc=0
	/bin/sh "$lu_dir/undo.sh" </dev/null >/dev/null || lu_rc=$?
	if [ "$lu_rc" = 0 ]; then
		lemano_w_answer U "$lu_id" applied "" ""
	else
		lemano_w_answer U "$lu_id" failed "" "the undo script failed (exit status $lu_rc); the trial folder was kept and the timer was stopped"
	fi
}
