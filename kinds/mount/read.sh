# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The Mount kind's read step. With LEMANO_OP=discover it prints one object
# per mount point: what the kernel has mounted there (findmnt, which reads
# /proc/self/mountinfo) and what /etc/fstab says about it. A mount point
# in fstab but not mounted is an object too; a host without /etc/fstab (a
# container) simply has none of those.
#
# findmnt gets its columns explicitly and prints key="value" pairs, in
# which every unsafe character is hex-escaped, so a mount point with a
# space in it is read like any other and an empty column stays empty.
#
# A mounted filesystem is recorded when it is listed in fstab, when it is
# the root, or when it is a real filesystem somewhere an administrator
# would put one. Left out as noise, because the kernel and the container
# runtimes create them and they come and go without anyone's decision:
#   - kernel and virtual filesystems (proc, sysfs, cgroup, devpts,
#     mqueue, securityfs, debugfs, tracefs, configfs, fusectl, pstore,
#     bpf, binfmt_misc, autofs, hugetlbfs, rpc_pipefs, nsfs, selinuxfs,
#     efivarfs), and overlay and squashfs (container layers, snaps);
#   - anything under /proc, /sys, /dev, /run (per-login tmpfs included),
#     /snap and the storage of container runtimes (/var/lib/docker,
#     /var/lib/containers/storage, /var/lib/containerd, /var/lib/kubelet,
#     /var/lib/lxcfs);
#   - bind mounts of single files (a container's /etc/hosts).
# swap lines of fstab are not mounts: the Swap kind reads them.
#
# An fstab line of a CIFS share can hold its password (password= or pass=,
# and password2= or pass2= for the next one during a rotation). The value
# is printed as a field of its own, which the engine keeps as a keyed
# hash; the option keeps its name in the list. The kernel's own list is
# treated the same way, in case it ever shows one.
#
# Usage (size, used, available) is read with stat -f under a time limit of
# five seconds per mount point, so a network filesystem that hangs cannot
# stall the step: after three timeouts the rest is not read and one error
# says so. It is volatile.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error Mount "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

lemano_need findmnt || exit 0

if ! live=$(lemano_with_timeout 20 findmnt -P -n -k -o TARGET,SOURCE,FSTYPE,OPTIONS 2>/dev/null); then
	lemano_emit_error Mount "findmnt" "findmnt could not list the mounts"
	exit 0
fi

root=${LEMANO_ROOT:-}
fstab=$root/etc/fstab
if [ -e "$fstab" ] && [ ! -r "$fstab" ]; then
	lemano_emit_denied Mount /etc/fstab
fi

{
	if [ -f "$fstab" ] && [ -r "$fstab" ]; then
		awk '{ print "F\t" $0 }' "$fstab"
	fi
	printf '%s\n' "$live" | awk '{ print "L\t" $0 }'
} | LEMANO_ROOT=$root awk "$lemano_awk"'
	function shq(s,   out, i) {
		out = ""
		while ((i = index(s, "\047")) > 0) {
			out = out substr(s, 1, i - 1) "\047\\\047\047"
			s = substr(s, i + 1)
		}
		return "\047" out s "\047"
	}
	# \x20 as findmnt escapes it.
	function unhex(s,   out, i, h) {
		out = ""
		while ((i = index(s, "\\x")) > 0) {
			h = substr(s, i + 2, 2)
			if (h ~ /^[0-9A-Fa-f][0-9A-Fa-f]$/) {
				out = out substr(s, 1, i - 1) sprintf("%c", hexval(h))
				s = substr(s, i + 4)
			} else {
				out = out substr(s, 1, i + 1)
				s = substr(s, i + 2)
			}
		}
		return out s
	}
	function hexval(h) {
		return index("0123456789abcdef", tolower(substr(h, 1, 1))) * 16 - 16 + index("0123456789abcdef", tolower(substr(h, 2, 1))) - 1
	}
	# \040 as fstab escapes it.
	function unoct(s,   out, i, o) {
		out = ""
		while ((i = index(s, "\\")) > 0) {
			o = substr(s, i + 1, 3)
			if (o ~ /^[0-7][0-7][0-7]$/) {
				out = out substr(s, 1, i - 1) sprintf("%c", substr(o, 1, 1) * 64 + substr(o, 2, 1) * 8 + substr(o, 3, 1))
				s = substr(s, i + 4)
			} else {
				out = out substr(s, 1, i)
				s = substr(s, i + 1)
			}
		}
		return out s
	}
	# options(t, part, opts): prints the options of mount point t for part
	# (live or fstab). The value of an option that carries a password
	# (password=, pass=, password2=, pass2=) leaves the list, which keeps
	# the option name, and is printed as a field of its own, which the
	# engine keeps as a keyed hash.
	function options(t, part, opts,   n, o, i, name, eq, out, field) {
		n = split(opts, o, ",")
		out = ""
		for (i = 1; i <= n; i++) {
			eq = index(o[i], "=")
			name = eq ? substr(o[i], 1, eq - 1) : o[i]
			field = ""
			if (eq && (name == "password" || name == "pass")) field = "password"
			if (eq && (name == "password2" || name == "pass2")) field = "password2"
			if (field != "") {
				if (!((t, part, field) in sealed)) lemano_o("Mount", t, part "." field, substr(o[i], eq + 1))
				sealed[t, part, field] = 1
				o[i] = name
			}
			out = (i == 1) ? o[i] : out "," o[i]
		}
		lemano_o("Mount", t, part ".options", out)
	}
	function under(path, dir) {
		return path == dir || index(path, dir "/") == 1
	}
	function noise(target, fstype,   i, n, dirs) {
		if (index(pseudo, " " fstype " ")) return 1
		n = split("/proc /sys /dev /run /snap /var/lib/docker /var/lib/containers/storage /var/lib/containerd /var/lib/kubelet /var/lib/lxcfs", dirs, " ")
		for (i = 1; i <= n; i++) if (under(target, dirs[i])) return 1
		return 0
	}
	# A directory (a bind mount of one file is not a mount point worth
	# listing). Network filesystems are not asked: a stale one can hang.
	function isdir(target, fstype) {
		if (fstype ~ /^(nfs|nfs4|cifs|smb3|smbfs|ceph|glusterfs|9p|fuse\..*)$/) return 1
		return system("test -d " shq(root target)) == 0
	}
	# measure(target): stat prints one line when it works and nothing when
	# it fails; the command line ends with a line "rc=<status>".
	function measure(target,   cmd, line, rc, n, x, v, bs, total, free, avail) {
		if (timeouts >= 3) { skipped++; return }
		cmd = "timeout -k 1 5 stat -f -c \047%S %b %f %a\047 -- " shq(root target) " 2>/dev/null; echo \"rc=$?\""
		line = ""
		rc = ""
		n = 0
		while ((cmd | getline x) > 0) {
			n++
			if (n == 1) line = x
			rc = x
		}
		close(cmd)
		if (n == 1) line = ""
		if (rc == "rc=124" || rc == "rc=137") { timeouts++; skipped++; return }
		if (rc != "rc=0" || split(line, v, " ") != 4) return
		bs = v[1]; total = v[2]; free = v[3]; avail = v[4]
		lemano_o("Mount", target, "usage.sizeBytes", sprintf("%.0f", bs * total))
		lemano_o("Mount", target, "usage.usedBytes", sprintf("%.0f", bs * (total - free)))
		lemano_o("Mount", target, "usage.availBytes", sprintf("%.0f", bs * avail))
	}
	BEGIN {
		root = ENVIRON["LEMANO_ROOT"]
		pseudo = " proc sysfs cgroup cgroup2 devpts devtmpfs mqueue securityfs debugfs tracefs configfs fusectl pstore bpf binfmt_misc autofs hugetlbfs rpc_pipefs nsfs selinuxfs efivarfs overlay squashfs "
	}
	/^F\t/ {
		line = substr($0, 3)
		sub(/\r$/, "", line)
		sub(/^[ \t]+/, "", line)
		if (line == "" || substr(line, 1, 1) == "#") next
		n = split(line, f, /[ \t]+/)
		if (n < 4 || f[3] == "swap") next
		target = unoct(f[2])
		if (length(target) > 1) sub(/\/+$/, "", target)
		if (target == "" || (target in fdev)) next
		forder[++nf] = target
		fdev[target] = unoct(f[1]); ftype[target] = f[3]; fopts[target] = f[4]
		fdump[target] = (n >= 5 && f[5] ~ /^[0-9]+$/) ? f[5] : 0
		fpass[target] = (n >= 6 && f[6] ~ /^[0-9]+$/) ? f[6] : 0
		next
	}
	/^L\t/ {
		s = substr($0, 3)
		delete kv
		while (match(s, /[A-Z-]+="[^"]*"/)) {
			pair = substr(s, RSTART, RLENGTH)
			s = substr(s, RSTART + RLENGTH)
			eq = index(pair, "=")
			kv[substr(pair, 1, eq - 1)] = unhex(substr(pair, eq + 2, length(pair) - eq - 2))
		}
		t = kv["TARGET"]
		if (t == "") next
		# A mount point covered by a later mount is listed twice; the
		# last one is what is visible.
		if (!(t in ldev)) lorder[++nl] = t
		ldev[t] = kv["SOURCE"]; ltype[t] = kv["FSTYPE"]; lopts[t] = kv["OPTIONS"]
		next
	}
	END {
		for (i = 1; i <= nf; i++) done[forder[i]] = 1
		for (i = 1; i <= nl; i++) {
			t = lorder[i]
			if (!(t in done) && t != "/") {
				if (noise(t, ltype[t]) || !isdir(t, ltype[t])) continue
			}
			if (!(t in done)) { done[t] = 1; forder[++nf] = t }
		}
		for (i = 1; i <= nf; i++) {
			t = forder[i]
			lemano_o("Mount", t, "mounted", (t in ldev) ? "true" : "false")
			lemano_o("Mount", t, "inFstab", (t in fdev) ? "true" : "false")
			if (t in ldev) {
				lemano_o("Mount", t, "live.device", ldev[t])
				lemano_o("Mount", t, "live.fstype", ltype[t])
				options(t, "live", lopts[t])
			}
			if (t in fdev) {
				lemano_o("Mount", t, "fstab.device", fdev[t])
				lemano_o("Mount", t, "fstab.fstype", ftype[t])
				options(t, "fstab", fopts[t])
				lemano_o("Mount", t, "fstab.dump", fdump[t])
				lemano_o("Mount", t, "fstab.pass", fpass[t])
			}
			if (t in ldev) measure(t)
		}
		if (skipped) lemano_e("Mount", "usage", "usage not read for " skipped " mount point(s): statfs did not answer in time")
	}
'
