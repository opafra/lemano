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
#        hashes a blob and compared with the index's blob id;
#   hg   the branch, the working folder's parent revision (the first 20
#        bytes of dirstate) and the default path of hgrc;
#   svn  nothing but the system: its metadata is an SQLite database.
#
# A user and password in a remote URL are never printed. What cannot be
# read says so in localChanges: the files of such a checkout stay with
# the File kind.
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

root=${LEMANO_ROOT:-}
nl='
'
places="/etc$nl/usr/local/etc"
saved_ifs=$IFS
set -f
IFS=$nl
for p in ${LEMANO_INCLUDE_PATHS:-}; do
	places="$places$nl$p"
done
# shellcheck disable=SC2086 # one place per line
set -- $places
IFS=$saved_ifs
set +f

# url_without_login URL: the URL with any user and password removed.
url_without_login() {
	printf '%s\n' "$1" | sed 's#^\([A-Za-z][A-Za-z0-9+.-]*://\)[^/@]*@#\1#'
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
		url=$(awk '
			/^[ \t]*\[/ { inr = ($0 ~ /^[ \t]*\[remote "/); name = $0; sub(/^[^"]*"/, "", name); sub(/".*$/, "", name); next }
			inr && /^[ \t]*url[ \t]*=/ { v = $0; sub(/^[^=]*=[ \t]*/, "", v); if (name == "origin") { print v; found = 1; exit } if (first == "") first = v }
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
		candidates=$(
			{
				printf '%s\n' "$index" | awk -F '\t' '$1 == "I" && $7 == 0 && ($2 == "100644" || $2 == "100755" || $2 == "120000") { print }'
				find "$root$dir" -path "$root$meta" -prune -o \( -type f -o -type l \) -printf 'F\t%s\t%T@\t%P\n' 2>/dev/null
			} | awk -F '\t' -v im="$index_mtime" '
				$1 == "F" { p = $0; for (i = 0; i < 3; i++) p = substr(p, index(p, "\t") + 1); size[p] = $2; t[p] = $3; next }
				{ e[++n] = $0 }
				END {
					for (k = 1; k <= n; k++) {
						split(e[k], f, "\t")
						p = e[k]; for (i = 0; i < 7; i++) p = substr(p, index(p, "\t") + 1)
						if (!(p in size)) { print "G\t" p; continue }
						s = t[p]; sec = s; ns = 0
						if ((d = index(s, ".")) > 0) { sec = substr(s, 1, d - 1); ns = substr(substr(s, d + 1) "000000000", 1, 9) + 0 }
						if (size[p] != f[3] || sec + 0 != f[4] + 0 || (f[5] + 0 != 0 && ns != f[5] + 0) || sec + 0 >= im + 0)
							print "C\t" f[2] "\t" f[6] "\t" size[p] "\t" p
					}
					print "T\t" n
				}')
		tracked=$(printf '%s\n' "$candidates" | awk -F '\t' '$1 == "T" { print $2 }')
		changed=0
		# A gone file is changed; a candidate is changed when its blob id
		# differs.
		changed=$(printf '%s\n' "$candidates" | awk -F '\t' '$1 == "G"' | wc -l)
		changed=$((changed + 0))
		blobs=$(printf '%s\n' "$candidates" | awk -F '\t' '$1 == "C"')
		if [ -n "$blobs" ]; then
			while IFS="$(printf '\t')" read -r _ mode want size path; do
				if [ "$mode" = 120000 ]; then
					target=$(readlink -- "$root$dir/$path" 2>/dev/null) || target=
					got=$({
						printf 'blob %d\000' "${#target}"
						printf '%s' "$target"
					} | sha1sum | cut -c 1-40)
				elif [ -r "$root$dir/$path" ]; then
					got=$({
						printf 'blob %d\000' "$size"
						cat -- "$root$dir/$path"
					} | sha1sum | cut -c 1-40)
				else
					got=unreadable
				fi
				[ "$got" = "$want" ] || changed=$((changed + 1))
			done <<EOF
$blobs
EOF
		fi
		lemano_emit_field Checkout "$dir" trackedFiles "${tracked:-0}"
		lemano_emit_field Checkout "$dir" changedFiles "$changed"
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
