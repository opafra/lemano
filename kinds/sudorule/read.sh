# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The SudoRule kind's read step. With LEMANO_OP=discover it prints one
# object per sudoers file sudo reads: /etc/sudoers and every file it
# includes, with the file's rules, aliases, Defaults lines and include
# directives, parsed.
#
# Files are found as sudo finds them: from /etc/sudoers (or
# /etc/sudoers-rs, which sudo-rs reads instead when it exists), following
# @include and @includedir and their older spellings #include and
# #includedir. A relative include is taken from the directory of the file
# that names it, and %h stands for the short host name. In an included
# directory, files are read in lexical order, and names that end in "~" or
# contain a "." are skipped, as sudo skips them.
#
# The parser follows the sudoers grammar that sudo and sudo-rs both
# accept: user specifications (users, hosts, run-as list, options, tags
# and commands, with run-as, options and tags carried to the commands
# that follow them), the four kinds of alias, Defaults lines and include
# directives, with comments, quotes, backslash escapes and continued lines.
# Names are kept as written: aliases are recorded, not expanded, and
# Defaults lines are recorded as text. A line the parser does not
# understand gives an error naming the file and line, never a silent gap.
#
# The sudoers files can only be read by root.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error SudoRule "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

lemano_need sudo awk || exit 0

root=${LEMANO_ROOT:-}
tab=$(printf '\t')
nl='
'

start=/etc/sudoers
if [ -e "$root/etc/sudoers-rs" ]; then
	v=$(lemano_with_timeout 10 sudo -V 2>/dev/null | awk 'NR == 1 { print $1; exit }') || v=
	if [ "$v" = sudo-rs ]; then
		start=/etc/sudoers-rs
	fi
fi
if [ ! -e "$root$start" ]; then
	lemano_emit_error SudoRule "$start" "file not found"
	exit 0
fi
if [ ! -r "$root$start" ]; then
	lemano_emit_denied SudoRule ""
	exit 0
fi

LEMANO_HOST=$(uname -n 2>/dev/null) || LEMANO_HOST=
LEMANO_HOST=${LEMANO_HOST%%.*}
export LEMANO_HOST

# The parser reads one file and prints its object's fields, an E record
# for each line it does not understand, and an INC line for each include
# directive: INC, the directive (include or includedir), the path.
# shellcheck disable=SC2016 # awk code
parser='
BEGIN {
	file = ENVIRON["LEMANO_FILE"]
	dir = file
	sub(/\/[^\/]*$/, "", dir)
	split("ROLE TYPE PRIVS LIMITPRIVS NOTBEFORE NOTAFTER TIMEOUT CWD CHROOT APPARMOR_PROFILE", a, " ")
	for (i in a) optkw[a[i]] = 1
	split("EXEC NOEXEC FOLLOW NOFOLLOW LOG_INPUT NOLOG_INPUT LOG_OUTPUT NOLOG_OUTPUT MAIL NOMAIL INTERCEPT NOINTERCEPT PASSWD NOPASSWD SETENV NOSETENV", a, " ")
	for (i in a) tagkw[a[i]] = 1
	split("User_Alias Runas_Alias Host_Alias Cmnd_Alias Cmd_Alias", a, " ")
	for (i in a) aliaskw[a[i]] = 1
	nrules = 0; naliases = 0; ndefaults = 0; nincludes = 0; entries = 0
	buf = ""; bufline = 0
}

function o(field, value) { lemano_o("SudoRule", file, field, value) }
function bad(line) { lemano_e("SudoRule", file ":" line, "line not understood") }

# normws(s): s with runs of spaces and tabs outside double quotes made one
# space, and trimmed.
function normws(s,   n, i, c, q, out, sp) {
	n = length(s); out = ""; q = 0; sp = 0
	for (i = 1; i <= n; i++) {
		c = substr(s, i, 1)
		if (!q && (c == " " || c == "\t")) { sp = 1; continue }
		if (sp && out != "") out = out " "
		sp = 0
		if (c == "\\" && i < n) { out = out c substr(s, ++i, 1); continue }
		if (c == "\"") q = !q
		out = out c
	}
	return out
}

# stripcomment(s): s without its comment: from a "#" outside double
# quotes that is not followed by a digit (#1000 is a user ID).
function stripcomment(s,   n, i, c, q) {
	n = length(s); q = 0
	for (i = 1; i <= n; i++) {
		c = substr(s, i, 1)
		if (c == "\\" && i < n) { i++; continue }
		if (c == "\"") q = !q
		else if (!q && c == "#" && substr(s, i + 1, 1) !~ /[0-9]/) return substr(s, 1, i - 1)
	}
	return s
}

# tokenize(s): splits s into T[1..NT], with K[i] "W" for a word or the
# character itself for , : = ( ). A backslash keeps the next character in
# the word; double quotes keep their content. Returns 0 on an unclosed
# quote.
function pushw(w) { NT++; T[NT] = w; K[NT] = "W" }
function tokenize(s,   n, i, c, w, inw, q, j) {
	NT = 0; w = ""; inw = 0; q = 0; n = length(s)
	for (i = 1; i <= n; i++) {
		c = substr(s, i, 1)
		if (q) {
			w = w c
			if (c == "\\" && i < n) { w = w substr(s, ++i, 1); continue }
			if (c == "\"") q = 0
			continue
		}
		if (c == "\\" && i < n) { w = w c substr(s, ++i, 1); inw = 1; continue }
		if (c == "\"") { w = w c; q = 1; inw = 1; continue }
		if (c == " " || c == "\t") { if (inw) { pushw(w); w = ""; inw = 0 } continue }
		if (c == "," || c == ":" || c == "=" || c == "(" || c == ")") {
			if (inw) { pushw(w); w = ""; inw = 0 }
			NT++; T[NT] = c; K[NT] = c
			continue
		}
		w = w c; inw = 1
	}
	if (inw) pushw(w)
	if (q) return 0
	# A command digest ("sha256:...") holds a colon that is not a separator.
	for (i = 1; i + 2 <= NT; i++) {
		if (K[i] == "W" && T[i] ~ /^sha(224|256|384|512)$/ && K[i + 1] == ":" && K[i + 2] == "W") {
			T[i] = T[i] ":" T[i + 2]
			for (j = i + 1; j + 2 <= NT; j++) { T[j] = T[j + 2]; K[j] = K[j + 2] }
			NT -= 2
		}
	}
	return 1
}

# readlist(A, multi): reads a comma-separated list at T[p] into A[1..n]
# and returns n. With multi, an item is a run of words (a command and its
# arguments); without it, one word.
function readlist(A, multi,   n, w) {
	n = 0
	while (p <= NT && K[p] == "W") {
		w = T[p++]
		if (multi) while (p <= NT && K[p] == "W") w = w " " T[p++]
		A[++n] = w
		if (p <= NT && K[p] == ",") { p++; if (p > NT || K[p] != "W") return 0; continue }
		break
	}
	return n
}

function joinlist(A, n,   i, s) {
	s = ""
	for (i = 1; i <= n; i++) s = s (i > 1 ? "\n" : "") A[i]
	return s
}

function addtag(t,   other, i, k, keep) {
	other = (substr(t, 1, 2) == "NO" && (substr(t, 3) in tagkw)) ? substr(t, 3) : "NO" t
	k = 0
	for (i = 1; i <= ntags; i++) if (tags[i] != t && tags[i] != other) keep[++k] = tags[i]
	for (i = 1; i <= k; i++) tags[i] = keep[i]
	ntags = k + 1
	tags[ntags] = t
}

function setopt(key, value,   i) {
	for (i = 1; i <= nopts; i++) if (optk[i] == key) { optv[i] = value; return }
	nopts++; optk[nopts] = key; optv[nopts] = value
}

# addcmd(cmd): adds a command to the pending rules, in a new rule when
# its hosts, run-as list, options or tags differ from those of the last command.
function addcmd(cmd,   key, i, s) {
	s = ""
	for (i = 1; i <= nopts; i++) s = s (i > 1 ? "\n" : "") optk[i] "=" optv[i]
	curopts = s
	curtags = joinlist(tags, ntags)
	key = hostsj SUBSEP hasrunas SUBSEP runas SUBSEP curopts SUBSEP curtags
	if (pr == 0 || key != lastkey) {
		pr++
		PU[pr] = usersj; PH[pr] = hostsj; PRA[pr] = hasrunas; PR[pr] = runas
		PO[pr] = curopts; PT[pr] = curtags; PC[pr] = cmd
		lastkey = key
		return
	}
	PC[pr] = PC[pr] "\n" cmd
}

function resetctx() { hasrunas = 0; runas = ""; ntags = 0; nopts = 0; lastkey = "" }

# spec(): parses a user specification into pending rules; 0 on failure.
function spec(   nu, nh, r, prevw, c) {
	p = 1; pr = 0
	nu = readlist(U, 0)
	if (nu == 0) return 0
	usersj = joinlist(U, nu)
	nh = readlist(H, 0)
	if (nh == 0 || p > NT || K[p] != "=") return 0
	hostsj = joinlist(H, nh)
	p++
	resetctx()
	while (p <= NT) {
		if (K[p] == "(") {
			p++; r = ""; prevw = 0
			while (p <= NT && K[p] != ")") {
				r = r ((prevw && K[p] == "W") ? " " : "") T[p]
				prevw = (K[p] == "W")
				p++
			}
			if (p > NT) return 0
			p++
			hasrunas = 1; runas = r
		}
		while (p + 2 <= NT && K[p] == "W" && (T[p] in optkw) && K[p + 1] == "=" && K[p + 2] == "W") {
			setopt(T[p], T[p + 2]); p += 3
		}
		while (p + 1 <= NT && K[p] == "W" && (T[p] in tagkw) && K[p + 1] == ":") {
			addtag(T[p]); p += 2
		}
		c = ""
		while (p <= NT && K[p] == "W") c = c (c == "" ? "" : " ") T[p++]
		if (c == "") return 0
		addcmd(c)
		if (p > NT) break
		if (K[p] == ",") { p++; if (p > NT) return 0; continue }
		if (K[p] == ":") {
			p++
			nh = readlist(H, 0)
			if (nh == 0 || p > NT || K[p] != "=") return 0
			hostsj = joinlist(H, nh)
			p++
			resetctx()
			if (p > NT) return 0
			continue
		}
		return 0
	}
	return 1
}

function emitlist(prefix, s,   n, i, A) {
	if (s == "") return
	n = split(s, A, "\n")
	for (i = 1; i <= n; i++) o(prefix "." (i - 1), A[i])
}

function emitrules(   i, r, n, j, A, nop) {
	for (i = 1; i <= pr; i++) {
		r = "rules." nrules
		emitlist(r ".users", PU[i])
		emitlist(r ".hosts", PH[i])
		if (PRA[i]) o(r ".runAs", PR[i])
		emitlist(r ".options", PO[i])
		emitlist(r ".tags", PT[i])
		nop = "false"
		n = split(PT[i], A, "\n")
		for (j = 1; j <= n; j++) if (A[j] == "NOPASSWD") nop = "true"
		o(r ".nopasswd", nop)
		emitlist(r ".commands", PC[i])
		nrules++
	}
}

# alias(): parses an alias line; 0 on failure.
function alias(   type, name, n, j, a) {
	type = T[1]
	if (type == "Cmd_Alias") type = "Cmnd_Alias"
	p = 2
	na = 0
	while (1) {
		if (p > NT || K[p] != "W") return 0
		name = T[p++]
		if (p > NT || K[p] != "=") return 0
		p++
		n = readlist(M, type == "Cmnd_Alias")
		if (n == 0) return 0
		na++; AT[na] = type; AN[na] = name; AM[na] = joinlist(M, n)
		if (p > NT) break
		if (K[p] != ":") return 0
		p++
	}
	for (j = 1; j <= na; j++) {
		a = "aliases." naliases
		o(a ".type", AT[j])
		o(a ".name", AN[j])
		# A command alias lists commands, which the engine keeps apart
		# from names: they can hold a credential.
		emitlist(a (AT[j] == "Cmnd_Alias" ? ".commands" : ".members"), AM[j])
		naliases++
	}
	return 1
}

# incl(directive, rest, line): records an include directive and asks
# for the file or directory it names.
function incl(directive, rest, line,   path, n, i, c, q, kind) {
	rest = stripcomment(rest)
	sub(/^[ \t]+/, "", rest); sub(/[ \t]+$/, "", rest)
	path = ""
	if (substr(rest, 1, 1) == "\"") {
		i = index(substr(rest, 2), "\"")
		if (i == 0) { bad(line); return }
		path = substr(rest, 2, i - 1)
	} else {
		n = length(rest)
		for (i = 1; i <= n; i++) {
			c = substr(rest, i, 1)
			if (c == "\\" && i < n) { path = path substr(rest, ++i, 1); continue }
			if (c == " " || c == "\t") { bad(line); return }
			path = path c
		}
	}
	if (path == "") { bad(line); return }
	gsub(/%h/, ENVIRON["LEMANO_HOST"], path)
	if (substr(path, 1, 1) != "/") path = dir "/" path
	kind = (directive ~ /dir$/) ? "includedir" : "include"
	o("includes." nincludes, directive " " path)
	nincludes++
	entries++
	printf "INC\t%s\t%s\n", kind, path
}

function logical(s, line,   t, rest) {
	t = s
	sub(/^[ \t]+/, "", t)
	if (t == "") return
	if (t ~ /^[@#]include(dir)?([ \t]|$)/) {
		rest = t
		sub(/^[@#]include(dir)?/, "", rest)
		match(t, /^[@#]include(dir)?/)
		incl(substr(t, 1, RLENGTH), rest, line)
		return
	}
	t = stripcomment(t)
	sub(/[ \t]+$/, "", t)
	if (t == "") return
	if (t ~ /^Defaults([:@!>]|[ \t]|$)/) {
		if (t ~ /^Defaults[ \t]*$/) { bad(line); return }
		o("defaults." ndefaults, normws(t))
		ndefaults++
		entries++
		return
	}
	if (!tokenize(t)) { if (substr(t, 1, 1) != "#") bad(line); return }
	if (K[1] == "W" && (T[1] in aliaskw)) {
		if (alias()) entries++
		else bad(line)
		return
	}
	if (spec()) { emitrules(); entries++ }
	else if (substr(t, 1, 1) != "#") bad(line)
	# A line that starts with "#" and a digit but is no rule is a comment.
}

{
	sub(/\r$/, "")
	if (buf == "") bufline = NR
	# A line ending in an odd number of backslashes continues on the next.
	n = match($0, /\\+$/) ? RLENGTH : 0
	if (n % 2 == 1) { buf = buf substr($0, 1, length($0) - 1); next }
	logical(buf $0, bufline)
	buf = ""
}

END {
	if (buf != "") logical(buf, bufline)
	o("entries", entries)
}
'

# The files to read, one host path per line, and those read already.
queue=$start
visited=
count=0
while [ -n "$queue" ]; do
	f=${queue%%"$nl"*}
	if [ "$f" = "$queue" ]; then
		queue=
	else
		queue=${queue#*"$nl"}
	fi
	[ -n "$f" ] || continue
	case "$nl$visited$nl" in
	*"$nl$f$nl"*) continue ;;
	esac
	visited=$visited$nl$f
	count=$((count + 1))
	if [ "$count" -gt 1000 ]; then
		lemano_emit_error SudoRule "$f" "more than 1000 sudoers files; the rest is not read"
		break
	fi
	real=$root$f
	if [ ! -e "$real" ]; then
		lemano_emit_error SudoRule "$f" "included file not found"
		continue
	fi
	if [ ! -r "$real" ]; then
		lemano_emit_denied SudoRule "$f"
		continue
	fi
	if [ ! -f "$real" ]; then
		lemano_emit_error SudoRule "$f" "not a regular file"
		continue
	fi
	out=$(LEMANO_FILE=$f awk "$lemano_awk$parser" "$real")
	printf '%s\n' "$out" | awk '!/^INC\t/ && $0 != ""'
	incs=$(printf '%s\n' "$out" | awk -F "$tab" '$1 == "INC" { print $2 "\t" $3 }')
	IFS=$nl
	set -f
	for inc in $incs; do
		IFS=' 	'
		kind=${inc%%"$tab"*}
		path=${inc#*"$tab"}
		if [ "$kind" = include ]; then
			queue=$queue$nl$path
			continue
		fi
		[ -d "$root$path" ] || continue
		set +f
		for g in "$root$path"/*; do
			[ -f "$g" ] || continue
			name=${g##*/}
			case $name in
			*~ | *.*) continue ;;
			esac
			queue=$queue$nl${g#"$root"}
		done
		set -f
	done
	set +f
	IFS=' 	'
done
