# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The Swap kind's read step: one object per swap area, joined from
# /proc/swaps, the swap lines of /etc/fstab and systemd's swap units. Names
# are resolved before they are joined, so that a UUID= line and the device
# the kernel names are one object.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error Swap "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

root=${LEMANO_ROOT:-}
swaps=$root/proc/swaps
fstab=$root/etc/fstab
if [ -e "$swaps" ] && [ ! -r "$swaps" ]; then
	lemano_emit_denied Swap /proc/swaps
fi
if [ -e "$fstab" ] && [ ! -r "$fstab" ]; then
	lemano_emit_denied Swap /etc/fstab
fi

# Whether this is a container: the kernel then lists the host's swaps too.
# systemd's own detection answers where there is one; without it, the marks
# a container engine leaves.
in_container=0
if command -v systemd-detect-virt >/dev/null 2>&1; then
	if systemd-detect-virt --container --quiet >/dev/null 2>&1; then
		in_container=1
	fi
elif [ -e "$root/.dockerenv" ] || [ -e "$root/run/.containerenv" ]; then
	in_container=1
fi

# The swap units, when systemd runs.
units=
if command -v systemctl >/dev/null 2>&1 && [ -d "$root/run/systemd/system" ]; then
	if list=$(lemano_with_timeout 30 systemctl list-units --type=swap --all --plain --no-legend --no-pager 2>/dev/null); then
		names=$(printf '%s\n' "$list" | awk '$1 ~ /\.swap$/ { print $1 }')
		if [ -n "$names" ]; then
			# shellcheck disable=SC2086 # unit names hold no blank
			if ! units=$(lemano_with_timeout 30 systemctl show -p Id -p What -p FragmentPath -p SourcePath --no-pager -- $names 2>/dev/null); then
				units=
				lemano_emit_error Swap "systemctl show" "systemctl could not read the swap units"
			fi
		fi
	else
		lemano_emit_error Swap "systemctl list-units" "systemctl could not list the swap units"
	fi
fi

{
	if [ -f "$swaps" ] && [ -r "$swaps" ]; then
		awk 'NR > 1 { print "P\t" $0 }' "$swaps"
	fi
	if [ -f "$fstab" ] && [ -r "$fstab" ]; then
		awk '{ print "F\t" $0 }' "$fstab"
	fi
	if [ -n "$units" ]; then
		printf '%s\n' "$units" | awk '{ print "U\t" $0 }'
	fi
} | LEMANO_ROOT=$root LEMANO_IN_CONTAINER=$in_container awk "$lemano_awk"'
	function shq(s,   out, i) {
		out = ""
		while ((i = index(s, "\047")) > 0) {
			out = out substr(s, 1, i - 1) "\047\\\047\047"
			s = substr(s, i + 1)
		}
		return "\047" out s "\047"
	}
	# \040 as fstab and /proc/swaps escape it.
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
	function run(cmd,   x, out) {
		out = ""
		if ((cmd | getline x) > 0) out = x
		close(cmd)
		return out
	}
	# resolve(spec): the path a swap name leads to, links followed.
	function resolve(spec,   p, eq, tag, out) {
		if (spec in resolved) return resolved[spec]
		p = spec
		if (match(spec, /^(UUID|LABEL|PARTUUID|PARTLABEL)=/)) {
			eq = index(spec, "=")
			tag = tolower(substr(spec, 1, eq - 1))
			p = "/dev/disk/by-" tag "/" substr(spec, eq + 1)
		}
		out = p
		if (substr(p, 1, 1) == "/") {
			out = run("readlink -f -- " shq(root p) " 2>/dev/null")
			if (realroot != "" && index(out, realroot "/") == 1) out = substr(out, length(realroot) + 1)
			if (out == "") out = p
		}
		resolved[spec] = out
		return out
	}
	function add(id, where) {
		if (!(id in seen)) { seen[id] = 1; order[++n] = id }
		byPath[where] = id
	}
	BEGIN {
		root = ENVIRON["LEMANO_ROOT"]
		incontainer = (ENVIRON["LEMANO_IN_CONTAINER"] == "1")
		realroot = (root == "") ? "" : run("readlink -f -- " shq(root) " 2>/dev/null")
	}
	/^P\t/ {
		split(substr($0, 3), f, /[ \t]+/)
		if (f[1] == "") next
		k = unoct(f[1])
		korder[++nk] = k
		ktype[k] = f[2]; ksize[k] = f[3]; kused[k] = f[4]; kprio[k] = f[5]
		next
	}
	/^F\t/ {
		line = substr($0, 3)
		sub(/\r$/, "", line)
		sub(/^[ \t]+/, "", line)
		if (line == "" || substr(line, 1, 1) == "#") next
		c = split(line, f, /[ \t]+/)
		if (c < 3 || f[3] != "swap") next
		dev = unoct(f[1])
		if (dev == "" || (dev in fopts)) next
		fopts[dev] = (c >= 4) ? f[4] : "defaults"
		forder[++nf] = dev
		next
	}
	/^U\t/ {
		line = substr($0, 3)
		eq = index(line, "=")
		if (!eq) next
		key = substr(line, 1, eq - 1); val = substr(line, eq + 1)
		if (key == "Id") { u = val; uorder[++nu] = u; next }
		if (u == "") next
		if (key == "What") uwhat[u] = val
		if (key == "FragmentPath") ufile[u] = val
		if (key == "SourcePath") usrc[u] = val
		next
	}
	END {
		for (i = 1; i <= nf; i++) add(forder[i], resolve(forder[i]))
		for (i = 1; i <= nu; i++) if (uwhat[uorder[i]] != "") named[resolve(uwhat[uorder[i]])] = 1
		for (i = 1; i <= nk; i++) {
			r = resolve(korder[i])
			if (r in byPath) { kof[byPath[r]] = korder[i]; continue }
			# The kernel lists the swaps of every mount namespace. What
			# nothing here names belongs to another system: in a container
			# to the host, whatever its device node shows here; elsewhere
			# it is a path that exists nowhere here.
			if (!(r in named) && (incontainer || system("test -e " shq(root r)) != 0)) continue
			add(korder[i], r); kof[korder[i]] = korder[i]
		}
		for (i = 1; i <= nu; i++) {
			w = uwhat[uorder[i]]
			if (w == "") continue
			r = resolve(w)
			if (r in byPath) { if (!(byPath[r] in uof)) uof[byPath[r]] = uorder[i] }
			else { add(w, r); uof[w] = uorder[i] }
		}
		for (i = 1; i <= n; i++) {
			id = order[i]
			active = (id in kof)
			lemano_o("Swap", id, "active", active ? "true" : "false")
			lemano_o("Swap", id, "inFstab", (id in fopts) ? "true" : "false")
			origin = "kernel"
			if (id in fopts) origin = "fstab"
			else if (id in uof) origin = (ufile[uof[id]] ~ /^\/run\/systemd\/generator/) ? "generator" : "unit"
			lemano_o("Swap", id, "origin", origin)
			p = resolve(id)
			type = ""
			if (active) type = ktype[kof[id]]
			else if (substr(p, 1, 1) == "/" && system("test -f " shq(root p)) == 0) type = "file"
			else if (id ~ /^(UUID|LABEL|PARTUUID|PARTLABEL)=/ || (substr(p, 1, 1) == "/" && system("test -b " shq(root p)) == 0)) type = "partition"
			if (type != "") lemano_o("Swap", id, "type", type)
			if (active) {
				k = kof[id]
				lemano_o("Swap", id, "live.device", k)
				lemano_o("Swap", id, "live.sizeBytes", sprintf("%.0f", ksize[k] * 1024))
				lemano_o("Swap", id, "live.priority", kprio[k])
				lemano_o("Swap", id, "usage.usedBytes", sprintf("%.0f", kused[k] * 1024))
			}
			if (id in fopts) {
				lemano_o("Swap", id, "fstab.device", id)
				lemano_o("Swap", id, "fstab.options", fopts[id])
			}
			if (type == "file") {
				st = run("stat -L -c \047%s %a %U %G\047 -- " shq(root p) " 2>/dev/null")
				if (split(st, s, " ") == 4) {
					lemano_o("Swap", id, "file.sizeBytes", s[1])
					lemano_o("Swap", id, "file.mode", sprintf("%04d", s[2]))
					lemano_o("Swap", id, "file.owner", s[3])
					lemano_o("Swap", id, "file.group", s[4])
				}
			}
			if (id in uof) {
				un = uof[id]
				lemano_o("Swap", id, "unit.name", un)
				if (ufile[un] != "") lemano_o("Swap", id, "unit.file", ufile[un])
				if (usrc[un] != "") lemano_o("Swap", id, "unit.source", usrc[un])
			}
		}
	}
'
