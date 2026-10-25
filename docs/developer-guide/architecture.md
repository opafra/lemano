# Architecture

This page is a map of the code for contributors: where things live and
which rules hold everywhere. It describes only what changes rarely; the
details are in each package's documentation.

## Overview

Lemano runs on an operator's workstation. For each target server it opens
one SSH connection, sends a POSIX shell script on standard input, and reads
back a line-based stream of records. The engine turns those records into a
discovery document, compares it with the latest generation in the local
store, and writes a new generation only when something that counts has
changed. Every generation is canonicalised and hashed, and each one
includes its parent's hash, so the whole history can be verified.

The command-line tool and the engine are separate parts. The CLI builds
requests, sends them through a client, and prints the responses. Today the
client calls the engine in the same process; a network client can replace
it later without changing the CLI.

## Codemap

Packages marked *planned* do not exist yet.

| Path | What it holds |
|---|---|
| `cmd/lemano` | The `main` package. It only starts the CLI. |
| `internal/cli` | The commands, one file per command, built with cobra; output formats and exit codes. Imports only `api/v1alpha1` and `client`. |
| `api/v1alpha1` | Request and response types and typed errors: the boundary between the CLI and the engine. |
| `client` | The client the CLI uses to reach the engine, today in the same process. It finds the store and the key, and loads target files. |
| `internal/engine` | Orchestration: discovery passes (lock, connect, identity script, discovery document, decision, record), targets, history and blind windows, diff, verify. |
| `internal/store` | The SQLite store: schema and migrations, generations and the hash chain, objects, encrypted blobs, passes, the locks table. |
| `internal/lock` | The lock per target: one writer at a time, stale-lock takeover, forced unlock. Backed by the store's locks table. |
| `internal/canonical` | Canonical JSON (RFC 8785) and SHA-256 digests. |
| `internal/crypto` | Key providers, sealed store keys, blob encryption, keyed hashes. |
| `internal/connector` | The connector contract: how the engine reaches a target. |
| `internal/connector/ssh` | The SSH connector: sessions, host key pinning, timeouts, `sudo`. |
| `internal/connector/fake` | An in-memory connector that replays recorded output, for tests. |
| `internal/wire` | The parser for the record stream that discovery scripts emit. |
| `internal/discovery` | The embedded discovery scripts and the discovery document builder. |
| `internal/targets` | Loading and validating target files; derived labels and selectors. |
| `internal/testutil` | Helpers shared by tests: recorded identity streams and a connector that replays them. Never imported by production code. |
| `schemas` | JSON Schemas for the file formats, embedded for validation, under Apache-2.0. |
| `lab` | The test hosts: container images and a Compose file, scripts that start and stop them and write their target files, and cloud-init data for a VM. |
| `test/integration` | Integration tests of the engine's packages against the lab, behind the `integration` build tag. |
| `test/e2e` | End-to-end tests of the built `lemano` binary against the lab: exit codes, `-o json` output and the files it writes. Behind the `e2e` build tag. |
| `docs` | User and contributor documentation. |

## Invariants

These hold across the whole code base. A change that breaks one is a bug,
whatever else it fixes.

- **The CLI never imports engine internals.** `cmd/` and `internal/cli`
  depend only on `api/v1alpha1` and `client`. golangci-lint's `depguard`
  rules in `.golangci.yml` enforce it.
- **Secrets are never in plaintext** in the store, in logs, in error
  messages or in test fixtures. Target files hold references to
  credentials, not the credentials themselves. Logs carry target names,
  kinds, paths and errors only.
- **Host keys are pinned.** An unknown host key is refused unless the
  operator accepts it explicitly; a changed host key is always refused.
- **History is append-only.** Generations are numbered and chained by
  hash when they are written, and a stored generation is never changed.
  The canonical JSON of a generation is the record; any other column is a
  copy that verification checks against it.
- **One writer per target.** A command that can write a generation for a
  target takes the target's lock first and never waits for it. A lock is
  taken over only when its holder ran on this host and its process is
  gone; any other lock is freed only by an explicit force-unlock.
- **The store schema only moves forward.** A schema change is a new
  numbered migration in `internal/store/migrations`; a released migration
  is never edited. A store written by a newer version is refused.
- **Raw machine and boot IDs are never stored.** A host is identified by
  an application-specific value derived from its machine ID, never by the
  ID itself.
- **Nothing is installed or written on target hosts.** Scripts travel
  over the SSH session and their commands only read: Lemano writes no file
  on the host. The host still logs the login, and some tools update their
  own metadata as they read.
