<!--
SPDX-FileCopyrightText: The Lemano Authors
SPDX-License-Identifier: AGPL-3.0-only
-->

# Security policy

Lemano connects to servers over SSH and keeps an encrypted record of their
state, so we take security reports seriously.

## Reporting a vulnerability

Please do not report security issues in public issues, discussions or pull
requests.

Report them privately through GitHub's
[private vulnerability reporting](https://github.com/opafra/lemano/security/advisories/new).
Include what you found, how to reproduce it, and the version or commit you
tested. We acknowledge reports within 7 days, work with you on a fix and on
the disclosure, and credit you in the advisory unless you prefer
otherwise.

Issues of particular interest include anything that could expose
credentials or stored data, bypass host key verification, leave software or
files on a managed server, or let a managed server affect the machine that
runs Lemano.

## Supported versions

Lemano has not been released yet. Until the first release, fixes are made
on the `main` branch only.
