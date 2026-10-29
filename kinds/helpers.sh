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
#   lemano_dnf_run ARG...                        run dnf from its cache, never as root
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
	[ "$lemano_dnf_uid" != 0 ] || return 125
	lemano_dnf_out=$(lemano_with_timeout 30 env HOME=/ setpriv --reuid="$lemano_dnf_uid" --regid="$lemano_dnf_gid" --init-groups -- dnf -C -q --setopt=logfilelevel=0 "$@" 2>&1) || lemano_dnf_rc=$?
	return "$lemano_dnf_rc"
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
