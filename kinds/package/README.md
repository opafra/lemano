# Package

A package installed by the system's package manager (`nginx`).

## Identity

The package's name. A package of another architecture than the host's
own is named the way the package manager names it on its command line:
`libc6:i386` with dpkg, `glibc.i686` with rpm. Packages of the host's
architecture, and architecture-independent ones (`all`, `noarch`), keep
their plain name, so adding an architecture to a host renames nothing.

## What is read

| Field | Debian family | RHEL family |
|---|---|---|
| `version` | `dpkg-query -W` | `rpm -qa`; an epoch is written in front (`2:4.9-12.el9`) |
| `versions` | - | every installed version, oldest first, when several are installed side by side (kernels) |
| `arch` | `dpkg-query -W` | `rpm -qa` |
| `state` | dpkg's state: `installed`, `config-files` (removed, configuration kept), or a state in between | `installed` |
| `held` | selection state `hold` (`apt-mark hold`) | an entry of the versionlock plugin's list, when the plugin is set up |
| `manual` | `apt-mark showmanual` | dnf's history database, read by the engine (below) |
| `section` | the archive section (`dpkg-query -W`), such as `libs` or `universe/libs` | - |
| `installedWithSystem` | the package's priority is `required`, `important` or `standard` (`dpkg-query -W`), or the installer's list `/var/log/installer/initial-status.gz` names it | the first transaction of dnf's history database, the one that installed the system, installed it (read by the engine, below) |
| `origin` | the first repository that offers the installed version (`apt-cache policy`), as its URI, suite and component; `local` when none does | the repository dnf installed the version from, as its history database records it (below); `local` when no transaction names the version |
| `candidate` | the version apt would install (`apt-cache policy`); volatile | the version dnf would upgrade to (`dnf check-update`, from its cache), left out when none is newer; volatile; unavailable (`NoDnfCache`, `NeedsDnf`) when dnf cannot be run (below) |

`candidate` is volatile: it changes whenever the repository metadata is
refreshed, so it is shown with each pass and never stored.

Packages that dpkg lists as `not-installed` (purged, with only a
selection left) are not recorded. On the RHEL family, the `gpg-pubkey`
entries rpm lists are imported signing keys, not packages, and are left
out.

## Nothing is written on the host

- `apt-mark` and `apt-cache` rebuild apt's cache files in
  `/var/cache/apt` when they run as root and the files are out of date.
  The kind turns the cache files off for its own run
  (`-o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache=`, documented in
  apt.conf(5)), so nothing is written.
- The kind never runs `dnf` as root: even reading from its cache, run as
  root it writes its history database and its log files. `candidate` on the
  RHEL family comes from `dnf -C -q check-update`, run by `setpriv` as the
  login user (`SUDO_USER`) when the step is root through sudo, as `nobody`
  when the login is root itself, and as the account itself when it is an
  ordinary one (the facts step does the same for the pending update
  counts; see the kinds reference). `-C` keeps dnf to the metadata it
  holds: nothing is downloaded. The listing gives the version each package
  would be upgraded to (the last line wins when a name is listed
  twice); a package it does not list has no candidate, and the lines
  after "Obsoleting Packages" are not read. A host with no repository
  metadata gives `candidate` the reason `NoDnfCache` (Lemano never
  refreshes it: that is a download and a write); a host without `dnf`,
  without `setpriv`, or without an account to run dnf as, the reason
  `NeedsDnf`; both are listed in `unavailable`, never left empty, and do
  not make the pass partial. Any other failure of dnf is an error of the
  pass, and `candidate` is left out. The one write is the folder dnf keeps
  for the account, `/var/tmp/dnf-<user>-<random>`, shared with the facts
  step.
- `manual`, `origin` and `installedWithSystem` on the RHEL family come
  from dnf's history database
  (`/var/lib/dnf/history.sqlite` and its write-ahead log
  `history.sqlite-wal`, which holds the latest transactions until SQLite
  moves them into the main file). The step reports them as unavailable
  (`NeedsDnf`); the engine then fetches both files on the
  same session, compressed when the host has `gzip`, reads them in memory
  and never stores them. A package counts as installed by hand when the
  reason of its latest transaction is "user", or when no transaction
  names it (installed with `rpm` directly), as dnf itself decides that a
  package was installed by a user. `origin` is the repository ID that the
  latest transaction for the installed version names, as `dnf repoquery
  --installed --qf "%{from_repo}"` says: `baseos`, `@System` for a package dnf
  found installed already, `@commandline` for a file it was given; `local`
  when no transaction names the version (installed with `rpm` directly,
  for which dnf says nothing). `installedWithSystem` is set when the
  history's first transaction installed the package: the system's own
  install. Without a history database, `manual`, `installedWithSystem` and
  `origin` are unavailable with the reason `NoDnfHistory`; when the
  database cannot be read, with `DnfHistoryNotRead`, and the pass names the
  error.
- `held` on the RHEL family comes from the versionlock plugin's own files:
  `/etc/dnf/plugins/versionlock.conf` (whether the plugin is enabled, and
  where its list is) and the list itself. Lines starting with `#` are
  comments, lines starting with `!` exclude a version and lock nothing;
  every other line is a package specification, matched against the
  package's name, name and architecture, and name, epoch, version, release
  and architecture, as the plugin matches them. Without the plugin nothing
  is held.

## Errors and privilege

The package databases are readable by every user: the kind reads the same
without root.

- A host with neither `dpkg-query` nor `rpm` is not supported: the kind
  prints one record that says so (`lemano_emit_unsupported`) and nothing
  else. That is not an error: the kind is recorded as not supported on
  this host, it has no objects, and the pass stays complete. The facts
  step reports no installed kernel there for the same reason.
- A tool that fails (`dpkg-query -W`, `apt-mark`, `apt-cache`, `rpm -qa`)
  gives an error naming it; the fields it would have given are left out.
- A versionlock file only root may read is reported as permission denied,
  and `held` is left out.

## Limits

- The versionlock plugin of dnf 5 (RHEL 10 and later) keeps its locks in
  another file, which is not read yet. dnf 5 keeps its history in another
  database too, which is not read either: `manual` is then unavailable.
- On the Debian family, `origin` follows the repository metadata: when a
  repository stops offering the installed version, `origin` becomes
  `local`. On the RHEL family it is where dnf installed the version from,
  which does not change when a repository stops offering it.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`case.json` names the fake tools, `root/` the files read, and
`expected.json` the objects and errors the step must print.
