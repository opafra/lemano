# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The undo script of a trial. The write step copies it, with the helper
# library and the file helpers in front of it and three assignments
# (lemano_undo_dir, the trial folder, lemano_undo_id and lemano_unit_dir,
# the folder of persistent units), to undo.sh in the trial folder, and a
# timer runs it as root when the window ends, or the trial's boot unit when
# the machine restarted before it did:
#
#   /var/lib/lemano/trial/<id>/undo.sh
#
# It puts back what the folder holds: each file as it was (content, owner,
# group, mode), or removes a file the revert created; each sysctl key at its
# previous value. Then, before any reload, it checks the restored sshd
# configuration with sshd -t and the sudoers files with visudo -c, and
# reloads the units the revert reloaded. It removes the folder when all of
# that went well, and itself with it; otherwise the folder stays for a
# person to read, and the failures go to standard error (the journal, under
# systemd).
#
# The first thing it does is to take the pending marker (it ends as
# running; failed when the undo did not finish, which a later undo takes up). A confirmation
# takes the marker first when it wins, and then this script stops at once;
# when this script wins, the confirmation finds the marker gone and says so.
# Then it removes the trial's boot unit, so that it runs at most once.
#
# Run with --boot, by the trial's boot unit, the script neither reloads a
# unit, which would wait for a job on a unit ordered after it and stall the
# boot, nor sets a sysctl key: the units start afterwards on the restored
# files, and the boot unit is ordered before systemd-sysctl, which applies
# the restored sysctl files.
# shellcheck disable=SC2154 # lemano_undo_dir, lemano_undo_id, lemano_unit_dir and the helper library come first

set -u
LC_ALL=C
export LC_ALL
PATH=${PATH:-/usr/bin:/bin}:/usr/local/sbin:/usr/sbin:/sbin
export PATH
umask 077

lemano_undo_log() {
	printf 'lemano trial %s: %s\n' "$lemano_undo_id" "$1" >&2
}

# lemano_undo_tidy: removes the trial folder, and the folder above it when
# that one is Lemano's own and now empty.
lemano_undo_tidy() {
	case $lemano_undo_dir in
	*/"$lemano_undo_id") ;;
	*) return 1 ;;
	esac
	rm -rf -- "$lemano_undo_dir"
	lemano_ut_trial=${lemano_undo_dir%/*}
	lemano_ut_parent=${lemano_ut_trial%/*}
	if [ -d "$lemano_ut_trial" ] && [ -z "$(ls -A "$lemano_ut_trial")" ]; then
		rmdir -- "$lemano_ut_trial"
		case $lemano_ut_parent in
		*/lemano)
			if [ -d "$lemano_ut_parent" ] && [ -z "$(ls -A "$lemano_ut_parent")" ]; then
				rmdir -- "$lemano_ut_parent"
			fi
			;;
		esac
	fi
}

if ! mv -- "$lemano_undo_dir/pending" "$lemano_undo_dir/running"; then
	# Confirmed, or already running.
	exit 0
fi

lemano_undo_failed=0
lemano_undo_booting=0
[ "${1:-}" = --boot ] && lemano_undo_booting=1
if ! lemano_wf_boot_unit_remove "$lemano_undo_id" "$lemano_undo_booting"; then
	lemano_undo_log "could not remove the unit that undoes the trial at boot"
	lemano_undo_failed=1
fi
lemano_undo_sshd=0
lemano_undo_sudoers=0

# Files, in the order the revert wrote them.
for lemano_undo_meta in "$lemano_undo_dir"/e*.meta; do
	[ -e "$lemano_undo_meta" ] || continue
	lemano_m_path='' lemano_m_kind='' lemano_m_uid='' lemano_m_gid='' lemano_m_mode=''
	# shellcheck disable=SC1090 # written by the write step, plain tokens
	. "$lemano_undo_meta"
	lemano_undo_path=$(printf '%s' "$lemano_m_path" | base64 -d && printf x) || lemano_undo_path=x
	lemano_undo_path=${lemano_undo_path%x}
	if [ -z "$lemano_undo_path" ]; then
		lemano_undo_log "an entry has no path"
		lemano_undo_failed=1
		continue
	fi
	case $lemano_undo_path in
	/etc/ssh/sshd_config | /etc/ssh/sshd_config.d/*) lemano_undo_sshd=1 ;;
	/etc/sudoers | /etc/sudoers.d/*) lemano_undo_sudoers=1 ;;
	esac
	case $lemano_m_kind in
	file)
		lemano_undo_data=${lemano_undo_meta%.meta}.data
		lemano_undo_b64=$(base64 <"$lemano_undo_data" | tr -d '\n') || lemano_undo_b64=
		[ -n "$lemano_undo_b64" ] || lemano_undo_b64=-
		lemano_undo_sum=$(sha256sum <"$lemano_undo_data") || lemano_undo_sum=
		lemano_undo_sum=${lemano_undo_sum%% *}
		# The file is put back whatever it has become: this is the undo.
		if ! lemano_write_file "$lemano_undo_path" "$lemano_m_uid" "$lemano_m_gid" "$lemano_m_mode" - any "$lemano_undo_sum" "$lemano_undo_b64"; then
			lemano_undo_log "could not restore a file: $lemano_wf_reason"
			lemano_undo_failed=1
		fi
		;;
	absent)
		if ! lemano_delete_file "$lemano_undo_path" any && [ "$lemano_wf_status" != skipped ]; then
			lemano_undo_log "could not remove a file the revert created: $lemano_wf_reason"
			lemano_undo_failed=1
		fi
		;;
	*)
		lemano_undo_log "an entry has an unknown kind"
		lemano_undo_failed=1
		;;
	esac
done

# Sysctl keys.
for lemano_undo_meta in "$lemano_undo_dir"/s*.meta; do
	[ -e "$lemano_undo_meta" ] || continue
	lemano_m_key='' lemano_m_value=''
	# shellcheck disable=SC1090 # written by the write step, plain tokens
	. "$lemano_undo_meta"
	lemano_undo_value=$(printf '%s' "$lemano_m_value" | base64 -d && printf x) || lemano_undo_value=x
	lemano_undo_value=${lemano_undo_value%x}
	[ "$lemano_undo_booting" = 0 ] || continue
	if ! sysctl -w "$lemano_m_key=$lemano_undo_value" </dev/null >/dev/null; then
		lemano_undo_log "could not set a sysctl key back"
		lemano_undo_failed=1
	fi
done

# Checks before any reload.
lemano_undo_sshd_ok=1
if [ "$lemano_undo_sshd" = 1 ] || grep -qE '^(ssh|sshd)\.service$' "$lemano_undo_dir/reload"; then
	if ! lemano_wf_sshd_t; then
		lemano_undo_sshd_ok=0
		lemano_undo_log "sshd -t does not pass on the restored configuration: sshd was not reloaded"
		lemano_undo_failed=1
	fi
fi
if [ "$lemano_undo_sudoers" = 1 ]; then
	if ! visudo -c </dev/null >/dev/null 2>&1; then
		lemano_undo_log "visudo -c does not pass on the restored sudoers files"
		lemano_undo_failed=1
	fi
fi

# Reloads.
while read -r lemano_undo_unit; do
	[ -n "$lemano_undo_unit" ] || continue
	[ "$lemano_undo_booting" = 0 ] || continue
	case $lemano_undo_unit in
	ssh.service | sshd.service)
		[ "$lemano_undo_sshd_ok" = 1 ] || continue
		;;
	esac
	case $lemano_undo_unit in
	ssh.service | sshd.service)
		lemano_undo_ok=0
		lemano_wf_restart_ssh "$lemano_undo_unit" </dev/null || lemano_undo_ok=1
		;;
	ufw.service)
		# Not enabled (2) leaves nothing to load.
		lemano_undo_ok=0
		lemano_wf_ufw_reload || [ $? = 2 ] || lemano_undo_ok=1
		;;
	*)
		lemano_undo_ok=0
		systemctl reload -- "$lemano_undo_unit" </dev/null >/dev/null || lemano_undo_ok=1
		;;
	esac
	if [ "$lemano_undo_ok" != 0 ]; then
		lemano_undo_log "could not reload $lemano_undo_unit"
		lemano_undo_failed=1
	fi
done <"$lemano_undo_dir/reload"

if [ "$lemano_undo_failed" = 0 ]; then
	lemano_undo_tidy
	exit 0
fi
# The marker says the undo ended without finishing: a later pass reports
# the trial, and an undo run again takes it up.
mv -- "$lemano_undo_dir/running" "$lemano_undo_dir/failed" 2>/dev/null || :
lemano_undo_log "not everything could be undone; the trial folder $lemano_undo_dir was kept"
exit 1
