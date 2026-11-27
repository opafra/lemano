#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Reads on the lab's virtual machine the kinds that containers cannot
# test faithfully (FirewallRule, Mount, Swap and Sysctl, marked needsVM in
# their kind.yaml), and checks that a password hidden in a CIFS mount never
# reaches the store or anything the binary prints. The virtual machine is
# the one lab/vm/seed.sh prepares, booted from a Debian 12 cloud image.
#
# Usage, from anywhere (the repository is found from this file):
#
#   sh lab/vm/kinds.sh provision [PORT]   install what the kinds read:
#                                         nftables and cifs-utils
#   sh lab/vm/kinds.sh check [PORT]       the scenario below
#
# PORT is the VM's SSH port on this machine, 2222 by default. The check
# needs bin/lemano (make build), ssh, jq and the VM running; it writes its
# store and its output files into a temporary folder it removes at the end,
# and changes the VM without putting it back: the VM is thrown away after
# the run.
#
# The check:
#   1. a first pass reads Mount, Sysctl and FirewallRule on the VM;
#   2. on the VM, a persisted kernel parameter, an nftables table with
#      commented rules, and a CIFS share mounted from a Samba server on the
#      VM itself, with its password in /etc/fstab (password=MARKER) and
#      given to mount, and a swap file turned on and listed in fstab, are
#      added;
#   3. a second pass lists exactly these as changes: the parameter as
#      changed, the rules, the mount and the swap as added, the swap in
#      use;
#   4. neither the kernel's options of the mount (/proc/mounts) nor the
#      store, nor any output of the binary, holds MARKER.
#
# When the VM's kernel has no cifs module, the mount is not attempted and
# the check says so: the password then stays in /etc/fstab only, which
# the store, the output and the fstab part of the Mount kind are still
# checked against.
set -eu

command=${1:-}
port=${2:-2222}
case "$command" in
provision | check) ;;
*)
	echo "usage: sh lab/vm/kinds.sh provision|check [PORT]" >&2
	exit 2
	;;
esac
case "$port" in
'' | *[!0-9]*) echo "lab/vm/kinds.sh: PORT must be a number, got '$port'" >&2; exit 2 ;;
esac

cd "$(dirname "$0")/../.."
state=lab/.state/vm
key=$state/id_ed25519
[ -f "$key" ] || { echo "lab/vm/kinds.sh: no $key: run lab/vm/seed.sh first" >&2; exit 1; }

# vm COMMAND [ARG]...: runs a command on the VM as the lemano account. The
# host key is not checked: the VM is new at every run and reached over the
# loopback; the pass under test pins the key itself.
vm() {
	ssh -i "$key" -p "$port" \
		-o BatchMode=yes -o IdentitiesOnly=yes -o ConnectTimeout=10 \
		-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR \
		lemano@127.0.0.1 "$@"
}

if [ "$command" = provision ]; then
	vm sudo sh -s <<'EOF'
set -eu
export DEBIAN_FRONTEND=noninteractive
apt-get update --quiet </dev/null
apt-get install --yes --quiet nftables cifs-utils </dev/null
EOF
	echo "lab/vm/kinds.sh: nftables and cifs-utils installed on the VM"
	exit 0
fi

bin=$PWD/bin/lemano
[ -x "$bin" ] || { echo "lab/vm/kinds.sh: no $bin: run make build first" >&2; exit 1; }
command -v jq >/dev/null 2>&1 || { echo "lab/vm/kinds.sh: jq is needed" >&2; exit 1; }

fail() {
	echo "lab/vm/kinds.sh: FAILED: $*" >&2
	exit 1
}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/home" "$work/config" "$work/data"
lemano() {
	HOME=$work/home XDG_CONFIG_HOME=$work/config XDG_DATA_HOME=$work/data LANG=C "$bin" "$@"
}

# The password to hide: random, so that nothing else can contain it.
marker=LemanoCifs$(od -An -N12 -tx1 /dev/urandom | tr -d ' \n')

# json FILE FILTER: true when the jq filter holds for the file.
json() {
	jq -e "$2" "$1" >/dev/null
}

lemano init >"$work/init.txt"

# 1. The first pass.
lemano discover lab-vm -f "$state" --accept-new-host-key -o json >"$work/pass0.json" ||
	fail "the first pass did not complete (exit $?)"
json "$work/pass0.json" '.results[0] | .generation == 0 and (.coverage.kindsFailed | length) == 0' ||
	fail "the first pass has no generation 0, or a kind failed: $(jq -c '.results[0] | {generation, coverage}' "$work/pass0.json")"
# A fresh image may have no firewall rules yet: FirewallRule must be read,
# and step 3 checks the rules added in step 2.
json "$work/pass0.json" '.results[0].coverage | (.kindsRead | index("FirewallRule")) != null' ||
	fail "FirewallRule was not read on the VM: $(jq -c '.results[0].coverage' "$work/pass0.json")"
for kind in Mount Sysctl; do
	json "$work/pass0.json" ".results[0].coverage | (.kindsRead | index(\"$kind\")) != null and (.objects.$kind // 0) > 0" ||
		fail "$kind was not read on the VM, or found nothing: $(jq -c '.results[0].coverage' "$work/pass0.json")"
done
echo "first pass: FirewallRule, Mount and Sysctl read"

# 2. The changes on the VM. The password goes in on standard input, never
# on a command line.
{
	printf 'marker=%s\n' "$marker"
	cat <<'EOF'
set -eu
export DEBIAN_FRONTEND=noninteractive

# A persisted and live kernel parameter.
printf 'vm.swappiness = 17\n' >/etc/sysctl.d/99-lemano-vm.conf
sysctl -w vm.swappiness=17 >/dev/null

# Rules of nftables, named by their comments. The chain accepts by
# policy, so the VM stays reachable.
nft -f - <<'RULES'
table inet lemano_vm {
	chain input {
		type filter hook input priority 0; policy accept;
		tcp dport 22 accept comment "lemano-vm-ssh"
		tcp dport 8080 accept comment "lemano-vm-allow"
	}
}
RULES

# A CIFS share on the VM itself, and its line in fstab with the password.
apt-get install --yes --quiet samba </dev/null >/dev/null
useradd --system --no-create-home --shell /usr/sbin/nologin labshare
mkdir -p /srv/lemano-share /mnt/lemano-cifs
chown labshare /srv/lemano-share
cat >>/etc/samba/smb.conf <<'SMB'

[lemano]
   path = /srv/lemano-share
   valid users = labshare
   read only = no
SMB
printf '%s\n%s\n' "$marker" "$marker" | smbpasswd -a -s labshare >/dev/null
systemctl restart smbd </dev/null
printf '//127.0.0.1/lemano /mnt/lemano-cifs cifs vers=3.0,username=labshare,password=%s,noauto 0 0\n' "$marker" >>/etc/fstab

mounted=no
if modprobe cifs 2>/dev/null; then
	mount /mnt/lemano-cifs </dev/null
	mounted=yes
fi
echo "mounted=$mounted"
# What the kernel lists for the mount.
if [ "$mounted" = yes ]; then
	if grep -F -- "$marker" /proc/mounts >/dev/null; then
		echo "kernel-shows-password=yes"
	else
		echo "kernel-shows-password=no"
	fi
fi
grep -c -F -- "password=$marker" /etc/fstab | sed 's/^/fstab-lines=/'

# A swap file, turned on and listed in fstab.
dd if=/dev/zero of=/var/lemano-vm-swap bs=1M count=16 2>/dev/null
chmod 0600 /var/lemano-vm-swap
mkswap /var/lemano-vm-swap >/dev/null
swapon /var/lemano-vm-swap
printf '/var/lemano-vm-swap none swap sw 0 0\n' >>/etc/fstab
EOF
} | vm sudo sh -s >"$work/vm.txt" || fail "changing the VM failed"

grep -q '^fstab-lines=1$' "$work/vm.txt" || fail "the password is not in the VM's fstab, so the check would prove nothing"
if grep -q '^mounted=yes$' "$work/vm.txt"; then
	echo "the share is mounted on the VM"
	if grep -q '^kernel-shows-password=yes$' "$work/vm.txt"; then
		echo "::warning::the kernel lists the CIFS password in /proc/mounts; Lemano keeps it out of the store"
	else
		echo "the kernel's options of the mount do not show the password"
	fi
else
	echo "::warning::no cifs module on the VM's kernel: the share was not mounted, the mount was only listed in fstab"
fi

# 3. The second pass lists these changes.
lemano discover lab-vm -f "$state" -o json >"$work/pass1.json" ||
	fail "the second pass did not complete (exit $?)"
json "$work/pass1.json" '.results[0].generation == 1' ||
	fail "the second pass wrote no generation 1: $(jq -c '.results[0]' "$work/pass1.json")"
expect() {
	json "$work/pass1.json" ".results[0].objects.$1 | index(\"$2\") != null" ||
		fail "the second pass does not list $2 among the $1 objects: $(jq -c '.results[0].objects' "$work/pass1.json")"
}
expect changed Sysctl/vm.swappiness
expect added FirewallRule/lemano-vm-allow
expect added FirewallRule/lemano-vm-ssh
expect added Mount//mnt/lemano-cifs
expect added Swap//var/lemano-vm-swap
lemano state list lab-vm --kind Swap -o json >"$work/swap.json"
json "$work/swap.json" '[.. | objects | select(.id? == "/var/lemano-vm-swap") | .status | select(.active == true and .origin == "fstab" and .type == "file")] | length == 1' ||
	fail "the swap file is not read as in use from fstab: $(jq -c . "$work/swap.json")"
echo "second pass: the parameter changed; the rules, the mount and the swap added; the swap in use"

# 4. The password is nowhere: not in what the binary prints, not in the
# store (nor its write-ahead log), not in the diff, the history or the
# target's status.
lemano diff lab-vm 0 1 >"$work/diff.txt"
lemano diff lab-vm 0 1 -o json >"$work/diff.json"
lemano history lab-vm --passes >"$work/history.txt"
lemano target show lab-vm -o json >"$work/target.json"
lemano verify lab-vm >"$work/verify.txt" || fail "verify does not pass after two passes"
if grep -rqF -- "$marker" "$work"; then
	fail "the password reaches the store or an output: $(grep -rlF -- "$marker" "$work" | tr '\n' ' ')"
fi
echo "the password is in neither the store nor any output"
echo "lab/vm/kinds.sh: ok"
