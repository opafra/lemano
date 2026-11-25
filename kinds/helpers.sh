# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The helper library of Lemano's script kinds. The engine places it once
# at the top of every script it sends to a host, and again in front of
# each kind's step, so a step can call these functions without defining
# them. It is POSIX sh and needs only base64, tr and, for
# lemano_with_timeout, timeout from coreutils when present.
#
# Records are printed on standard output in Lemano's wire format: one
# record per line, fields separated by a tab, free text base64-encoded.
#
#   lemano_emit_object KIND ID [FIELD VALUE]...  one object, field by field
#   lemano_emit_field KIND ID FIELD VALUE        one field of one object
#   lemano_emit_error KIND SCOPE MESSAGE         something that could not be read
#   lemano_emit_denied KIND SCOPE                not read for lack of privilege
#   lemano_emit_unsupported KIND                 the kind cannot apply on this host
#   lemano_need TOOL...                          check that tools exist
#   lemano_with_timeout SECONDS CMD [ARG]...     run a command with a time limit
#   lemano_folder_owner PATH                     who may open a file: root, or the user who can change its folder
#   lemano_dnf_run ARG...                        run dnf from its cache, never as root
#   lemano_apt_run SECONDS [-x] TOOL ARG...      run an apt tool, reading apt's binary cache when current
#   lemano_first_boot                            the time of the first boot, and its source
#   lemano_checkouts PLACE...                    version-control checkouts under PLACEs
#   lemano_git_index FILE                        the entries of a git index
#
# Field names are plain ASCII without spaces. A dot nests fields and a
# number indexes an array: "sources.0.file". The engine types each value
# from the kind's schema.json (a string, an integer, a boolean).
#
# For kinds that print many objects, the shell variable lemano_awk holds
# the same helpers as awk functions, to place in front of an awk program:
#
#   awk "$lemano_awk"' { lemano_o("Sysctl", $1, "live", $2) }'
#
#   lemano_b64(s)                       base64 of s
#   lemano_o(kind, id, field, value)    print one field of one object
#   lemano_e(kind, scope, message)      print an error ("permission denied"
#                                       in message for a privilege gap)
#
# Messages are fixed text written by the kind, never content read on the
# host, so that no secret can reach an error.
#
# Something that cannot be read for lack of privilege (a file only root
# may read, a command that needs root) is reported with a message that
# contains "permission denied", and nothing else is: lemano_emit_denied
# writes such a record. The engine tells a privilege gap from any other
# failure by these words. On a target declared to run without root, a gap
# is skipped (needs root) and the pass stays complete; on a target that
# expects root, it makes the pass partial. An empty SCOPE says the whole
# kind needs root.
#
# A kind that cannot apply on this host at all, because the host lacks
# what the kind is about (Package on a host with neither dpkg nor rpm), is
# not a failure and not a gap: it says so with lemano_emit_unsupported,
# once, and prints nothing else. The engine then records the kind as not
# supported on this host, its objects are absent, and the pass stays
# complete. A tool that is missing on a host the kind does support is an
# error, as lemano_need reports it. In awk, the same record is
# lemano_e(kind, "", "not supported on this host"): the message is fixed
# and the scope empty, and the engine recognises exactly that pair.
#
# A step runs in a shell of its own with set -eu, LC_ALL=C, standard
# input from /dev/null, and these variables:
#
#   LEMANO_KIND            the kind's name
#   LEMANO_OP              the operation: discover
#   LEMANO_ROOT            a directory to read files under: empty on a host,
#                          a test tree in the kind's own tests
#   LEMANO_INCLUDE_PATHS   extra paths the target asks to read, one per line
#   LEMANO_EXCLUDE_PATHS   paths the target asks not to read, one per line
#   LEMANO_USER_NAMES      users whose own files are read, one per line
#   LEMANO_USER_PATHS      their files, relative to each home, one per
#                          line; "*", "?" and "[...]" match within one
#                          element
#   LEMANO_REFUSED_NAMES   files never read, as they hold credentials:
#                          find patterns, a name or the end of a path,
#                          one per line, case ignored
#   LEMANO_REFUSED_RE      the same, one extended regular expression on
#                          a lowercase path
#   LEMANO_COMMAND_TIMEOUT the time limit of the step, in seconds

# lemano_b64 TEXT: TEXT in base64, on one line.
lemano_b64() {
	printf '%s' "$1" | base64 | tr -d '\n'
}

# lemano_emit_object KIND ID [FIELD VALUE]...: prints one O record per
# field of the object KIND/ID. An object exists when at least one of its
# fields is printed.
lemano_emit_object() {
	lemano_eo_kind=$1
	lemano_eo_id=$(lemano_b64 "$2")
	shift 2
	while [ "$#" -ge 2 ]; do
		printf 'O\t%s\t%s\t%s\t%s\n' "$lemano_eo_kind" "$lemano_eo_id" "$1" "$(lemano_b64 "$2")"
		shift 2
	done
	if [ "$#" -ne 0 ]; then
		lemano_emit_error "$lemano_eo_kind" "$1" "a field without a value"
	fi
}

# lemano_emit_field KIND ID FIELD VALUE: prints one field of one object.
lemano_emit_field() {
	lemano_emit_object "$1" "$2" "$3" "$4"
}

# lemano_emit_error KIND SCOPE MESSAGE: prints an E record. KIND is the
# kind (or "fact"), SCOPE what could not be read (a path, a tool, an
# identity), MESSAGE fixed text. An empty SCOPE means the whole kind.
lemano_emit_error() {
	printf 'E\t%s\t%s\t%s\n' "$1" "$(lemano_b64 "$2")" "$(lemano_b64 "$3")"
}

# lemano_emit_denied KIND SCOPE: prints the E record of something that
# could not be read for lack of privilege, with the message "permission
# denied".
lemano_emit_denied() {
	lemano_emit_error "$1" "$2" "permission denied"
}

# lemano_emit_unsupported KIND: prints the E record that says KIND cannot
# apply on this host: an empty scope and the fixed message "not supported
# on this host". The step stops there:
#
#   lemano_emit_unsupported Package
#   exit 0
lemano_emit_unsupported() {
	lemano_emit_error "$1" "" "not supported on this host"
}

# lemano_need TOOL...: returns 0 when every TOOL is found in PATH;
# otherwise prints an E record for each missing one, naming the kind in
# LEMANO_KIND, and returns 1. A kind usually stops there:
#
#   lemano_need sysctl || exit 0
lemano_need() {
	lemano_need_rc=0
	for lemano_need_tool in "$@"; do
		if ! command -v "$lemano_need_tool" >/dev/null 2>&1; then
			lemano_emit_error "${LEMANO_KIND:-unknown}" "$lemano_need_tool" "$lemano_need_tool: command not found"
			lemano_need_rc=1
		fi
	done
	return "$lemano_need_rc"
}

# lemano_with_timeout SECONDS CMD [ARG]...: runs CMD and stops it, with
# every process it started, after SECONDS (then after 5 more seconds with
# SIGKILL). It returns CMD's exit status, or 124 when the time ran out
# (137 when the command had to be killed). Without the timeout tool, CMD
# runs without a limit; the engine's limit on the whole pass still holds.
lemano_with_timeout() {
	lemano_wt_seconds=$1
	shift
	if command -v timeout >/dev/null 2>&1; then
		timeout -k 5 "$lemano_wt_seconds" "$@"
	else
		"$@"
	fi
}

# lemano_folder_owner PATH: decides who may read or write the file PATH.
# A folder that an ordinary user can change (its owner is not root, or
# its group or others may write to it), at any level from / down to the
# file, lets that user swap the file for a symbolic link at any moment,
# so root must never open the file there: a command that follows the link
# would read or change another file with root's rights. Each folder is
# taken from the resolved path of PATH's folder; a sticky folder that
# others may write to (/tmp) leaves each entry to its owner, so the owner
# of the next entry counts as well.
#
# The accounts that can change a folder are its owner unless root, and,
# when its group may write, every member of that group other than root:
# the accounts whose primary group it is and the group's listed members.
# A group with no member adds no account: only programs installed by
# root with that group (setgid) write there, such as the crontab program
# in the cron spool, so root may act itself. Every account found on the
# way must be the same one; otherwise no single account may act. A
# directory service that does not list all its accounts may hide some
# primary members.
#
# It sets lemano_fo_uid and lemano_fo_gid to the account to act as, or
# both empty when root may act itself (only root can change any folder
# on the way, or the script does not run as root and has no right to
# misuse), and lemano_fo_as to the words that run a command as that
# account (setpriv), or empty. It returns 1 with a fixed text in
# lemano_fo_reason when no single account may act: folders on the way
# belong to different users, a folder that every user may write to is
# not sticky, or the account cannot be taken. Then lemano_fo_folder
# holds the folder that failed the check, the highest one that, once
# accepted, covers every file below it with the same fault, or is empty
# when no folder is to blame.
# shellcheck disable=SC2034 # the lemano_fo_ results are read by the caller
lemano_folder_owner() {
	lemano_fo_uid=
	lemano_fo_gid=
	lemano_fo_as=
	lemano_fo_reason=
	lemano_fo_folder=
	lemano_fo_first=
	lemano_fo_ff=
	lemano_fo_cf=
	[ -n "${lemano_fo_myuid-}" ] || lemano_fo_myuid=$(id -u)
	[ "$lemano_fo_myuid" = 0 ] || return 0
	lemano_fo_path=$1
	lemano_fo_dir=${1%/*}
	[ -n "$lemano_fo_dir" ] || lemano_fo_dir=/
	if ! lemano_fo_real=$(readlink -f -- "$lemano_fo_dir" 2>/dev/null) || [ -z "$lemano_fo_real" ]; then
		lemano_fo_reason="the folder does not exist"
		return 1
	fi
	lemano_fo_users=
	lemano_fo_groups_seen=
	lemano_fo_sticky=
	# One stat for every folder on the way; one per folder only to name
	# the folder whose owner could not be read.
	set --
	lemano_fo_p=
	lemano_fo_rest=${lemano_fo_real#/}
	while :; do
		lemano_fo_p=$lemano_fo_p/${lemano_fo_rest%%/*}
		[ "$lemano_fo_p" != // ] || lemano_fo_p=/
		set -- "$@" "$lemano_fo_p"
		case $lemano_fo_rest in
		*/*) lemano_fo_rest=${lemano_fo_rest#*/} ;;
		*) break ;;
		esac
		[ -n "$lemano_fo_rest" ] || break
	done
	if ! lemano_fo_sts=$(stat -c '%u %g %a' -- "$@" 2>/dev/null </dev/null); then
		for lemano_fo_p; do
			if ! stat -c '%u' -- "$lemano_fo_p" >/dev/null 2>&1 </dev/null; then
				break
			fi
		done
		lemano_fo_reason="could not read the owner of a folder"
		lemano_fo_folder=$lemano_fo_p
		return 1
	fi
	lemano_fo_sts="$lemano_fo_sts
"
	for lemano_fo_p; do
		lemano_fo_st=${lemano_fo_sts%%"
"*}
		lemano_fo_sts=${lemano_fo_sts#*"
"}
		lemano_fo_su=${lemano_fo_st%% *}
		lemano_fo_st=${lemano_fo_st#* }
		lemano_fo_sg=${lemano_fo_st%% *}
		lemano_fo_m=000${lemano_fo_st#* }
		while [ ${#lemano_fo_m} -gt 4 ]; do lemano_fo_m=${lemano_fo_m#?}; done
		[ "$lemano_fo_su" = 0 ] || lemano_fo_add "$lemano_fo_su:$lemano_fo_sg" "$lemano_fo_p"
		lemano_fo_sticky=
		lemano_fo_s=${lemano_fo_m%???}
		lemano_fo_g=${lemano_fo_m#??}
		lemano_fo_g=${lemano_fo_g%?}
		lemano_fo_o=${lemano_fo_m#???}
		case $lemano_fo_o in
		2 | 3 | 6 | 7)
			case $lemano_fo_s in
			1 | 3 | 5 | 7) lemano_fo_sticky=1 ;;
			*)
				lemano_fo_reason="a folder every user can change"
				lemano_fo_folder=$lemano_fo_p
				return 1
				;;
			esac
			;;
		esac
		case $lemano_fo_g in
		2 | 3 | 6 | 7)
			case $lemano_fo_s in
			1 | 3 | 5 | 7) lemano_fo_sticky=1 ;;
			esac
			# Where every user may write (sticky, such as /tmp), the
			# group adds no one: the owner of each entry counts instead.
			case $lemano_fo_o in
			2 | 3 | 6 | 7) ;;
			*)
				if ! lemano_fo_group_members "$lemano_fo_sg" "$lemano_fo_su"; then
					lemano_fo_folder=$lemano_fo_p
					return 1
				fi
				;;
			esac
			;;
		esac
	done
	# In a sticky folder that others may write to, the file's owner can
	# rename or remove the file: it counts too.
	if [ -n "$lemano_fo_sticky" ] && { [ -e "$lemano_fo_path" ] || [ -h "$lemano_fo_path" ]; }; then
		if lemano_fo_st=$(stat -c '%u %g' -- "$lemano_fo_path" 2>/dev/null </dev/null); then
			# shellcheck disable=SC2086 # two plain numbers
			set -- $lemano_fo_st
			[ "$1" = 0 ] || lemano_fo_add "$1:$2" "$lemano_fo_real"
		fi
	fi
	for lemano_fo_u in $lemano_fo_users; do
		if [ -z "$lemano_fo_uid" ]; then
			lemano_fo_uid=${lemano_fo_u%%:*}
			lemano_fo_gid=${lemano_fo_u#*:}
		elif [ "$lemano_fo_uid" != "${lemano_fo_u%%:*}" ]; then
			lemano_fo_uid=
			lemano_fo_gid=
			lemano_fo_reason="folders of different users"
			lemano_fo_folder=${lemano_fo_cf:-$lemano_fo_real}
			return 1
		fi
	done
	[ -n "$lemano_fo_uid" ] || return 0
	if ! command -v setpriv >/dev/null 2>&1; then
		lemano_fo_reason="a folder another user can change, and setpriv, which acts as that user, is not installed"
		lemano_fo_folder=${lemano_fo_ff:-$lemano_fo_real}
		return 1
	fi
	# The account's own groups when it has an entry; the folder's group
	# alone otherwise.
	if lemano_fo_pw=$(getent passwd "$lemano_fo_uid" 2>/dev/null </dev/null) && [ -n "$lemano_fo_pw" ]; then
		lemano_fo_gid=$(printf '%s\n' "$lemano_fo_pw" | cut -d: -f4)
		lemano_fo_as="setpriv --reuid=$lemano_fo_uid --regid=$lemano_fo_gid --init-groups --"
	else
		lemano_fo_as="setpriv --reuid=$lemano_fo_uid --regid=$lemano_fo_gid --clear-groups --"
	fi
	return 0
}

# lemano_fo_group_members GID OWNER: lemano_folder_owner's part for a
# folder its group may write to. It adds the group's members other than
# root, as uid:gid, to lemano_fo_users, and returns 1 with
# lemano_fo_reason set when the members and the folder's owner (unless
# root) are more than one account. The lookups run once
# per group within a call, and never for a folder its group cannot
# write to.
# shellcheck disable=SC2034 # lemano_fo_reason is read by the caller
lemano_fo_group_members() {
	case " $lemano_fo_groups_seen " in
	*" $1 "*) return 0 ;;
	esac
	lemano_fo_groups_seen="$lemano_fo_groups_seen $1"
	lemano_fo_names=$(getent group "$1" 2>/dev/null </dev/null | cut -d: -f4)
	lemano_fo_members=$(
		getent passwd 2>/dev/null </dev/null | awk -F: -v g="$1" '$4 == g && $3 != 0 { print $3 ":" $4 }'
		IFS=,
		for lemano_fo_n in $lemano_fo_names; do
			getent passwd "$lemano_fo_n" 2>/dev/null </dev/null | awk -F: '$3 != 0 { print $3 ":" $4; exit }'
		done
	)
	lemano_fo_one=
	[ "$2" = 0 ] || lemano_fo_one=$2
	for lemano_fo_x in $lemano_fo_members; do
		if [ -z "$lemano_fo_one" ]; then
			lemano_fo_one=${lemano_fo_x%%:*}
		elif [ "$lemano_fo_one" != "${lemano_fo_x%%:*}" ]; then
			lemano_fo_reason="a folder a group of users can change"
			return 1
		fi
		lemano_fo_add "$lemano_fo_x" "${lemano_fo_p-}"
	done
	return 0
}

# lemano_fo_add UID:GID FOLDER: adds an account that can change FOLDER to
# lemano_fo_users, and remembers the folder of the first account
# (lemano_fo_ff) and the first folder where another account appears
# (lemano_fo_cf), which lemano_folder_owner names when it refuses.
# shellcheck disable=SC2034 # lemano_fo_ff and lemano_fo_cf are read by the caller
lemano_fo_add() {
	lemano_fo_users="$lemano_fo_users $1"
	if [ -z "${lemano_fo_first-}" ]; then
		lemano_fo_first=${1%%:*}
		lemano_fo_ff=$2
	elif [ -z "${lemano_fo_cf-}" ] && [ "$lemano_fo_first" != "${1%%:*}" ]; then
		lemano_fo_cf=$2
	fi
}

# lemano_low_priority: prints the words that run a command at a low
# priority, for a step that reads much of the disk: nice -n 19 for the
# processor, and the lowest level of the best-effort class for the disk
# (ionice -c2 -n7) when the kernel's scheduler takes it. The idle class
# gets the disk only when no other program asks for it, so on a busy host
# it could wait without end; the best-effort class always takes its turn.
# It prints nothing when neither is found:
#
#   lemano_with_timeout 60 $(lemano_low_priority) dpkg --verify
lemano_low_priority() {
	lemano_lp=
	if command -v nice >/dev/null 2>&1; then
		lemano_lp="nice -n 19"
	fi
	if command -v ionice >/dev/null 2>&1 && ionice -c2 -n7 true >/dev/null 2>&1; then
		lemano_lp="${lemano_lp:+$lemano_lp }ionice -c2 -n7"
	fi
	printf '%s\n' "$lemano_lp"
}

# lemano_dnf_run ARG...: runs "dnf -C -q ARG..." as an account that is not
# root, with dnf's output (standard error too) in lemano_dnf_out, and
# returns its exit status: 125 when there is no dnf, no setpriv or no such
# account. -C keeps dnf to the metadata it already holds: nothing is
# downloaded. logfilelevel=0 keeps its log to critical errors: the log of
# a run grows by a seventh of what it does by default. Run as root, dnf
# writes its history database, its logs and the system cache even to
# answer a question. Run as an ordinary user it writes only a folder of
# its own under /var/tmp (dnf-USER-...), which it reuses from run to run.
# So this never runs it as root: when the step is root through sudo, dnf
# runs as the login user (SUDO_USER); when the login is root itself, as
# nobody. setpriv (util-linux) changes the account without PAM, which
# would write a line to the authentication log.
# shellcheck disable=SC2034 # lemano_dnf_out is read by the steps that call this
lemano_dnf_run() {
	lemano_dnf_out=
	lemano_dnf_rc=0
	command -v dnf >/dev/null 2>&1 || return 125
	if [ "$(id -u)" != 0 ]; then
		lemano_dnf_out=$(lemano_with_timeout 30 env HOME=/ dnf -C -q --setopt=logfilelevel=0 "$@" 2>&1) || lemano_dnf_rc=$?
		return "$lemano_dnf_rc"
	fi
	command -v setpriv >/dev/null 2>&1 || return 125
	lemano_pick_account || return 125
	lemano_dnf_out=$(lemano_with_timeout 30 env HOME=/ setpriv --reuid="$lemano_dnf_uid" --regid="$lemano_dnf_gid" --init-groups -- dnf -C -q --setopt=logfilelevel=0 "$@" 2>&1) || lemano_dnf_rc=$?
	return "$lemano_dnf_rc"
}

# lemano_pick_account: chooses the ordinary account a root step hands a
# read to (the login user, else nobody) and leaves its numeric IDs in
# lemano_dnf_uid and lemano_dnf_gid. Returns 1 when no such account exists.
# shellcheck disable=SC2034 # the IDs are read by the callers
lemano_pick_account() {
	lemano_dnf_uid=0
	for lemano_dnf_account in "${SUDO_USER:-}" nobody; do
		[ -n "$lemano_dnf_account" ] || continue
		lemano_dnf_uid=$(id -u -- "$lemano_dnf_account" 2>/dev/null) || lemano_dnf_uid=0
		lemano_dnf_gid=$(id -g -- "$lemano_dnf_account" 2>/dev/null) || lemano_dnf_uid=0
		case $lemano_dnf_uid in
		'' | 0 | *[!0-9]*) lemano_dnf_uid=0 ;;
		*) break ;;
		esac
	done
	[ "$lemano_dnf_uid" != 0 ]
}

# lemano_apt_run SECONDS [-x] TOOL ARG...: runs an apt tool (apt-mark,
# apt-cache, apt-get) with a time limit and prints its output. With -x the
# tool runs under xargs, fed from the standard input (read once). Nothing
# is written on the host, and the output is the same either way:
#
#   - apt keeps a binary cache of its package lists in /var/cache/apt. Run
#     as root with the cache current it is read; run as root with the cache
#     stale, apt writes a new one. Without a cache apt parses every list
#     again, which costs seconds on a host with many lists and is repeated
#     by each tool. So when the cache is current (nothing in dpkg's status
#     or the lists is newer than it) the tool is run as an ordinary
#     account, which can read the cache but cannot write: a stale one is
#     then rebuilt in memory, as a user's own apt would.
#   - Otherwise, or when that run fails (a file only root reads), the tool
#     runs as before, with its cache files turned off.
lemano_apt_run() {
	lemano_ap_t=$1
	shift
	lemano_ap_x=0
	lemano_ap_in=
	if [ "$1" = -x ]; then
		lemano_ap_x=1
		shift
		lemano_ap_in=$(cat) || lemano_ap_in=
	fi
	lemano_ap_tool=$1
	shift
	if lemano_apt_cache_current; then
		lemano_ap_pre=
		lemano_ap_ok=1
		if [ "$(id -u)" = 0 ]; then
			lemano_ap_ok=0
			if command -v setpriv >/dev/null 2>&1 && lemano_pick_account; then
				lemano_ap_pre="setpriv --reuid=$lemano_dnf_uid --regid=$lemano_dnf_gid --init-groups --"
				lemano_ap_ok=1
			fi
		fi
		if [ "$lemano_ap_ok" = 1 ]; then
			lemano_ap_rc=0
			# shellcheck disable=SC2086 # lemano_ap_pre is a list of words
			if [ "$lemano_ap_x" = 1 ]; then
				lemano_ap_out=$(printf '%s\n' "$lemano_ap_in" | lemano_with_timeout "$lemano_ap_t" xargs $lemano_ap_pre "$lemano_ap_tool" "$@" 2>/dev/null) || lemano_ap_rc=$?
			else
				lemano_ap_out=$(lemano_with_timeout "$lemano_ap_t" $lemano_ap_pre "$lemano_ap_tool" "$@" 2>/dev/null) || lemano_ap_rc=$?
			fi
			case $lemano_ap_rc in
			0)
				printf '%s\n' "$lemano_ap_out"
				return 0
				;;
			124 | 137) return "$lemano_ap_rc" ;;
			esac
		fi
	fi
	if [ "$lemano_ap_x" = 1 ]; then
		printf '%s\n' "$lemano_ap_in" | lemano_with_timeout "$lemano_ap_t" xargs "$lemano_ap_tool" -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= "$@"
	else
		lemano_with_timeout "$lemano_ap_t" "$lemano_ap_tool" -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= "$@"
	fi
}

# lemano_apt_cache_current: returns 0 when apt's binary cache exists and
# nothing it was built from looks newer: dpkg's status file, the lists
# folder and the files in it. It is only a guide to which way is faster; a
# wrong answer never changes what the tools print.
lemano_apt_cache_current() {
	lemano_ac_file=${LEMANO_ROOT:-}/var/cache/apt/pkgcache.bin
	[ -r "$lemano_ac_file" ] || return 1
	lemano_ac_newer=$(find "${LEMANO_ROOT:-}/var/lib/dpkg/status" "${LEMANO_ROOT:-}/var/lib/apt/lists" -maxdepth 1 -newer "$lemano_ac_file" -print -quit 2>/dev/null) || return 1
	[ -z "$lemano_ac_newer" ]
}

# lemano_first_boot: prints the time of the host's first boot, in
# seconds, a tab and what marks it, or nothing. The earliest of:
#
#   machine-id  the modification time of /etc/machine-id when it holds a
#               valid ID. An image ships it empty (or "uninitialized")
#               and systemd writes the ID into it at the first boot: its
#               birth is the image's build, never the first boot;
#   cloud-init  the creation of the instance's folder
#               (/var/lib/cloud/instances/ID, which /var/lib/cloud/instance
#               names), and the time of its boot-finished file;
#   installer   the creation of the Debian installer's /var/log/installer.
#
# A creation is the birth time, or the modification time where the file
# system keeps no birth time.
lemano_first_boot() {
	lemano_fb=
	lemano_fb_from=
	lemano_fb_root=${LEMANO_ROOT:-}
	lemano_fb_mid=$(head -n 1 "$lemano_fb_root/etc/machine-id" 2>/dev/null) || lemano_fb_mid=
	case $lemano_fb_mid in
	*[!0-9a-f]* | '') ;;
	*)
		if [ "${#lemano_fb_mid}" -eq 32 ]; then
			lemano_fb_consider "$(stat -c %Y -- "$lemano_fb_root/etc/machine-id" 2>/dev/null)" machine-id
		fi
		;;
	esac
	lemano_fb_inst=$(readlink -- "$lemano_fb_root/var/lib/cloud/instance" 2>/dev/null) || lemano_fb_inst=
	case $lemano_fb_inst in
	/*) lemano_fb_consider "$(lemano_created "$lemano_fb_root$lemano_fb_inst")" cloud-init ;;
	?*) lemano_fb_consider "$(lemano_created "$lemano_fb_root/var/lib/cloud/$lemano_fb_inst")" cloud-init ;;
	esac
	if [ -e "$lemano_fb_root/var/lib/cloud/instance/boot-finished" ]; then
		lemano_fb_consider "$(stat -c %Y -- "$lemano_fb_root/var/lib/cloud/instance/boot-finished" 2>/dev/null)" cloud-init
	fi
	if [ -d "$lemano_fb_root/var/log/installer" ]; then
		lemano_fb_consider "$(lemano_created "$lemano_fb_root/var/log/installer")" installer
	fi
	if [ -n "$lemano_fb" ]; then
		printf '%s\t%s\n' "$lemano_fb" "$lemano_fb_from"
	fi
}

# lemano_created PATH: the birth time of PATH, else its modification time.
lemano_created() {
	lemano_c_t=$(stat -c %W -- "$1" 2>/dev/null) || lemano_c_t=
	case $lemano_c_t in
	'' | 0 | -* | *[!0-9]*) lemano_c_t=$(stat -c %Y -- "$1" 2>/dev/null) || lemano_c_t= ;;
	esac
	printf '%s' "$lemano_c_t"
}

# lemano_fb_consider TIME SOURCE: keeps the earliest valid time.
lemano_fb_consider() {
	case $1 in '' | 0 | *[!0-9]*) return 0 ;; esac
	if [ -z "$lemano_fb" ] || [ "$1" -lt "$lemano_fb" ]; then
		lemano_fb=$1
		lemano_fb_from=$2
	fi
}

# lemano_include_places: sets lemano_include_out to the paths the target
# adds (LEMANO_INCLUDE_PATHS), each after a line break. A path with "*",
# "?" or "[" is a pattern matching within one element, and stands for
# the paths under LEMANO_ROOT it matches; a plain path stands for itself.
lemano_include_places() {
	lemano_include_out=
	lemano_ip_nl='
'
	lemano_ip_ifs=$IFS
	set -f
	IFS=$lemano_ip_nl
	for lemano_ip_p in ${LEMANO_INCLUDE_PATHS:-}; do
		case $lemano_ip_p in
		*[*?[]*)
			# Split on line breaks only, so a space in the path stays in it.
			set +f
			for lemano_ip_f in ${LEMANO_ROOT:-}$lemano_ip_p; do
				if [ -e "$lemano_ip_f" ] || [ -h "$lemano_ip_f" ]; then
					lemano_include_out=$lemano_include_out$lemano_ip_nl${lemano_ip_f#"${LEMANO_ROOT:-}"}
				fi
			done
			set -f
			IFS=$lemano_ip_nl
			;;
		*) lemano_include_out=$lemano_include_out$lemano_ip_nl$lemano_ip_p ;;
		esac
	done
	IFS=$lemano_ip_ifs
	set +f
}

# lemano_checkouts PLACE...: prints one line per version-control checkout
# found under the PLACEs (paths under LEMANO_ROOT): the system, the
# checkout's folder and its metadata folder, tab-separated, without
# LEMANO_ROOT. A git checkout's .git may be a file naming the metadata
# folder ("gitdir: PATH"), as git writes for a worktree or a submodule. A
# PLACE that is itself a checkout (/etc kept in git as a whole) is left
# out: its files are the configuration itself. No version-control tool
# runs: a repository's own configuration can make one run commands.
lemano_checkouts() {
	for lemano_place in "$@"; do
		[ -d "${LEMANO_ROOT:-}$lemano_place" ] || continue
		find "${LEMANO_ROOT:-}$lemano_place" -mindepth 2 \( -name .git -o -name .hg -o -name .svn \) -prune -print 2>/dev/null
	done | while IFS= read -r lemano_meta; do
		lemano_dir=${lemano_meta%/*}
		lemano_rel=${lemano_dir#"${LEMANO_ROOT:-}"}
		case ${lemano_meta##*/} in
		.git)
			if [ -f "$lemano_meta" ]; then
				lemano_gd=$(sed -n 's/^gitdir: //p' "$lemano_meta" 2>/dev/null | head -n 1)
				case $lemano_gd in
				'') continue ;;
				/*) lemano_meta=${LEMANO_ROOT:-}$lemano_gd ;;
				*) lemano_meta=$lemano_dir/$lemano_gd ;;
				esac
			fi
			printf 'git\t%s\t%s\n' "$lemano_rel" "${lemano_meta#"${LEMANO_ROOT:-}"}"
			;;
		.hg) printf 'hg\t%s\t%s\n' "$lemano_rel" "${lemano_meta#"${LEMANO_ROOT:-}"}" ;;
		.svn) printf 'svn\t%s\t%s\n' "$lemano_rel" "${lemano_meta#"${LEMANO_ROOT:-}"}" ;;
		esac
	done
}

# lemano_git_index FILE: reads a git index (versions 2, 3 and 4, the
# format git documents in gitformat-index) and prints "V<TAB>version",
# then per entry "I<TAB>mode<TAB>size<TAB>mtime seconds<TAB>mtime
# nanoseconds<TAB>blob id<TAB>stage<TAB>path", mode in octal. A file it
# cannot read prints "X<TAB>reason" instead.
lemano_git_index() {
	od -An -v -tu1 "$1" 2>/dev/null | awk '
	{ for (i = 1; i <= NF; i++) b[n++] = $i + 0 }
	function u32(o) { return ((b[o] * 256 + b[o + 1]) * 256 + b[o + 2]) * 256 + b[o + 3] }
	function u16(o) { return b[o] * 256 + b[o + 1] }
	function hex(o, len,   s, i) {
		s = ""
		for (i = 0; i < len; i++) s = s sprintf("%02x", b[o + i])
		return s
	}
	function str(from, to,   s, i) {
		s = ""
		for (i = from; i < to; i++) s = s sprintf("%c", b[i])
		return s
	}
	END {
		if (n < 12 || b[0] != 68 || b[1] != 73 || b[2] != 82 || b[3] != 67) { print "X\tnot a git index"; exit }
		v = u32(4)
		count = u32(8)
		if (v < 2 || v > 4) { print "X\tindex version " v " is not read"; exit }
		print "V\t" v
		o = 12
		prev = ""
		for (e = 0; e < count; e++) {
			if (o + 62 > n) { print "X\tthe index ends early"; exit }
			flags = u16(o + 60)
			p = o + 62
			if (int(flags / 16384) % 2) {
				if (v < 3) { print "X\tthe index is not valid"; exit }
				p += 2
			}
			if (v == 4) {
				c = b[p++]
				strip = c % 128
				while (c >= 128) { c = b[p++]; strip = (strip + 1) * 128 + c % 128 }
				if (strip > length(prev)) { print "X\tthe index is not valid"; exit }
				end = p
				while (end < n && b[end] != 0) end++
				name = substr(prev, 1, length(prev) - strip) str(p, end)
				next_o = end + 1
			} else {
				end = p
				while (end < n && b[end] != 0) end++
				name = str(p, end)
				next_o = o + int((end - o + 8) / 8) * 8
			}
			if (end >= n) { print "X\tthe index ends early"; exit }
			printf "I\t%o\t%d\t%d\t%d\t%s\t%d\t%s\n", u32(o + 24), u32(o + 36), u32(o + 8), u32(o + 12), hex(o + 40, 20), int(flags / 4096) % 4, name
			prev = name
			o = next_o
		}
	}'
}

# The awk helpers. The base64 table maps each byte to its value; the
# scripts run with LC_ALL=C, so awk handles bytes, not characters.
# shellcheck disable=SC2016,SC2034 # awk code, for the steps that use it
lemano_awk='
function lemano_b64_setup(   i) {
	lemano_b64_chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	for (i = 1; i < 256; i++) lemano_ord[sprintf("%c", i)] = i
	lemano_b64_ready = 1
}
function lemano_b64(s,   n, i, a, b, c, v, out) {
	if (!lemano_b64_ready) lemano_b64_setup()
	n = length(s)
	out = ""
	for (i = 1; i <= n; i += 3) {
		a = lemano_ord[substr(s, i, 1)]
		b = (i + 1 <= n) ? lemano_ord[substr(s, i + 1, 1)] : 0
		c = (i + 2 <= n) ? lemano_ord[substr(s, i + 2, 1)] : 0
		v = a * 65536 + b * 256 + c
		out = out substr(lemano_b64_chars, int(v / 262144) % 64 + 1, 1)
		out = out substr(lemano_b64_chars, int(v / 4096) % 64 + 1, 1)
		out = out ((i + 1 <= n) ? substr(lemano_b64_chars, int(v / 64) % 64 + 1, 1) : "=")
		out = out ((i + 2 <= n) ? substr(lemano_b64_chars, v % 64 + 1, 1) : "=")
	}
	return out
}
function lemano_o(kind, id, field, value) {
	printf "O\t%s\t%s\t%s\t%s\n", kind, lemano_b64(id), field, lemano_b64(value)
}
function lemano_e(kind, scope, message) {
	printf "E\t%s\t%s\t%s\n", kind, lemano_b64(scope), lemano_b64(message)
}
'
