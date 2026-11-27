# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The FirewallRule kind's read step. With LEMANO_OP=discover it prints one
# object per firewall rule, and one per default policy, from three views:
#
#   nftables   every rule and base chain of the kernel's ruleset, from
#              nft -j list ruleset (rules that iptables-nft or a front end
#              wrote are in it too)
#   ufw        the rules and defaults ufw keeps, read from its files when
#              ufw is enabled or its rules are loaded; whether they are
#              loaded is taken from the live ruleset, as ufw decides it:
#              its ufw-user-input chain is there
#   firewalld  the zones' services, ports and rules, from firewall-cmd
#              when firewalld runs
#
# A rule is identified by its comment when it has one (printable ASCII);
# else by (direction, protocol, port, source) when it maps onto that
# tuple; else by where it lives and a short hash of its normalised
# expression: handles, counters and positions are left out of the hash. A
# second rule with an identity already taken gets "#2", "#3"... A base
# chain with a default policy is an object of its own: its identity is
# the chain's, ending in "/", which no rule's can.
#
# Nothing is written on the host: nft and firewall-cmd only read, and ufw's
# files are read directly, because the ufw command takes a lock.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154,SC2016 # lemano_awk comes from the helper library; the awk programs are in single quotes on purpose

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error FirewallRule "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

lemano_need sha256sum || exit 0

root=${LEMANO_ROOT:-}
nl="
"
is_root=0
if [ "$(id -u)" = 0 ]; then
	is_root=1
fi

# ---------------------------------------------------------------------
# The nftables view. The awk program reads the JSON of nft -j list
# ruleset and prints one X line per entry (the columns are listed above
# the final program). Strings lose their control characters, so no value
# can break a line.
# ---------------------------------------------------------------------
nft_awk='
function skipws(   ch) {
	while (P <= N) {
		ch = substr(J, P, 1)
		if (ch != " " && ch != "\n" && ch != "\t" && ch != "\r") break
		P++
	}
}
function hexval(h,   i, v, d) {
	v = 0
	h = tolower(h)
	for (i = 1; i <= length(h); i++) {
		d = index("0123456789abcdef", substr(h, i, 1)) - 1
		if (d < 0) return 65533
		v = v * 16 + d
	}
	return v
}
function utf8(cp) {
	if (cp < 128) return (cp < 32 || cp == 127) ? " " : sprintf("%c", cp)
	if (cp < 2048) return sprintf("%c%c", 192 + int(cp / 64), 128 + cp % 64)
	if (cp >= 55296 && cp <= 57343) cp = 65533
	return sprintf("%c%c%c", 224 + int(cp / 4096), 128 + int(cp / 64) % 64, 128 + cp % 64)
}
# A string starts at a double quote. Escapes are decoded; control
# characters become spaces.
function pstr(   out, ch, e) {
	P++
	out = ""
	while (P <= N) {
		ch = substr(J, P, 1)
		if (ch == "\"") { P++; return out }
		if (ch == "\\") {
			P++
			e = substr(J, P, 1)
			if (e == "u") {
				out = out utf8(hexval(substr(J, P + 1, 4)))
				P += 4
			} else if (e == "n" || e == "t" || e == "r" || e == "b" || e == "f") {
				out = out " "
			} else {
				out = out e
			}
		} else if (ch < " " || ch == "\177") {
			out = out " "
		} else {
			out = out ch
		}
		P++
	}
	return out
}
# Values are nodes: T is the type (o object, a array, s string, n number,
# b boolean, z null), V the text of a scalar, NK the number of children,
# CK and CV the key and node of child i.
function pval(   ch, id, k, w) {
	skipws()
	ch = substr(J, P, 1)
	id = ++NN
	if (ch == "{") {
		T[id] = "o"
		NK[id] = 0
		P++
		skipws()
		if (substr(J, P, 1) == "}") { P++; return id }
		while (P <= N) {
			skipws()
			k = ++NK[id]
			CK[id, k] = pstr()
			skipws()
			P++
			CV[id, k] = pval()
			skipws()
			ch = substr(J, P, 1)
			P++
			if (ch == "}") break
		}
		return id
	}
	if (ch == "[") {
		T[id] = "a"
		NK[id] = 0
		P++
		skipws()
		if (substr(J, P, 1) == "]") { P++; return id }
		while (P <= N) {
			k = ++NK[id]
			CV[id, k] = pval()
			skipws()
			ch = substr(J, P, 1)
			P++
			if (ch == "]") break
		}
		return id
	}
	if (ch == "\"") {
		T[id] = "s"
		V[id] = pstr()
		return id
	}
	w = ""
	while (P <= N) {
		ch = substr(J, P, 1)
		if (ch == "," || ch == "}" || ch == "]" || ch == " " || ch == "\n" || ch == "\t" || ch == "\r") break
		w = w ch
		P++
	}
	if (w == "null") T[id] = "z"
	else if (w == "true" || w == "false") { T[id] = "b"; V[id] = w }
	else { T[id] = "n"; V[id] = w }
	return id
}
function child(id, key,   i) {
	if (!id || T[id] != "o") return 0
	for (i = 1; i <= NK[id]; i++) if (CK[id, i] == key) return CV[id, i]
	return 0
}
function str(id) {
	if (id && (T[id] == "s" || T[id] == "n" || T[id] == "b")) return V[id]
	return ""
}
function sortedkeys(id, keys,   i, j, n, tmp) {
	n = NK[id]
	for (i = 1; i <= n; i++) keys[i] = CK[id, i]
	for (i = 2; i <= n; i++) {
		tmp = keys[i]
		for (j = i - 1; j >= 1 && keys[j] > tmp; j--) keys[j + 1] = keys[j]
		keys[j + 1] = tmp
	}
	return n
}
# The arguments of a statement or expression, without its name: scalars
# as they are, arrays as a list, objects as key=value pairs in key order.
function args(id,   s, i, n, keys) {
	if (T[id] == "s" || T[id] == "n" || T[id] == "b") return V[id]
	if (T[id] == "z") return ""
	s = ""
	if (T[id] == "a") {
		for (i = 1; i <= NK[id]; i++) s = s (i > 1 ? "," : "") R(CV[id, i])
		return s
	}
	n = sortedkeys(id, keys)
	for (i = 1; i <= n; i++) s = s (i > 1 ? "," : "") keys[i] "=" R(child(id, keys[i]))
	return s
}
function payload(b) {
	if (str(child(b, "protocol")) != "") return str(child(b, "protocol")) " " str(child(b, "field"))
	return "@" str(child(b, "base")) "," str(child(b, "offset")) "," str(child(b, "len"))
}
# R renders a node as normalised text: operands the way nft writes them,
# a statement as its name and arguments.
function R(id,   k, b, s, i, d) {
	if (T[id] == "s" || T[id] == "n" || T[id] == "b") return V[id]
	if (T[id] == "z") return ""
	if (T[id] == "a") return "{" args(id) "}"
	if (NK[id] == 1) {
		k = CK[id, 1]
		b = CV[id, 1]
		if (k == "payload") return payload(b)
		if (k == "meta") return "meta " str(child(b, "key"))
		if (k == "ct") {
			d = str(child(b, "dir"))
			return "ct " (d != "" ? d " " : "") str(child(b, "key"))
		}
		if (k == "prefix") return str(child(b, "addr")) "/" str(child(b, "len"))
		if (k == "range") return R(CV[b, 1]) "-" R(CV[b, 2])
		if (k == "set") return R(b)
		if (k == "concat") {
			s = ""
			for (i = 1; i <= NK[b]; i++) s = s (i > 1 ? " . " : "") R(CV[b, i])
			return s
		}
		if (k == "match") {
			s = str(child(b, "op"))
			return R(child(b, "left")) (s == "==" ? "" : " " s) " " R(child(b, "right"))
		}
		if (k == "jump" || k == "goto") return k " " str(child(b, "target"))
		if (T[b] == "z") return k
		return k "(" args(b) ")"
	}
	return "(" args(id) ")"
}
function isverdict(name) {
	return name == "accept" || name == "drop" || name == "reject" || name == "jump" || name == "goto" ||
		name == "return" || name == "continue" || name == "queue" || name == "dnat" || name == "snat" ||
		name == "masquerade" || name == "redirect" || name == "tproxy" || name == "notrack"
}
# The text of a prefix or an address operand, or "" when it is neither.
function addrof(id) {
	if (T[id] == "s") return V[id]
	if (T[id] == "o" && NK[id] == 1 && CK[id, 1] == "prefix")
		return str(child(CV[id, 1], "addr")) "/" str(child(CV[id, 1], "len"))
	return ""
}
function emit(entry, scope, pos, fam, tab, chain, hook, ctype, prio, policy, expr, action, comment, dir, proto, port, src, handle, packets, bytes, tuple) {
	printf "X\tnftables\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t\t%s\t%s\t%s\t%s\n",
		entry, scope, pos, fam, tab, chain, hook, ctype, prio, policy, expr, action, comment, dir, proto, port, src, handle, packets, bytes, tuple
}
{ J = J $0 "\n" }
END {
	N = length(J)
	P = 1
	root = pval()
	list = child(root, "nftables")
	if (!list || T[list] != "a") { print "BAD"; exit 1 }
	for (i = 1; i <= NK[list]; i++) {
		item = CV[list, i]
		if (NK[item] != 1) continue
		kind = CK[item, 1]
		b = CV[item, 1]
		if (kind == "chain") {
			key = str(child(b, "family")) SUBSEP str(child(b, "table")) SUBSEP str(child(b, "name"))
			CHOOK[key] = str(child(b, "hook"))
			if (CHOOK[key] != "") {
				emit("policy", str(child(b, "family")) "/" str(child(b, "table")) "/" str(child(b, "name")), "",
					str(child(b, "family")), str(child(b, "table")), str(child(b, "name")), CHOOK[key],
					str(child(b, "type")), str(child(b, "prio")), str(child(b, "policy")), "", "", "", "", "", "", "", "", "", "", 0)
			}
		}
	}
	for (i = 1; i <= NK[list]; i++) {
		item = CV[list, i]
		if (NK[item] != 1 || CK[item, 1] != "rule") continue
		b = CV[item, 1]
		fam = str(child(b, "family"))
		tbl = str(child(b, "table"))
		chain = str(child(b, "chain"))
		key = fam SUBSEP tbl SUBSEP chain
		POS[key]++
		hook = CHOOK[key]
		dir = (hook == "input") ? "in" : (hook == "output") ? "out" : ""
		ex = child(b, "expr")
		expr = ""
		action = ""
		packets = ""
		bytes = ""
		clean = (dir != "")
		hasport = 0
		hassrc = 0
		proto = ""
		port = ""
		src = ""
		n = NK[ex]
		lastname = ""
		for (j = 1; j <= n; j++) {
			el = CV[ex, j]
			if (NK[el] != 1) { clean = 0; continue }
			name = CK[el, 1]
			body = CV[el, 1]
			if (name == "counter") {
				packets = str(child(body, "packets"))
				bytes = str(child(body, "bytes"))
				continue
			}
			expr = expr (expr != "" ? " " : "") R(el)
			lastname = name
			action = isverdict(name) ? name : ""
			if (name == "match") {
				op = str(child(body, "op"))
				left = child(body, "left")
				right = child(body, "right")
				lp = child(left, "payload")
				lproto = str(child(lp, "protocol"))
				lfield = str(child(lp, "field"))
				if ((lproto == "tcp" || lproto == "udp") && lfield == "dport" && op == "==" && !hasport) {
					if (T[right] == "n") port = V[right]
					else if (T[right] == "o" && NK[right] == 1 && CK[right, 1] == "range") port = R(CV[CV[right, 1], 1]) "-" R(CV[CV[right, 1], 2])
					else clean = 0
					hasport = 1
					proto = lproto
				} else if ((lproto == "ip" || lproto == "ip6") && lfield == "saddr" && op == "==" && dir == "in" && !hassrc) {
					src = addrof(right)
					if (src == "") clean = 0
					hassrc = 1
				} else {
					clean = 0
				}
			} else if (name != "accept" && name != "drop" && name != "reject") {
				clean = 0
			}
		}
		# A rule maps onto the tuple when it only matches one destination
		# port (and, on input, a source address) and ends in a verdict.
		if (!(lastname == "accept" || lastname == "drop" || lastname == "reject") || !hasport) clean = 0
		emit("rule", fam "/" tbl "/" chain, POS[key], fam, tbl, chain, "", "", "", "", expr, action, str(child(b, "comment")),
			clean ? dir : "", clean ? proto : "", clean ? port : "", clean ? src : "", str(child(b, "handle")), packets, bytes, clean ? 1 : 0)
	}
}
'

# ---------------------------------------------------------------------
# The ufw view: ufw's own files, in the order ufw numbers its rules.
# ---------------------------------------------------------------------
ufw_awk='
function hexval(h,   i, v, d) {
	v = 0
	h = tolower(h)
	for (i = 1; i <= length(h); i++) {
		d = index("0123456789abcdef", substr(h, i, 1)) - 1
		if (d < 0) return -1
		v = v * 16 + d
	}
	return v
}
function unhex(s,   out, i, v) {
	out = ""
	for (i = 1; i + 1 <= length(s); i += 2) {
		v = hexval(substr(s, i, 2))
		if (v < 0) return ""
		out = out ((v < 32 || v == 127) ? " " : sprintf("%c", v))
	}
	return out
}
BEGIN { fam = "ip"; pos = 0 }
/^###FAMILY6###/ { fam = "ip6"; next }
index($0, "### tuple ### ") != 1 { next }
{
	s = substr($0, 15)
	n = split(s, t, " ")
	comment = ""
	if (substr(t[n], 1, 8) == "comment=") {
		comment = unhex(substr(t[n], 9))
		n--
	}
	if (n < 7) next
	pos++
	action = t[1]
	route = 0
	if (substr(action, 1, 6) == "route:") { route = 1; action = substr(action, 7) }
	proto = t[2]
	dport = t[3]
	dst = t[4]
	sport = t[5]
	srcaddr = t[6]
	dirtok = t[n]
	expr = t[1]
	for (i = 2; i <= n; i++) expr = expr " " t[i]
	# The action without its logging suffix, for the status; the identity
	# still follows the action as stored.
	bact = action
	logged = 0
	if (bact ~ /_log(-all)?$/) { logged = 1; sub(/_log(-all)?$/, "", bact) }
	act = (bact == "allow") ? "accept" : (bact == "deny") ? "drop" : bact
	# Interfaces: in_NAME or out_NAME for a rule of one direction; for a
	# route, in_NAME!out_NAME with either part possibly bare.
	iface = ""
	ifin = ""
	ifout = ""
	if (route || index(dirtok, "!") > 0) {
		np = split(dirtok, dparts, "!")
		for (k = 1; k <= np; k++) {
			if (substr(dparts[k], 1, 3) == "out") ifout = (substr(dparts[k], 4, 1) == "_") ? substr(dparts[k], 5) : ""
			else if (substr(dparts[k], 1, 2) == "in") ifin = (substr(dparts[k], 3, 1) == "_") ? substr(dparts[k], 4) : ""
		}
	} else if (substr(dirtok, 1, 3) == "in_") iface = substr(dirtok, 4)
	else if (substr(dirtok, 1, 4) == "out_") iface = substr(dirtok, 5)
	sprt = sport
	gsub(/:/, "-", sprt)
	if (sprt == "any") sprt = ""
	app = (n == 9 && t[7] != "-") ? t[7] : ""
	dir = (route || index(dirtok, "!") > 0) ? "forward" : (dirtok == "in" || substr(dirtok, 1, 3) == "in_") ? "in" : (dirtok == "out" || substr(dirtok, 1, 4) == "out_") ? "out" : ""
	anyaddr = (srcaddr == "0.0.0.0/0" || srcaddr == "::/0")
	anydst = (dst == "0.0.0.0/0" || dst == "::/0")
	# An application profile adds two more words; its rule is not a plain tuple.
	clean = (n == 7 && !route && (dirtok == "in" || dirtok == "out") && (proto == "tcp" || proto == "udp" || proto == "any") &&
		dport != "any" && anydst && sport == "any" && srcaddr != "-" && (action == "allow" || action == "deny" || action == "reject" || action == "limit") &&
		(dirtok == "in" || anyaddr))
	port = dport
	gsub(/:/, "-", port)
	if (port == "any") port = ""
	source = (anyaddr || srcaddr == "-") ? "" : srcaddr
	dest = anydst ? "" : dst
	printf "X\tufw\trule\tufw/rules\t%d\t%s\t\t\t\t\t\t\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t\t\t\t%d\t\t%s\t%s\t\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
		pos, fam, expr, act, comment, dir, (proto == "any" && port == "") ? "" : proto, port, source, dest, clean ? 1 : 0,
		ENVIRON["LEMANO_UFW_ACTIVE"], ENVIRON["LEMANO_UFW_ENABLED"],
		iface, ifin, ifout, route ? "true" : "", sprt, app, logged ? "true" : ""
}
'

# A policy entry of ufw: X, backend, entry, scope, position, family,
# table, chain, hook, chainType, priority, policy, empty columns, then
# whether ufw is active and enabled.
ufw_default_awk='
BEGIN { FS = "=" }
function value(v) { gsub(/["\047 ]/, "", v); return tolower(v) }
$1 == "DEFAULT_INPUT_POLICY" { inp = value($2) }
$1 == "DEFAULT_OUTPUT_POLICY" { outp = value($2) }
$1 == "DEFAULT_FORWARD_POLICY" { fwd = value($2) }
function pol(name, v) {
	if (v == "") return
	printf "X\tufw\tpolicy\tufw/%s\t\t\t\t%s\t\t\t\t%s\t\t\t\t\t\t\t\t\t\t\t\t0\t\t%s\t%s\n", name, name, v,
		ENVIRON["LEMANO_UFW_ACTIVE"], ENVIRON["LEMANO_UFW_ENABLED"]
}
END { pol("incoming", inp); pol("outgoing", outp); pol("routed", fwd) }
'

# ---------------------------------------------------------------------
# The firewalld view: the zones of firewall-cmd --list-all-zones.
# ---------------------------------------------------------------------
fwd_awk='
function inuse(z,   n, a, i) {
	if (ENVIRON["LEMANO_FWD_KNOWN"] != "1") return ""
	n = split(ENVIRON["LEMANO_FWD_INUSE"], a, "\n")
	for (i = 1; i <= n; i++) if (a[i] == z) return "true"
	return "false"
}
function entry(kind, expr, action, dir, proto, port, tuple) {
	printf "X\tfirewalld\t%s\tfirewalld/%s\t\t\t\t\t\t\t\t\t%s\t%s\t\t%s\t%s\t%s\t\t\t\t\t\t%d\t%s\t\t\t%s\n", kind, zone, expr, action, dir, proto, port, tuple, zone, inuse(zone)
}
function words(val, kind,   n, w, i, port, proto) {
	n = split(val, w, " ")
	for (i = 1; i <= n; i++) {
		if (kind == "service") entry("rule", "service " w[i], "accept", "", "", "", 0)
		else if (kind == "protocol") entry("rule", "protocol " w[i], "accept", "", "", "", 0)
		else if (kind == "icmp") entry("rule", "icmp-block " w[i], "", "", "", "", 0)
		else if (kind == "source-port") entry("rule", "source-port " w[i], "accept", "", "", "", 0)
		else if (kind == "port") {
			port = w[i]
			proto = ""
			if (index(port, "/") > 0) { proto = substr(port, index(port, "/") + 1); port = substr(port, 1, index(port, "/") - 1) }
			entry("rule", "port " w[i], "accept", "in", proto, port, (proto == "tcp" || proto == "udp") ? 1 : 0)
		}
	}
}
function line(val,   a) {
	if (val == "") return
	if (key == "forward-ports") entry("rule", "forward-port " val, "", "", "", "", 0)
	else if (key == "rich rules") {
		a = ""
		if (val ~ /[ ]accept([ ]|$)/) a = "accept"
		else if (val ~ /[ ]reject([ ]|$)/) a = "reject"
		else if (val ~ /[ ]drop([ ]|$)/) a = "drop"
		entry("rule", "rich-rule " val, a, "", "", "", 0)
	}
}
/^[^ \t]/ { zone = $1; key = ""; next }
/^\t/ || /^    / {
	v = $0
	sub(/^[ \t]+/, "", v)
	sub(/[ \t]+$/, "", v)
	line(v)
	next
}
/^  [^ ]/ {
	v = $0
	sub(/^  /, "", v)
	c = index(v, ":")
	if (c == 0) next
	key = substr(v, 1, c - 1)
	val = substr(v, c + 1)
	sub(/^[ \t]+/, "", val)
	sub(/[ \t]+$/, "", val)
	if (key == "target") {
		p = val
		if (p == "%%REJECT%%") p = "reject"
		else if (p == "ACCEPT") p = "accept"
		else if (p == "DROP") p = "drop"
		printf "X\tfirewalld\tpolicy\tfirewalld/%s\t\t\t\t\t\t\t\t%s\t\t\t\t\t\t\t\t\t\t\t\t0\t%s\t\t\t%s\n", zone, p, zone, inuse(zone)
	} else if (key == "services") words(val, "service")
	else if (key == "ports") words(val, "port")
	else if (key == "protocols") words(val, "protocol")
	else if (key == "source-ports") words(val, "source-port")
	else if (key == "icmp-blocks") words(val, "icmp")
	else if (key == "masquerade") { if (val == "yes") entry("rule", "masquerade", "", "", "", "", 0) }
	else line(val)
}
'

# ---------------------------------------------------------------------
# The identity pass. It reads the X lines of every view and passes the E
# records through. The columns of an X line:
#
#   1 X   2 backend   3 entry (rule, policy)   4 scope   5 position
#   6 family   7 table   8 chain   9 hook   10 chain type   11 priority
#   12 policy   13 expression   14 action   15 comment   16 direction
#   17 protocol   18 port   19 source   20 destination   21 handle
#   22 packets   23 bytes   24 maps onto the tuple (1 or 0)   25 zone
#   26 ufw active (true, false or empty)   27 ufw enabled (true or false)
#   28 firewalld zone in use (true, false or empty)
#   29 interface   30 interface in   31 interface out   32 route
#   33 source port   34 application   35 log (ufw rules)
# ---------------------------------------------------------------------
final_awk='
function shq(s,   out, i, q) {
	q = "\047"
	out = ""
	while ((i = index(s, q)) > 0) {
		out = out substr(s, 1, i - 1) q "\\" q q
		s = substr(s, i + 1)
	}
	return out s
}
function hash12(text,   cmd, h) {
	cmd = "printf %s \047" shq(text) "\047 | sha256sum"
	h = ""
	cmd | getline h
	close(cmd)
	return substr(h, 1, 12)
}
function put(id, field, value) {
	if (value != "") lemano_o("FirewallRule", id, field, value)
}
function putint(id, field, value) {
	if (value ~ /^-?[0-9]+$/) lemano_o("FirewallRule", id, field, value)
}
BEGIN { FS = "\t" }
/^E\t/ { print; next }
$1 != "X" { next }
{
	n++
	for (i = 2; i <= 35; i++) f[n, i] = $i
}
END {
	for (e = 1; e <= n; e++) {
		entry = f[e, 3]
		scope = f[e, 4]
		comment = f[e, 15]
		if (entry == "policy") {
			id = scope "/"
		} else if (comment != "" && comment ~ /^[ -~]+$/ && length(comment) <= 128) {
			id = comment
		} else if (f[e, 24] == 1) {
			id = f[e, 16] "/" f[e, 17] "/" f[e, 18] "/" f[e, 19]
		} else {
			id = scope "/" hash12(f[e, 13])
		}
		seen[id]++
		if (seen[id] > 1) id = id "#" seen[id]
		put(id, "backend", f[e, 2])
		put(id, "entry", entry)
		putint(id, "position", f[e, 5])
		put(id, "family", f[e, 6])
		put(id, "table", f[e, 7])
		put(id, "chain", f[e, 8])
		put(id, "zone", f[e, 25])
		put(id, "hook", f[e, 9])
		put(id, "chainType", f[e, 10])
		putint(id, "priority", f[e, 11])
		put(id, "policy", f[e, 12])
		put(id, "expression", f[e, 13])
		put(id, "action", f[e, 14])
		put(id, "comment", comment)
		put(id, "direction", f[e, 16])
		put(id, "protocol", f[e, 17])
		put(id, "port", f[e, 18])
		put(id, "source", f[e, 19])
		put(id, "destination", f[e, 20])
		put(id, "active", f[e, 26])
		put(id, "enabled", f[e, 27])
		put(id, "zoneInUse", f[e, 28])
		put(id, "interface", f[e, 29])
		put(id, "interfaceIn", f[e, 30])
		put(id, "interfaceOut", f[e, 31])
		put(id, "route", f[e, 32])
		put(id, "sourcePort", f[e, 33])
		put(id, "application", f[e, 34])
		put(id, "log", f[e, 35])
		putint(id, "handle", f[e, 21])
		putint(id, "packets", f[e, 22])
		putint(id, "bytes", f[e, 23])
	}
}
'

# nf_tables_possible returns 0 unless the kernel has no nf_tables: the
# module is not loaded (its folder is absent from /sys/module) and the
# kernel's list of built-in modules, which must be readable, does not name
# it.
nf_tables_possible() {
	[ -d "$root/sys/module/nf_tables" ] && return 0
	nf_release=$(uname -r 2>/dev/null) || return 0
	[ -n "$nf_release" ] || return 0
	for nf_list in "$root/lib/modules/$nf_release/modules.builtin" "$root/usr/lib/modules/$nf_release/modules.builtin"; do
		if [ -r "$nf_list" ]; then
			grep -q '/nf_tables\.ko$' "$nf_list" && return 0
			return 1
		fi
	done
	return 0
}

# ---------------------------------------------------------------------
# The views, as one stream of X and E lines for the identity pass.
# ---------------------------------------------------------------------
{
	# Whether ufw's rules are loaded in the kernel: yes, no, or empty when
	# no view of the live ruleset could be read. ufw itself says it is
	# active when its ufw-user-input chain exists; the views below tell
	# without running ufw.
	ufw_live=

	# nftables. The kernel holds a ruleset only when nf_tables is loaded or
	# built in: a host with neither and without nft has none to read, which
	# is not a gap. When the module's state cannot be told, the missing tool
	# is reported.
	if ! command -v nft >/dev/null 2>&1 && ! nf_tables_possible; then
		:
	elif lemano_need nft; then
		if [ "$is_root" != 1 ]; then
			lemano_emit_denied FirewallRule nft
		else
			rc=0
			nft_json=$(lemano_with_timeout 30 nft -j list ruleset 2>/dev/null) || rc=$?
			case $rc in
			0)
				if ! printf '%s\n' "$nft_json" | awk "$nft_awk"; then
					lemano_emit_error FirewallRule nft "nft printed output that is not a ruleset"
				elif printf '%s\n' "$nft_json" | awk '/"name": *"ufw6?-user-input"/ { found = 1 } END { exit !found }'; then
					ufw_live=yes
				else
					ufw_live=no
				fi
				;;
			124 | 137) lemano_emit_error FirewallRule nft "nft -j list ruleset did not finish in time" ;;
			*) lemano_emit_error FirewallRule nft "nft -j list ruleset failed" ;;
			esac
		fi
	fi

	# iptables-legacy keeps its rules apart from nftables: say so when
	# there are some. The tables are listed by the kernel only when a
	# legacy table was loaded, so nothing is loaded just to look.
	legacy=0
	for f in /proc/net/ip_tables_names /proc/net/ip6_tables_names; do
		if [ -s "$root$f" ]; then
			legacy=1
		fi
	done
	if [ "$legacy" = 1 ]; then
		if [ "$is_root" != 1 ]; then
			lemano_emit_denied FirewallRule iptables-legacy
		elif ! command -v iptables-legacy-save >/dev/null 2>&1; then
			lemano_emit_error FirewallRule iptables-legacy "iptables-legacy tables are loaded and are not read"
		else
			legacy_rules=$(
				for tool in iptables-legacy-save ip6tables-legacy-save; do
					if command -v "$tool" >/dev/null 2>&1; then
						lemano_with_timeout 30 "$tool" 2>/dev/null || :
					fi
				done | awk '
					/^-A / { found = 1 }
					/^:/ {
						name = substr($1, 2)
						builtin = (name == "INPUT" || name == "FORWARD" || name == "OUTPUT" || name == "PREROUTING" || name == "POSTROUTING")
						if (!builtin || $2 == "DROP") found = 1
						if (name == "ufw-user-input" || name == "ufw6-user-input") ufw = 1
					}
					END {
						if (found) print "rules"
						if (ufw) print "ufw"
					}
				'
			)
			case $legacy_rules in
			*rules*) lemano_emit_error FirewallRule iptables-legacy "iptables-legacy rules are present and are not read" ;;
			esac
			case $legacy_rules in
			*ufw*) ufw_live=yes ;;
			esac
		fi
	fi

	# ufw, from its files, when ufw is enabled in its configuration or its
	# rules are loaded. Each object says both, so a ufw that is enabled but
	# not loaded is never taken for one that filters.
	ufw_enabled=
	if [ -r "$root/etc/ufw/ufw.conf" ]; then
		ufw_enabled=$(awk -F= '$1 == "ENABLED" { v = tolower($2) } END { print v }' "$root/etc/ufw/ufw.conf")
	fi
	if [ "$ufw_enabled" = yes ] || [ "$ufw_live" = yes ]; then
		if [ ! -r "$root/etc/ufw/user.rules" ] || { [ -e "$root/etc/ufw/user6.rules" ] && [ ! -r "$root/etc/ufw/user6.rules" ]; }; then
			lemano_emit_denied FirewallRule ufw
		else
			LEMANO_UFW_ENABLED=false
			if [ "$ufw_enabled" = yes ]; then
				LEMANO_UFW_ENABLED=true
			fi
			case $ufw_live in
			yes) LEMANO_UFW_ACTIVE=true ;;
			no) LEMANO_UFW_ACTIVE=false ;;
			*) LEMANO_UFW_ACTIVE= ;;
			esac
			export LEMANO_UFW_ENABLED LEMANO_UFW_ACTIVE
			if [ -r "$root/etc/default/ufw" ]; then
				awk "$ufw_default_awk" "$root/etc/default/ufw"
			fi
			{
				cat "$root/etc/ufw/user.rules"
				if [ -e "$root/etc/ufw/user6.rules" ]; then
					printf '###FAMILY6###\n'
					cat "$root/etc/ufw/user6.rules"
				fi
			} | awk "$ufw_awk"
		fi
	fi

	# firewalld, when it runs. firewall-cmd exits with 252 when it does not.
	if command -v firewall-cmd >/dev/null 2>&1; then
		if [ "$is_root" != 1 ]; then
			lemano_emit_denied FirewallRule firewalld
		else
			rc=0
			zones=$(lemano_with_timeout 30 firewall-cmd --list-all-zones 2>/dev/null) || rc=$?
			case $rc in
			0)
				# A zone is in use when it is the default zone, is bound to
				# an interface or a source, or has a file of its own under
				# /etc/firewalld/zones. When firewalld cannot say which are
				# bound or which is the default, no zone is marked.
				fwd_known=1
				fwd_default=$(lemano_with_timeout 30 firewall-cmd --get-default-zone 2>/dev/null) || fwd_known=0
				fwd_active=$(lemano_with_timeout 30 firewall-cmd --get-active-zones 2>/dev/null) || fwd_known=0
				fwd_active=$(printf '%s\n' "$fwd_active" | awk '/^[^ \t]/ { print $1 }')
				fwd_files=
				for zf in "$root"/etc/firewalld/zones/*.xml; do
					[ -e "$zf" ] || continue
					zf=${zf##*/}
					fwd_files=$fwd_files${zf%.xml}$nl
				done
				printf '%s\n' "$zones" |
					LEMANO_FWD_KNOWN=$fwd_known LEMANO_FWD_INUSE=$fwd_default$nl$fwd_active$nl$fwd_files awk "$fwd_awk"
				;;
			252) ;;
			124 | 137) lemano_emit_error FirewallRule firewalld "firewall-cmd did not finish in time" ;;
			*) lemano_emit_error FirewallRule firewalld "firewall-cmd --list-all-zones failed" ;;
			esac
		fi
	fi
} | awk "$lemano_awk$final_awk"
