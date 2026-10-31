# Checkout

A version-control checkout in the configuration locations: a folder of
`/etc`, `/usr/local/etc` or a path the target adds that holds `.git`,
`.hg` or `.svn`. An application deployed as a git clone is one object,
not one object per file.

## Identity

The checkout's folder, an absolute path. A folder that is itself a
configuration location (`/etc` kept in git as a whole) is not a checkout:
its files are the configuration.

## What is read

| Field | Meaning |
|---|---|
| `vcs` | `git`, `hg` or `svn`. |
| `branch` | The branch checked out; absent at a commit without a branch. |
| `commit` | The commit (git) or revision (Mercurial) the checkout is at. |
| `remote` | git's remote `origin` (else its first remote), or Mercurial's `default` path, with any user and password removed. |
| `trackedFiles` | How many regular files and links git's index tracks. |
| `changedFiles` | How many of them differ from the index: changed in place, or gone. |
| `localChanges` | `read` when the two counts were read; otherwise `not read: ` and the reason. |

No version-control tool runs on the host: a repository's own
configuration can make one run commands. The step reads the files
itself:

- **git:** `HEAD`; the branch's ref, from its file or `packed-refs`; the
  remote from `config` (a worktree's metadata names the shared folder in
  `commondir`; a `.git` file names the metadata folder with `gitdir:`);
  and the index, in versions 2, 3 and 4. A tracked file whose size or
  modification time differs from the index, or that is not older than the
  index, is hashed as git hashes a blob (`blob <size>\0` then the content,
  SHA-1) and compared with the index's blob id. A file of an index in
  another version, or one that is not an index, is not read, and says so.
- **Mercurial:** the branch (`.hg/branch`, else `default`), the working
  folder's parent revision (the first 20 bytes of `.hg/dirstate`) and the
  `default` path of `.hg/hgrc`. Local changes are not read.
- **Subversion:** only that it is a checkout: its working state is an
  SQLite database. Local changes are not read.

## The files of a checkout

The files git's index tracks belong to the checkout: the File kind leaves
them out. Untracked and ignored files (a `.env` beside the code, a build
folder) are files like any other: the File kind reads them, and the
content rules apply to them. A checkout whose index is not read keeps all
its files in the File kind.

## Hidden

A user and password in a remote URL are removed before the URL is
printed.

## Root

None for checkouts every user can read; a checkout only root can read
needs root.
