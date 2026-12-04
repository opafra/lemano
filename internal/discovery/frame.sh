# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The frame of every discovery script. The engine sends a script made of
# a few assignments (the pass ID, the time limit per step, the helper
# library in lemano_lib), this frame, and a block of steps whose output
# goes through lemano_footer:
#
#   lemano_header
#   {
#   	lemano_run fact '<the facts step>'
#   	lemano_run Sysctl '<the kind's read.sh>'
#   } </dev/null | lemano_footer
#
# The steps' records pass through lemano_footer, which counts them and
# prints the footer, so a step may run in a child shell of its own and be
# stopped by its time limit without losing the count.
#
# The frame writes nothing to the host's disk.
# shellcheck disable=SC2154 # lemano_lib and LEMANO_* are set before the frame

set -u
LC_ALL=C
export LC_ALL
# An ordinary user's PATH often lacks the sbin directories, where tools
# such as sysctl and sshd live on the Debian family.
PATH=${PATH:-/usr/bin:/bin}:/usr/local/sbin:/usr/sbin:/sbin
export PATH
# Steps read files under LEMANO_ROOT, which only a kind's own tests set.
LEMANO_ROOT=
export LEMANO_ROOT

eval "$lemano_lib"

lemano_now() {
	date -u +%Y-%m-%dT%H:%M:%SZ
}

lemano_header() {
	printf 'H\t%s\t%s\t%s\t%s\n' "$LEMANO_WIRE" "$LEMANO_SCRIPT_VERSION" "$LEMANO_PASS_ID" "$(lemano_now)"
}

# lemano_run KIND STEP: runs STEP, a kind's step, in a child shell with
# set -eu, the helper library, LEMANO_KIND and LEMANO_OP=discover, under
# the time limit per step. A step that runs out of time or fails gets an
# E record for its whole kind (an empty scope), and the next step runs.
#
# lemano_run_input KIND STEP: the same, with the step's standard input
# taken from the caller's (printf piped into it) instead of /dev/null. Data of any size reaches a step this way: a variable in the
# environment or an argument is bounded by the kernel at each exec.
lemano_run() {
	lemano_run_input "$@" </dev/null
}

lemano_run_input() {
	LEMANO_KIND=$1
	LEMANO_OP=discover
	export LEMANO_KIND LEMANO_OP
	lemano_rc=0
	lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" sh -c "set -eu
$lemano_lib
$2" "lemano-$1" || lemano_rc=$?
	# A step that was stopped may end in the middle of a record: the line
	# is ended here, and lemano_footer drops it.
	[ "$lemano_rc" = 0 ] || printf '\n%s\n' "$lemano_cut"
	case $lemano_rc in
	0) ;;
	124 | 137) lemano_emit_error "$1" "" "stopped after ${LEMANO_COMMAND_TIMEOUT}s, the time limit per step" ;;
	*) lemano_emit_error "$1" "" "the step failed with exit status $lemano_rc" ;;
	esac
}

# lemano_content PATH_BASE64: prints the content of one file as C records
# of 48 KiB (65536 base64 characters) each, numbered from 0. An empty
# file has no record. Symbolic links are not followed.
lemano_content() {
	lemano_c_path=$(printf '%s' "$1" | base64 -d && printf x) || lemano_c_path=x
	lemano_content_read "$1" "${lemano_c_path%x}"
}

# lemano_content_batch PATHS_BASE64 PATH_BASE64...: lemano_content for
# each PATH_BASE64, with the paths decoded at once from PATHS_BASE64,
# the same paths in the same order, each followed by a line break. No
# path in a batch holds a line break.
lemano_content_batch() {
	lemano_cb_paths=$(printf '%s' "$1" | base64 -d && printf x) || lemano_cb_paths=
	lemano_cb_paths=${lemano_cb_paths%x}
	shift
	for lemano_cb_id; do
		case $lemano_cb_paths in
		*"$lemano_cc_nl"*)
			lemano_c_path=${lemano_cb_paths%%"$lemano_cc_nl"*}
			lemano_cb_paths=${lemano_cb_paths#*"$lemano_cc_nl"}
			;;
		*) lemano_c_path= ;;
		esac
		lemano_content_read "$lemano_cb_id" "$lemano_c_path"
	done
}

# lemano_content_read PATH_BASE64 PATH: the read of lemano_content, for
# PATH already decoded.
lemano_content_read() {
	lemano_c_path=$2
	if [ -z "$lemano_c_path" ]; then
		printf 'E\tFile\t%s\t%s\n' "$1" "$(lemano_b64 "not a valid path")"
	elif [ ! -e "$lemano_c_path" ] && [ ! -h "$lemano_c_path" ]; then
		# Listed, and gone when read: a race, not a gap.
		printf 'E\tFile\t%s\t%s\n' "$1" "$(lemano_b64 "no longer exists")"
	elif [ -h "$lemano_c_path" ] || [ ! -f "$lemano_c_path" ]; then
		printf 'E\tFile\t%s\t%s\n' "$1" "$(lemano_b64 "not a regular file")"
	elif ! lemano_content_owner "$lemano_c_path"; then
		printf 'E\tFile\t%s\t%s\n' "$1" "$lemano_cc_refused"
	elif ! $lemano_fo_as test -r "$lemano_c_path"; then
		printf 'E\tFile\t%s\t%s\n' "$1" "$(lemano_b64 "permission denied")"
	else
		# In a folder another user can change, the file is read as that
		# user (lemano_folder_owner): a name swapped for a symbolic link
		# after the test above gives only what that user could read.
		# The pipeline's status is awk's: base64's own status comes back
		# through descriptor 3, so a read that failed or ran out of time
		# gets an E record after its chunks and is never taken as whole.
		# shellcheck disable=SC2086 # the words of a command, or none
		{ lemano_c_rc=$({ { lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" $lemano_fo_as base64 -w 65536 -- "$lemano_c_path" </dev/null 2>/dev/null 3>&-
			echo $? >&3; } | awk -v id="$1" '{ printf "C\t%s\t%d\t%s\n", id, NR - 1, $0 }' >&4 3>&-; } 3>&1); } 4>&1
		lemano_read_status File "$1" "$lemano_c_rc"
	fi
}

# lemano_content_owner PATH: lemano_folder_owner for the content read,
# with its decision for each folder kept for the next files of the same
# folder when it cannot change during the script: root reads the file
# itself (only root can change every folder on the way), or the file is
# refused, which stays the stricter answer. A decision to act as another
# user is taken again for each file. On a refusal, lemano_cc_refused
# holds the message in base64.
lemano_cc_cache=
lemano_cc_nl='
'
lemano_cc_tab=$(printf '\t')
lemano_content_owner() {
	lemano_cc_dir=${1%/*}
	case $lemano_cc_dir in
	*"$lemano_cc_nl"* | *"$lemano_cc_tab"*) lemano_cc_key= ;;
	*) lemano_cc_key=$lemano_cc_nl$lemano_cc_dir$lemano_cc_tab ;;
	esac
	if [ -n "$lemano_cc_key" ]; then
		case $lemano_cc_cache in
		*"$lemano_cc_key"*)
			lemano_cc_v=${lemano_cc_cache#*"$lemano_cc_key"}
			lemano_cc_v=${lemano_cc_v%%"$lemano_cc_nl"*}
			lemano_fo_as=
			lemano_fo_uid=
			[ "$lemano_cc_v" != - ] || return 0
			lemano_cc_refused=$lemano_cc_v
			return 1
			;;
		esac
	fi
	if lemano_folder_owner "$1"; then
		if [ -n "$lemano_cc_key" ] && [ -z "$lemano_fo_uid" ] && [ -z "${lemano_fo_sticky-}" ]; then
			lemano_cc_cache=$lemano_cc_cache$lemano_cc_key-$lemano_cc_nl
		fi
		return 0
	fi
	lemano_cc_refused=$(lemano_b64 "not read: ${lemano_fo_reason}${lemano_fo_folder:+: $lemano_fo_folder}")
	if [ -n "$lemano_cc_key" ] && [ -z "${lemano_fo_sticky-}" ]; then
		lemano_cc_cache=$lemano_cc_cache$lemano_cc_key$lemano_cc_refused$lemano_cc_nl
	fi
	return 1
}

# lemano_read_status KIND ID STATUS: prints an E record of KIND for ID
# when STATUS, the exit status of the command that read a file, is not 0.
lemano_read_status() {
	case $3 in
	0) ;;
	124 | 137) printf 'E\t%s\t%s\t%s\n' "$1" "$2" "$(lemano_b64 "read stopped after ${LEMANO_COMMAND_TIMEOUT}s, the time limit per command")" ;;
	*) printf 'E\t%s\t%s\t%s\n' "$1" "$2" "$(lemano_b64 "read failed with exit status ${3:-unknown}")" ;;
	esac
}

# lemano_data PATH_BASE64 ID_BASE64 GZIP_ID_BASE64: prints the content of
# one file the engine reads without storing it (a package manager's
# database), as C records of 48 KiB numbered from 0: compressed by gzip
# under GZIP_ID when gzip is found, as it is under ID otherwise. A file
# that does not exist, is not a regular file or cannot be read gets an E
# record of kind data, with ID as its scope. Symbolic links are not
# followed.
lemano_data() {
	lemano_d_path=$(printf '%s' "$1" | base64 -d && printf x) || lemano_d_path=x
	lemano_d_path=${lemano_d_path%x}
	if [ -z "$lemano_d_path" ]; then
		printf 'E\tdata\t%s\t%s\n' "$2" "$(lemano_b64 "not a valid path")"
	elif [ ! -e "$lemano_d_path" ] && [ ! -h "$lemano_d_path" ]; then
		printf 'E\tdata\t%s\t%s\n' "$2" "$(lemano_b64 "not found")"
	elif [ -h "$lemano_d_path" ] || [ ! -f "$lemano_d_path" ]; then
		printf 'E\tdata\t%s\t%s\n' "$2" "$(lemano_b64 "not a regular file")"
	elif [ ! -r "$lemano_d_path" ]; then
		printf 'E\tdata\t%s\t%s\n' "$2" "$(lemano_b64 "permission denied")"
	elif command -v gzip >/dev/null 2>&1; then
		{ lemano_d_rc=$({ { lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" gzip -c -n -- "$lemano_d_path" </dev/null 3>&-
			echo $? >&3; } | base64 -w 65536 3>&- | awk -v id="$3" '{ printf "C\t%s\t%d\t%s\n", id, NR - 1, $0 }' >&4 3>&-; } 3>&1); } 4>&1
		lemano_read_status data "$2" "$lemano_d_rc"
	else
		{ lemano_d_rc=$({ { lemano_with_timeout "$LEMANO_COMMAND_TIMEOUT" base64 -w 65536 -- "$lemano_d_path" </dev/null 3>&-
			echo $? >&3; } | awk -v id="$2" '{ printf "C\t%s\t%d\t%s\n", id, NR - 1, $0 }' >&4 3>&-; } 3>&1); } 4>&1
		lemano_read_status data "$2" "$lemano_d_rc"
	fi
}

# lemano_text ID: prints its standard input as C records of 48 KiB under
# ID, a name in plain text. Empty input prints nothing.
lemano_text() {
	lemano_t_id=$(lemano_b64 "$1")
	base64 -w 65536 | awk -v id="$lemano_t_id" '{ printf "C\t%s\t%d\t%s\n", id, NR - 1, $0 }'
}

# lemano_footer: passes the records of the steps through, counts them,
# and prints the footer. A line that is not a record (a step printing
# stray output) is dropped and reported once. The line before
# lemano_cut, the end of a step that failed, may be part of a record and
# is dropped: the step's kind is reported as not read.
lemano_cut='lemano: the step ended here'

lemano_footer() {
	awk -v dropped_msg="$(lemano_b64 "dropped output lines that are not records")" -v cut="$lemano_cut" '
		function pass(l) {
			if (l ~ /^[FOCE]\t/) {
				print l
				n[substr(l, 1, 1)]++
			} else if (l != "") {
				dropped++
			}
		}
		$0 == cut { held = 0; next }
		{
			if (held) pass(line)
			line = $0
			held = 1
		}
		END {
			if (held) pass(line)
			if (dropped) {
				printf "E\tscript\t\t%s\n", dropped_msg
				n["E"]++
			}
			cmd = "date -u +%Y-%m-%dT%H:%M:%SZ"
			cmd | getline now
			close(cmd)
			counts = "H=1"
			split("C E F O", types, " ")
			for (i = 1; i <= 4; i++) {
				t = types[i]
				if (n[t] > 0) counts = counts "," t "=" n[t]
			}
			printf "Z\t%s\t%s\n", counts, now
		}
	'
}
