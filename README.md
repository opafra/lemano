<!--
SPDX-FileCopyrightText: The Lemano Authors
SPDX-License-Identifier: AGPL-3.0-only
-->

# Lemano

Lemano records what is on a Linux server and how it changes over time.
It connects over SSH and installs nothing on the server. Each observed
state is kept as a numbered generation in a local, encrypted store, and
generations are hash-chained so the history can be verified. The goal is
to show exactly what changed on a server, and when, and to bring it back
to an earlier state.

## Status

Lemano is in early development and is not ready for use. There are no
releases yet, and commands, file formats and the store layout will change
without notice.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for how to build, test and submit
changes, and [docs/developer-guide/architecture.md](docs/developer-guide/architecture.md)
for a map of the code. Please report security issues privately, as
described in [SECURITY.md](SECURITY.md).

## License

The Lemano engine and command-line tool are licensed under the
[GNU Affero General Public License v3.0 only](LICENSE) (`AGPL-3.0-only`).
The JSON Schemas in `schemas/` are licensed under the
[Apache License 2.0](LICENSES/Apache-2.0.txt), so that other tools can use
them freely. Every file carries an SPDX header naming its licence, and the
full licence texts are in [LICENSES/](LICENSES/).
