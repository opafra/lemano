# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The Checkout kind's read step. With LEMANO_OP=discover it prints one
# object per version-control checkout in the configuration locations
# (/etc, /usr/local/etc and the paths the target adds): a folder holding
# .git, .hg or .svn.
#
# No version-control tool runs: a repository's own configuration can make
# one run commands (git's core.fsmonitor, for one). The step reads the
# metadata files itself:
#
#   git  HEAD, the branch's ref (its file, else packed-refs), the URL of
#        the remote "origin" (else the first remote) in config, and the
#        index: each tracked file whose size or modification time differs
#        from the index, or that is newer than the index, is hashed as git
#        hashes a blob and compared with the index's blob id; a file the
#        previous pass hashed is not hashed again while its size,
#        modification and change times and inode are as that pass saw
#        them, and they are not within a second of that pass's start (a
#        later change could have kept them);
#   hg   the branch, the working folder's parent revision (the first 20
#        bytes of dirstate) and the default path of hgrc;
#   svn  nothing but the system: its metadata is an SQLite database.
#
# A user and password in a remote URL are never printed. What cannot be
# read says so in localChanges: the files of such a checkout stay with
# the File kind.
#
# The blob ids of the previous pass arrive on standard input, as this
# step printed them under the name checkout-files (C records), one line
# per file:
#
#   S <TAB> folder <TAB> start time of the pass that hashed them
#   B <TAB> folder <TAB> size <TAB> mtime <TAB> ctime <TAB> inode <TAB> blob id <TAB> path
#
# Files to hash are hashed a few at a time, at a low priority, when xargs
# can run them so.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error Checkout "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

lemano_need find od sha1sum || exit 0

# The previous pass's blob ids, and this pass's start, before any file is
# looked at.
cache=$(cat) || cache=
started=$(date +%s.%N)
case $started in
*N | *[!0-9.]*) started=$(date +%s) ;;
esac
# Hashing a few files at a time when xargs can run them so: each file
# costs a short pipeline, which dominates on many small files.
jobs=1
if command -v nproc >/dev/null 2>&1; then
	jobs=$(nproc 2>/dev/null) || jobs=1
fi
case $jobs in '' | *[!0-9]*) jobs=1 ;; esac
[ "$jobs" -le 4 ] || jobs=4
xargs_ok=0
if printf 'x\0' | xargs -0 -r -P 2 -n 1 true >/dev/null 2>&1; then
	xargs_ok=1
fi
low=$(lemano_low_priority)
# hash_pairs: given sizes and paths in pairs as arguments, prints the blob
# id of each readable file under LEMANO_CHECKOUT_DIR.
# shellcheck disable=SC2016 # expanded by the shell that runs it
hash_pairs='while [ "$#" -ge 2 ]; do
	if [ -r "$LEMANO_CHECKOUT_DIR/$2" ]; then
		b=$({
			printf "blob %d\000" "$1"
			exec cat -- "$LEMANO_CHECKOUT_DIR/$2"
		} | sha1sum)
		printf "H\t%s\t%s\n" "${b%% *}" "$2"
	fi
	shift 2
done'

root=${LEMANO_ROOT:-}
nl='
'
lemano_include_places
places="/etc$nl/usr/local/etc$lemano_include_out"
saved_ifs=$IFS
set -f
IFS=$nl
# shellcheck disable=SC2086 # one place per line
set -- $places
IFS=$saved_ifs
set +f

# url_without_login URL: the URL with any user and password removed (all
# up to the last "@" of the authority, as a password may hold one), then
# without its query and fragment, which can carry tokens. The login goes
# first: a password may also hold "?" or "#".
url_without_login() {
	printf '%s\n' "$1" | sed -e 's#^\([A-Za-z][A-Za-z0-9+.-]*://\)[^/]*@#\1#' -e 's/[?#].*$//'
}

# git_ref META REF: the commit REF names, from its file or packed-refs.
git_ref() {
	if [ -f "$root$1/$2" ]; then
		head -n 1 "$root$1/$2"
	elif [ -f "$root$1/packed-refs" ]; then
		awk -v r="$2" '$2 == r { print $1; exit }' "$root$1/packed-refs"
	fi
}

# git_common META: the folder holding refs and config: a worktree's
# metadata names it in commondir.
git_common() {
	if [ -f "$root$1/commondir" ]; then
		g_cd=$(head -n 1 "$root$1/commondir")
		case $g_cd in
		/*) printf '%s\n' "$g_cd" ;;
		*) printf '%s\n' "$1/$g_cd" ;;
		esac
	else
		printf '%s\n' "$1"
	fi
}

# read_checkouts PLACE...: prints the records of the checkouts under the
# places, and the S and B lines for the next pass.
read_checkouts() {
lemano_checkouts "$@" | while IFS="$(printf '\t')" read -r vcs dir meta; do
	lemano_emit_field Checkout "$dir" vcs "$vcs"
	case $vcs in
	git)
		if [ ! -r "$root$meta/HEAD" ]; then
			lemano_emit_denied Checkout "$dir"
			continue
		fi
		common=$(git_common "$meta")
		head=$(head -n 1 "$root$meta/HEAD")
		case $head in
		'ref: '*)
			ref=${head#ref: }
			lemano_emit_field Checkout "$dir" branch "${ref#refs/heads/}"
			commit=$(git_ref "$meta" "$ref")
			[ -n "$commit" ] || commit=$(git_ref "$common" "$ref")
			;;
		*) commit=$head ;;
		esac
		case $commit in
		*[!0-9a-f]* | '') ;;
		*) lemano_emit_field Checkout "$dir" commit "$commit" ;;
		esac
		# A value is read as git reads it: quotes removed, a backslash
		# keeps the next character, and an unquoted "#" or ";" starts a
		# comment. git quotes a URL that holds either.
		url=$(awk '
			function gitval(v,   out, i, c, q) {
				out = ""; q = 0
				for (i = 1; i <= length(v); i++) {
					c = substr(v, i, 1)
					if (c == "\\" && i < length(v)) { i++; out = out substr(v, i, 1); continue }
					if (c == "\"") { q = !q; continue }
					if (!q && (c == "#" || c == ";")) break
					out = out c
				}
				sub(/[ \t]+$/, "", out)
				return out
			}
			/^[ \t]*\[/ { inr = ($0 ~ /^[ \t]*\[remote "/); name = $0; sub(/^[^"]*"/, "", name); sub(/".*$/, "", name); next }
			inr && /^[ \t]*url[ \t]*=/ { v = $0; sub(/^[^=]*=[ \t]*/, "", v); v = gitval(v); if (name == "origin") { print v; found = 1; exit } if (first == "") first = v }
			END { if (!found && first != "") print first }' "$root$common/config" 2>/dev/null) || url=
		if [ -n "$url" ]; then
			lemano_emit_field Checkout "$dir" remote "$(url_without_login "$url")"
		fi
		if [ ! -f "$root$meta/index" ]; then
			lemano_emit_field Checkout "$dir" localChanges "not read: no index"
			continue
		fi
		index=$(lemano_git_index "$root$meta/index")
		case $index in
		X*)
			lemano_emit_field Checkout "$dir" localChanges "not read: $(printf '%s\n' "$index" | cut -f 2)"
			continue
			;;
		esac
		index_mtime=$(stat -c %Y "$root$meta/index" 2>/dev/null) || index_mtime=0
		# The tracked regular files and links, with the files as they are
		# now: the candidates are those whose stat differs, or that are not
		# older than the index (git's racy rule), or that are gone.
		# The tracked regular files and links, with the files as they are
		# now: the candidates are those whose stat differs, or that are not
		# older than the index (git's racy rule), or that are gone. A
		# candidate the previous pass hashed keeps that pass's blob id (K)
		# while its stat is as that pass saw it and was not racy then;
		# the others are hashed (C).
		candidates=$(
			{
				printf '%s\n' "$cache" | awk -F '\t' -v d="$dir" '($1 == "S" || $1 == "B") && $2 == d { print "P\t" $0 }'
				printf '%s\n' "$index" | awk -F '\t' '$1 == "I" && $7 == 0 && ($2 == "100644" || $2 == "100755" || $2 == "120000") { print }'
				find "$root$dir" -path "$root$meta" -prune -o \( -type f -o -type l \) -printf 'F\t%s\t%T@\t%C@\t%i\t%P\n' 2>/dev/null
			} | awk -F '\t' -v im="$index_mtime" '
				function whole(s, d) { if ((d = index(s, ".")) > 0) return substr(s, 1, d - 1) + 0; return s + 0 }
				$1 == "P" && $2 == "S" { scan = $4; next }
				$1 == "P" && $2 == "B" { p = $0; for (i = 0; i < 8; i++) p = substr(p, index(p, "\t") + 1); cs[p] = $4 ""; cm[p] = $5 ""; cc[p] = $6 ""; ci[p] = $7 ""; cb[p] = $8; next }
				$1 == "F" { p = $0; for (i = 0; i < 5; i++) p = substr(p, index(p, "\t") + 1); size[p] = $2 ""; t[p] = $3 ""; c[p] = $4 ""; ino[p] = $5 ""; next }
				{ e[++n] = $0 }
				END {
					for (k = 1; k <= n; k++) {
						split(e[k], f, "\t")
						p = e[k]; for (i = 0; i < 7; i++) p = substr(p, index(p, "\t") + 1)
						if (!(p in size)) { print "G\t" p; continue }
						s = t[p]; sec = s; ns = 0
						if ((d = index(s, ".")) > 0) { sec = substr(s, 1, d - 1); ns = substr(substr(s, d + 1) "000000000", 1, 9) + 0 }
						if (size[p] != f[3] || sec + 0 != f[4] + 0 || (f[5] + 0 != 0 && ns != f[5] + 0) || sec + 0 >= im + 0) {
							stat = size[p] "\t" t[p] "\t" c[p] "\t" ino[p]
							# Strings, compared as strings: as numbers the
							# nanoseconds would be rounded away.
							if (scan != "" && (p in cb) && cs[p] == size[p] && cm[p] == t[p] && cc[p] == c[p] && ci[p] == ino[p] &&
								whole(t[p]) < whole(scan) - 1 && whole(c[p]) < whole(scan) - 1)
								print "K\t" f[2] "\t" f[6] "\t" cb[p] "\t" stat "\t" p
							else
								print "C\t" f[2] "\t" f[6] "\t" stat "\t" p
						}
					}
					print "T\t" n
				}')
		tracked=$(printf '%s\n' "$candidates" | awk -F '\t' '$1 == "T" { print $2 }')
		# The regular files to hash, each printed as "H <TAB> blob id <TAB>
		# path": their size and path, one per line, go in pairs to xargs
		# separated by NUL bytes, or to the same loop in this shell.
		todo=$(printf '%s\n' "$candidates" | awk -F '\t' '$1 == "C" && $2 != "120000" {
				p = $0; for (i = 0; i < 7; i++) p = substr(p, index(p, "\t") + 1)
				print $4; print p
			}')
		hashed=
		if [ -n "$todo" ] && [ "$xargs_ok" = 1 ]; then
			# shellcheck disable=SC2086 # $low is a list of words
			hashed=$({ printf '%s\n' "$todo" | tr '\n' '\0' |
				LEMANO_CHECKOUT_DIR="$root$dir" $low xargs -0 -r -n 64 -P "$jobs" sh -c "$hash_pairs" lemano-checkout-hash; } 2>/dev/null || :)
		elif [ -n "$todo" ]; then
			hashed=$(printf '%s\n' "$todo" | while IFS= read -r size && IFS= read -r path; do
				LEMANO_CHECKOUT_DIR="$root$dir" sh -c "$hash_pairs" lemano-checkout-hash "$size" "$path" 2>/dev/null || :
			done)
		fi
		# Links are few: their target is hashed here.
		links=$(printf '%s\n' "$candidates" | awk -F '\t' '$1 == "C" && $2 == "120000"')
		if [ -n "$links" ]; then
			while IFS="$(printf '\t')" read -r _ _ _ _ _ _ _ path; do
				target=$(readlink -- "$root$dir/$path" 2>/dev/null) || continue
				got=$({
					printf 'blob %d\000' "${#target}"
					printf '%s' "$target"
				} | sha1sum | cut -c 1-40)
				hashed="$hashed${nl}H	$got	$path"
			done <<EOF
$links
EOF
		fi
		# A gone file is changed; a candidate is changed when its blob id
		# differs, or it could not be hashed. Each file hashed or kept is
		# printed for the next pass (B).
		result=$({
			printf '%s\n' "$hashed"
			printf '%s\n' "$candidates"
		} | awk -F '\t' -v d="$dir" '
			$1 == "H" { p = $0; for (i = 0; i < 2; i++) p = substr(p, index(p, "\t") + 1); h[p] = $2; next }
			$1 == "G" { changed++; next }
			$1 == "K" { p = $0; for (i = 0; i < 8; i++) p = substr(p, index(p, "\t") + 1)
				if ($4 != $3) changed++
				print "B\t" d "\t" $5 "\t" $6 "\t" $7 "\t" $8 "\t" $4 "\t" p; next }
			$1 == "C" { p = $0; for (i = 0; i < 7; i++) p = substr(p, index(p, "\t") + 1)
				if (!(p in h)) { changed++; next }
				if (h[p] != $3) changed++
				print "B\t" d "\t" $4 "\t" $5 "\t" $6 "\t" $7 "\t" h[p] "\t" p }
			END { print "N\t" changed + 0 }')
		changed=$(printf '%s\n' "$result" | awk -F '\t' '$1 == "N" { print $2 }')
		printf 'S\t%s\t%s\n' "$dir" "$started"
		printf '%s\n' "$result" | awk -F '\t' '$1 == "B"'
		lemano_emit_field Checkout "$dir" trackedFiles "${tracked:-0}"
		lemano_emit_field Checkout "$dir" changedFiles "${changed:-0}"
		lemano_emit_field Checkout "$dir" localChanges read
		;;
	hg)
		if [ -r "$root$meta/branch" ]; then
			lemano_emit_field Checkout "$dir" branch "$(head -n 1 "$root$meta/branch")"
		else
			lemano_emit_field Checkout "$dir" branch default
		fi
		if [ -r "$root$meta/dirstate" ]; then
			lemano_emit_field Checkout "$dir" commit "$(od -An -v -tx1 -N 20 "$root$meta/dirstate" | tr -d ' \n')"
		fi
		url=$(awk '/^[ \t]*\[/ { inp = ($0 ~ /^[ \t]*\[paths\]/); next } inp && /^[ \t]*default[ \t]*=/ { v = $0; sub(/^[^=]*=[ \t]*/, "", v); print v; exit }' "$root$meta/hgrc" 2>/dev/null) || url=
		if [ -n "$url" ]; then
			lemano_emit_field Checkout "$dir" remote "$(url_without_login "$url")"
		fi
		lemano_emit_field Checkout "$dir" localChanges "not read: Mercurial's working state is not read"
		;;
	svn)
		lemano_emit_field Checkout "$dir" localChanges "not read: Subversion's working state is not read"
		;;
	esac
done
}

# The records go out as they are; the lines for the next pass as C
# records under the name checkout-files, which the engine keeps.
out=$(read_checkouts "$@")
printf '%s\n' "$out" | awk '$0 != "" && !/^[SB]\t/'
printf '%s\n' "$out" | awk '/^[SB]\t/' | base64 -w 65536 |
	awk -v id="$(lemano_b64 checkout-files)" '{ printf "C\t%s\t%d\t%s\n", id, NR - 1, $0 }'
