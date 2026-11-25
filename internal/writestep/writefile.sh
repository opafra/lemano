# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The file helpers of the write step: the only shell code of Lemano that
# writes or removes a file on a host. The write step evaluates them after
# the helper library, and the undo script of a trial carries them too;
# discovery scripts never carry them.
#
#   lemano_write_file PATH OWNER GROUP MODE VALIDATOR EXPECT SHA CONTENT_B64
#                                       replace a file atomically
#   lemano_delete_file PATH EXPECT      remove a file
# shellcheck shell=sh
# shellcheck disable=SC2154 # lemano_unit_dir is set before this file

# lemano_fsync PATH...: asks the system to flush files or folders to disk
# (sync with file arguments, coreutils 8.24 and later); where sync takes
# no argument, every file system is flushed instead.
lemano_fsync() {
	sync -- "$@" || sync
}

# lemano_wf_end STATUS REASON: ends lemano_write_file and
# lemano_delete_file unsuccessfully: sets the result variables and
# removes the temporary file, if one was made. It returns 1; callers
# follow it with "return 1".
lemano_wf_end() {
	lemano_wf_status=$1
	lemano_wf_reason=$2
	if [ -n "$lemano_wf_tmp" ]; then
		${lemano_wf_as:-} rm -f -- "$lemano_wf_tmp"
		lemano_wf_tmp=
	fi
	return 1
}

# lemano_wf_current PATH: sets lemano_wf_cur to what is at PATH: "absent",
# "link" (a symbolic link, never followed), "other" (not a regular file),
# "unreadable", or the SHA-256 of a regular file's content in hexadecimal.
lemano_wf_current() {
	if [ -h "$1" ]; then
		lemano_wf_cur="link"
	elif [ ! -e "$1" ]; then
		lemano_wf_cur="absent"
	elif [ ! -f "$1" ]; then
		lemano_wf_cur="other"
	elif lemano_wf_cur=$(${lemano_wf_as:-} sha256sum -- "$1" </dev/null); then
		lemano_wf_cur=${lemano_wf_cur%% *}
	else
		lemano_wf_cur="unreadable"
	fi
}

# lemano_wf_stale EXPECT: checks lemano_wf_cur (see lemano_wf_current)
# against what the caller expects the file to be. EXPECT is "absent", the
# SHA-256 the file must have, or "any" (the undo script of a trial only).
# It returns 0 when the file is as expected and, otherwise, sets the
# result variables and returns 1.
lemano_wf_stale() {
	case $lemano_wf_cur in
	unreadable)
		lemano_wf_end failed "could not read the file to check it"
		return 1
		;;
	link | other)
		if [ "$1" = absent ]; then
			lemano_wf_end skipped "changed since the preview"
		else
			lemano_wf_end skipped "not a regular file"
		fi
		return 1
		;;
	esac
	case $1 in
	any) return 0 ;;
	absent) [ "$lemano_wf_cur" = absent ] && return 0 ;;
	*) [ "$lemano_wf_cur" = "$1" ] && return 0 ;;
	esac
	lemano_wf_end skipped "changed since the preview"
	return 1
}

# lemano_wf_validate NAME FILE: runs the validator NAME on FILE. The
# validators are a short list of tools that check a configuration file
# without applying it:
#
#   sshd      sshd -t -f FILE
#   sudoers   visudo -c -f FILE
#
# A validator is named by the caller, never by the host. A validator that
# is not installed refuses the file: an unchecked file is not written. The
# tool's output is dropped: it quotes the configuration. It returns 0 when
# FILE passes; otherwise it sets the result variables and returns 1.
lemano_wf_validate() {
	case $1 in
	'' | -) return 0 ;;
	sshd) lemano_wv_tool=sshd ;;
	sudoers) lemano_wv_tool=visudo ;;
	*)
		lemano_wf_end failed "unknown validator"
		return 1
		;;
	esac
	if ! command -v "$lemano_wv_tool" >/dev/null 2>&1; then
		lemano_wf_end failed "the $1 validator ($lemano_wv_tool) is not installed on the host"
		return 1
	fi
	lemano_wv_rc=0
	case $1 in
	sshd) lemano_wf_sshd_t -f "$2" || lemano_wv_rc=$? ;;
	sudoers) "$lemano_wv_tool" -c -f "$2" </dev/null >/dev/null 2>&1 || lemano_wv_rc=$? ;;
	esac
	if [ "$lemano_wv_rc" != 0 ]; then
		lemano_wf_end failed "the $1 validator refused the file (exit status $lemano_wv_rc)"
		return 1
	fi
	return 0
}

# lemano_wf_label PATH: restores the SELinux label of PATH from the
# policy when the host enforces SELinux. A file made beside its target
# gets the label of the folder, which is not always the policy's label for
# that name. It returns 1 when the label could not be restored.
lemano_wf_label() {
	command -v restorecon >/dev/null 2>&1 || return 0
	if command -v selinuxenabled >/dev/null 2>&1; then
		selinuxenabled || return 0
	elif [ ! -e /sys/fs/selinux/enforce ]; then
		return 0
	fi
	restorecon -- "$1" </dev/null >/dev/null 2>&1
}

# lemano_wf_guard PATH OWNER: decides who acts on PATH (lemano_folder_owner)
# and sets lemano_wf_as to the words that run a command as that account.
# In a folder another user can change, the file and, when OWNER is not
# empty, the owner asked for must belong to that user: root never acts
# there, and that user cannot give the file away. It returns 0 when the
# write may go on; otherwise it sets the result variables and returns 1.
# shellcheck disable=SC2154 # the lemano_fo_ results are set by the helper library
lemano_wf_guard() {
	lemano_wf_as=
	if ! lemano_folder_owner "$1"; then
		lemano_wf_end failed "refused: $lemano_fo_reason"
		return 1
	fi
	[ -n "$lemano_fo_uid" ] || return 0
	lemano_wf_as=$lemano_fo_as
	if [ -n "$2" ]; then
		lemano_wf_ouid=$2
		case $2 in
		*[!0-9]*) lemano_wf_ouid=$(id -u -- "$2" 2>/dev/null </dev/null) || lemano_wf_ouid= ;;
		esac
		if [ "$lemano_wf_ouid" != "$lemano_fo_uid" ]; then
			lemano_wf_end failed "refused: the file is in a folder another user can change, and its owner would be someone else"
			return 1
		fi
	fi
	if [ -e "$1" ] || [ -h "$1" ]; then
		if ! lemano_wf_fuid=$(stat -c '%u' -- "$1" 2>/dev/null </dev/null) || [ "$lemano_wf_fuid" != "$lemano_fo_uid" ]; then
			lemano_wf_end failed "refused: the file is in a folder another user can change, and belongs to someone else"
			return 1
		fi
	fi
	return 0
}

# lemano_wf_token KIND VALUE: returns 0 when VALUE is a plain token of
# the KIND: "name" (a user or group, by name or number), "mode" (four
# octal digits) or "sha" (64 lower-case hexadecimal digits).
lemano_wf_token() {
	case $1 in
	name)
		case $2 in '' | -* | *[!A-Za-z0-9._-]*) return 1 ;; esac
		;;
	mode)
		case $2 in [0-7][0-7][0-7][0-7]) ;; *) return 1 ;; esac
		;;
	sha)
		case $2 in '' | *[!0-9a-f]*) return 1 ;; esac
		[ "${#2}" -eq 64 ] || return 1
		;;
	*) return 1 ;;
	esac
	return 0
}

# lemano_write_file PATH OWNER GROUP MODE VALIDATOR EXPECT SHA CONTENT_B64:
# replaces the regular file PATH, or creates it, with the content given in
# base64 ("-" for an empty file), the owner and group (names or numbers)
# and the mode (four octal digits). SHA is the SHA-256 of the content: the
# temporary file must have it, or the file is refused. The content is an
# argument of this function, which no command line carries; it is never
# printed.
#
# VALIDATOR is a name for lemano_wf_validate, or "-". EXPECT says what the
# caller believes is at PATH now: the file's SHA-256, or "absent" for a
# file to create ("any" is for the undo script of a trial, which puts a
# file back whatever it has become). The write happens only if that is
# still true, checked right before the rename, and never over a symbolic
# link or a folder.
#
# In a folder that an ordinary user can change, at any level, every step
# that opens the file or the temporary file runs as that folder's owner,
# never as root (lemano_wf_guard): a name swapped for a symbolic link then
# reaches only what that user could change already. The write is refused
# there when the file, or the owner asked for, is another user's.
#
# The steps:
#   1. a temporary file in PATH's own folder, made with a mode no wider
#      than the final one (umask), so that it is never readable by anyone
#      who could not read the file; the content is written;
#   2. owner and group, then the final mode, then fsync;
#   3. the validator on the temporary file, then its SHA-256 checked
#      against SHA;
#   4. the check of EXPECT, then an atomic rename (for a new file, a hard
#      link, which fails if the name has appeared meanwhile), then fsync
#      of the folder;
#   5. the SELinux label restored from the policy.
# Nothing else is written. ACLs, extended attributes and file capabilities
# of the replaced file are not carried over.
#
# It returns 0 and sets lemano_wf_sha to the SHA-256 of the new content
# when the file is written; lemano_wf_status is then "applied", and
# lemano_wf_reason holds a note when the folder could not be flushed or
# the label could not be restored. Otherwise it returns 1 with
# lemano_wf_status "skipped" (nothing was touched: the file changed, or is
# not a regular file) or "failed", and a fixed text in lemano_wf_reason.
# shellcheck disable=SC2034 # the lemano_wf_ results are read by the caller
lemano_write_file() {
	lemano_wf_status=failed
	lemano_wf_reason=
	lemano_wf_sha=
	lemano_wf_tmp=
	lemano_wf_as=
	lemano_wf_path=$1
	lemano_wf_mode=$4
	lemano_wf_b64=$8
	if [ -z "$lemano_wf_path" ] || [ -z "$lemano_wf_b64" ] || ! lemano_wf_token name "$2" ||
		! lemano_wf_token name "$3" || ! lemano_wf_token mode "$4" || ! lemano_wf_token sha "$7"; then
		lemano_wf_end failed "invalid arguments"
		return 1
	fi
	case $6 in
	absent | any) ;;
	*)
		if ! lemano_wf_token sha "$6"; then
			lemano_wf_end failed "invalid arguments"
			return 1
		fi
		;;
	esac
	lemano_wf_dir=${lemano_wf_path%/*}
	[ -n "$lemano_wf_dir" ] || lemano_wf_dir=/
	if [ ! -d "$lemano_wf_dir" ]; then
		lemano_wf_end failed "the folder does not exist"
		return 1
	fi
	lemano_wf_guard "$lemano_wf_path" "$2" || return 1
	lemano_wf_current "$lemano_wf_path"
	lemano_wf_stale "$6" || return 1

	# The temporary file: a name that does not exist (noclobber has the
	# shell create the file exclusively), a mode no wider than the final
	# one, made by the account that acts on the folder. The file is opened
	# once and the content written through that descriptor, so that a mode
	# that forbids writing does not matter. The content reaches the shell
	# on its standard input, never on a command line.
	lemano_wf_n=0
	while :; do
		lemano_wf_tmp="$lemano_wf_dir/.lemano-$$-$lemano_wf_n.tmp"
		if [ ! -e "$lemano_wf_tmp" ] && [ ! -h "$lemano_wf_tmp" ]; then
			break
		fi
		lemano_wf_n=$((lemano_wf_n + 1))
		if [ "$lemano_wf_n" -ge 20 ]; then
			lemano_wf_tmp=
			lemano_wf_end failed "could not create a temporary file"
			return 1
		fi
	done
	lemano_wf_rc=0
	lemano_wf_umask=$(printf '%04o' $((0777 & ~0$lemano_wf_mode)))
	# shellcheck disable=SC2016 # the inner script expands its own arguments
	{ [ "$lemano_wf_b64" = - ] || printf '%s' "$lemano_wf_b64"; } |
		$lemano_wf_as sh -c 'umask "$1"; set -C; base64 -d >"$2"' lemano-write "$lemano_wf_umask" "$lemano_wf_tmp" || lemano_wf_rc=$?
	if [ "$lemano_wf_rc" != 0 ]; then
		if [ -f "$lemano_wf_tmp" ]; then
			lemano_wf_end failed "could not write the content"
		else
			lemano_wf_tmp=
			lemano_wf_end failed "could not create a temporary file"
		fi
		return 1
	fi

	if ! $lemano_wf_as chown -- "$2:$3" "$lemano_wf_tmp"; then
		lemano_wf_end failed "could not set the owner or group"
		return 1
	fi
	if ! $lemano_wf_as chmod -- "$lemano_wf_mode" "$lemano_wf_tmp"; then
		lemano_wf_end failed "could not set the mode"
		return 1
	fi
	# shellcheck disable=SC2016 # the inner script expands its own argument
	$lemano_wf_as sh -c 'sync -- "$1" || sync' lemano-sync "$lemano_wf_tmp" || {
		lemano_wf_end failed "could not flush the temporary file"
		return 1
	}
	lemano_wf_validate "$5" "$lemano_wf_tmp" || return 1
	lemano_wf_sha=$($lemano_wf_as sha256sum -- "$lemano_wf_tmp" </dev/null) || {
		lemano_wf_end failed "could not read back the temporary file"
		return 1
	}
	lemano_wf_sha=${lemano_wf_sha%% *}
	# What is on the disk must be what was sent: a content damaged on the
	# way, or decoded wrongly, never replaces the file.
	if [ "$lemano_wf_sha" != "$7" ]; then
		lemano_wf_sha=
		lemano_wf_end failed "the content written does not match the content sent"
		return 1
	fi

	# The check that counts: right before the rename.
	lemano_wf_current "$lemano_wf_path"
	lemano_wf_stale "$6" || return 1
	if [ "$lemano_wf_cur" = absent ]; then
		# A hard link cannot replace a name that has appeared meanwhile.
		if ! $lemano_wf_as ln -- "$lemano_wf_tmp" "$lemano_wf_path"; then
			if [ -e "$lemano_wf_path" ] || [ -h "$lemano_wf_path" ]; then
				lemano_wf_end skipped "changed since the preview"
			else
				lemano_wf_end failed "could not create the file"
			fi
			return 1
		fi
		${lemano_wf_as:-} rm -f -- "$lemano_wf_tmp"
	elif ! $lemano_wf_as mv -f -- "$lemano_wf_tmp" "$lemano_wf_path"; then
		lemano_wf_end failed "could not replace the file"
		return 1
	fi
	lemano_wf_tmp=
	lemano_wf_status=applied
	lemano_wf_reason=
	lemano_fsync "$lemano_wf_dir" || lemano_wf_reason="the folder could not be flushed to disk"
	if ! lemano_wf_label "$lemano_wf_path"; then
		lemano_wf_reason="the SELinux label could not be restored"
	fi
	return 0
}

# lemano_delete_file PATH EXPECT: removes the regular file PATH if its
# SHA-256 is still EXPECT ("any" for the undo script), checked right
# before the removal; never a symbolic link or a folder. In a folder an
# ordinary user can change, the file must be that user's and is removed
# as that user (lemano_wf_guard). The result is
# reported as by lemano_write_file, with an empty lemano_wf_sha.
# shellcheck disable=SC2034 # the lemano_wf_ results are read by the caller
lemano_delete_file() {
	lemano_wf_status=failed
	lemano_wf_reason=
	lemano_wf_sha=
	lemano_wf_tmp=
	lemano_wf_as=
	if [ -z "$1" ]; then
		lemano_wf_end failed "invalid arguments"
		return 1
	fi
	case $2 in
	any) ;;
	*)
		if ! lemano_wf_token sha "$2"; then
			lemano_wf_end failed "invalid arguments"
			return 1
		fi
		;;
	esac
	if [ ! -e "$1" ] && [ ! -h "$1" ]; then
		lemano_wf_end skipped "already absent"
		return 1
	fi
	lemano_wf_guard "$1" "" || return 1
	lemano_wf_current "$1"
	if [ "$lemano_wf_cur" = absent ]; then
		lemano_wf_end skipped "already absent"
		return 1
	fi
	lemano_wf_stale "$2" || return 1
	if ! $lemano_wf_as rm -f -- "$1"; then
		lemano_wf_end failed "could not remove the file"
		return 1
	fi
	lemano_wf_status=applied
	lemano_wf_dir=${1%/*}
	[ -n "$lemano_wf_dir" ] || lemano_wf_dir=/
	lemano_fsync "$lemano_wf_dir" || lemano_wf_reason="the folder could not be flushed to disk"
	return 0
}

# lemano_wf_sshd_t [ARGS]: runs sshd -t. The server refuses to test a
# configuration when its privilege separation directory is missing, as it is
# after its service was stopped (the unit creates and removes it); the
# directory is made for the test and removed after it when it was not there.
# It returns the status of sshd -t.
lemano_wf_sshd_t() {
	lemano_sshd_run=${LEMANO_SSHD_RUN:-/run/sshd}
	lemano_wt_made=
	if [ ! -d "$lemano_sshd_run" ] && mkdir -m 0755 "$lemano_sshd_run" 2>/dev/null; then
		lemano_wt_made=1
	fi
	lemano_wt_rc=0
	sshd -t "$@" </dev/null >/dev/null 2>&1 || lemano_wt_rc=$?
	if [ -n "$lemano_wt_made" ]; then
		rmdir "$lemano_sshd_run" 2>/dev/null || :
	fi
	return "$lemano_wt_rc"
}

# lemano_wf_listens PORT ADDR: returns 0 when something listens on TCP port
# PORT, on every address or, when ADDR is an IPv4 address, on that one (also
# as an IPv4-mapped address of an IPv6 socket). Both address families are
# read from the kernel's tables, which every host has.
lemano_wf_listens() {
	lemano_wl_hex=$(printf '%04X' "$1")
	for lemano_wl_f in "${LEMANO_PROC_NET:-/proc/net}/tcp" "${LEMANO_PROC_NET:-/proc/net}/tcp6"; do
		[ -r "$lemano_wl_f" ] || continue
		if awk -v p="$lemano_wl_hex" -v ip="$2" '
			BEGIN {
				a4 = ""
				if (split(ip, o, ".") == 4) {
					a4 = sprintf("%02X%02X%02X%02X", o[4], o[3], o[2], o[1])
				}
			}
			NR > 1 && $4 == "0A" {
				n = split($2, a, ":")
				if (a[n] != p) { next }
				h = a[1]
				if (a4 == "" || h ~ /^0+$/ || h == a4 || h == "0000000000000000FFFF0000" a4) { found = 1 }
			}
			END { exit !found }
		' "$lemano_wl_f"; then
			return 0
		fi
	done
	return 1
}

# lemano_wf_restart_ssh UNIT: makes the SSH server take its files into
# account, including where it listens. A plain reload does not move a
# socket: systemd's generator must run again, and with the socket active the
# service is stopped and the socket restarted, which binds the new address;
# otherwise the service is restarted. Sessions already open keep running (the
# service's processes are not killed with it). It returns 1 when a command
# failed.
lemano_wf_restart_ssh() {
	lemano_wf_sock=${1%.service}.socket
	lemano_with_timeout 30 systemctl daemon-reload </dev/null >/dev/null 2>&1 || return 1
	if systemctl is-active --quiet "$lemano_wf_sock" </dev/null 2>&1; then
		lemano_with_timeout 30 systemctl stop -- "$1" </dev/null >/dev/null 2>&1 || return 1
		lemano_with_timeout 30 systemctl restart -- "$lemano_wf_sock" </dev/null >/dev/null 2>&1 || return 1
	else
		lemano_with_timeout 30 systemctl restart -- "$1" </dev/null >/dev/null 2>&1 || return 1
	fi
	return 0
}

# lemano_wf_ufw_reload: makes ufw load its files again. ufw's unit has no
# reload action: ufw's own command does it, and does nothing when ufw is not
# enabled in its configuration. It returns 0 when the files were loaded, 2
# when ufw is not enabled and 1 when it failed.
lemano_wf_ufw_reload() {
	command -v ufw >/dev/null 2>&1 || return 1
	lemano_wf_ufw_out=$(lemano_with_timeout 60 ufw reload </dev/null 2>&1) || return 1
	case $lemano_wf_ufw_out in
	*'not enabled'*) return 2 ;;
	esac
	return 0
}

# lemano_wf_boot_unit_add ID DIR: makes the unit that undoes trial ID at boot
# when the trial was not confirmed: lemano-trial-boot-ID.service in
# lemano_unit_dir, enabled into sysinit.target with the link systemctl enable
# makes, and read by systemd with a daemon-reload. The timer of the window is
# a transient unit and is gone after a reboot; this one is not, and it runs
# before the SSH server and everything else that lets a person in, and
# before the units that read restored files at boot (sysctl keys, firewall
# rules), so the server never boots into unconfirmed files. The names of
# every SSH, firewall and sysctl unit of the supported families are listed:
# a unit that does not exist on the host is not part of the boot and the
# ordering names it in vain. The unit runs the undo script as a boot undo
# (--boot) and only while the trial's pending marker exists. On any failure
# it removes what it made and returns 1.
lemano_wf_boot_unit_add() {
	lemano_wb_name=lemano-trial-boot-$1.service
	lemano_wb_file=$lemano_unit_dir/$lemano_wb_name
	lemano_wb_wants=$lemano_unit_dir/sysinit.target.wants
	lemano_wb_tmp=$lemano_unit_dir/.lemano-boot-$1.tmp
	if [ -e "$lemano_wb_file" ] || [ -h "$lemano_wb_file" ]; then
		return 1
	fi
	if ! mkdir -p -- "$lemano_wb_wants"; then
		return 1
	fi
	if ! {
		printf '[Unit]\n'
		printf 'Description=Lemano trial %s: undo an unconfirmed change before the server starts\n' "$1"
		printf 'DefaultDependencies=no\n'
		printf 'After=local-fs.target\n'
		printf 'Before=sysinit.target systemd-sysctl.service ssh.service ssh.socket sshd.service sshd.socket\n'
		printf 'Before=ufw.service nftables.service firewalld.service netfilter-persistent.service iptables.service ip6tables.service\n'
		printf 'ConditionPathExists=%s/pending\n\n' "$2"
		printf '[Service]\nType=oneshot\n'
		printf 'ExecStart=/bin/sh %s/undo.sh --boot\n\n' "$2"
		printf '[Install]\nWantedBy=sysinit.target\n'
	} >"$lemano_wb_tmp"; then
		rm -f -- "$lemano_wb_tmp"
		return 1
	fi
	if ! chmod 0644 -- "$lemano_wb_tmp" || ! lemano_wf_label "$lemano_wb_tmp" ||
		! mv -f -- "$lemano_wb_tmp" "$lemano_wb_file"; then
		rm -f -- "$lemano_wb_tmp"
		return 1
	fi
	if ! ln -s -- "../$lemano_wb_name" "$lemano_wb_wants/$lemano_wb_name" ||
		! lemano_wf_label "$lemano_wb_wants/$lemano_wb_name" ||
		! lemano_with_timeout 30 systemctl daemon-reload </dev/null >/dev/null 2>&1; then
		lemano_wf_boot_unit_remove "$1" || :
		return 1
	fi
	lemano_fsync "$lemano_wb_file" "$lemano_wb_wants" "$lemano_unit_dir" 2>/dev/null || :
	return 0
}

# lemano_wf_boot_unit_remove ID [BOOT]: removes the boot unit of trial ID and
# its link and tells systemd, except with BOOT=1 (a boot undo): the manager
# reads the disk at its next start, and a reload during the boot has no
# purpose. It returns 0 when nothing is left of it and 1 when something could
# not be removed.
lemano_wf_boot_unit_remove() {
	lemano_wb_name=lemano-trial-boot-$1.service
	lemano_wb_file=$lemano_unit_dir/$lemano_wb_name
	lemano_wb_link=$lemano_unit_dir/sysinit.target.wants/$lemano_wb_name
	lemano_wb_had=0
	for lemano_wb_p in "$lemano_wb_link" "$lemano_wb_file" "$lemano_unit_dir/.lemano-boot-$1.tmp"; do
		if [ -e "$lemano_wb_p" ] || [ -h "$lemano_wb_p" ]; then
			lemano_wb_had=1
			rm -f -- "$lemano_wb_p" || return 1
		fi
	done
	[ "$lemano_wb_had" = 1 ] || return 0
	lemano_fsync "$lemano_unit_dir/sysinit.target.wants" "$lemano_unit_dir" 2>/dev/null || :
	if [ "${2:-}" != 1 ]; then
		lemano_with_timeout 30 systemctl daemon-reload </dev/null >/dev/null 2>&1 || return 1
	fi
	return 0
}
