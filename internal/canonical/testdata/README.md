<!--
SPDX-FileCopyrightText: The Lemano Authors
SPDX-License-Identifier: AGPL-3.0-only
-->

# Test data for internal/canonical

Everything under `cyberphone/` comes from the repository of the author of
RFC 8785, <https://github.com/cyberphone/json-canonicalization>, and keeps
that project's licence (Apache-2.0, copyright WebPKI.org).

- `cyberphone/input/*.json`, `cyberphone/output/*.json`,
  `cyberphone/outhex/*.txt`: the files of the same names in that
  repository's `testdata` directory, copied unchanged from its `master`
  branch on 24 October 2026. Each input is JSON to canonicalise, the
  matching output is the expected result, and the `outhex` file is the same
  expected result as hexadecimal bytes.
- `cyberphone/es6numbers-1000.txt`: the first 1000 lines of the repository's
  ES6 number test file (`es6testfile100m.txt`, 100 million lines, published as
  a release asset). Each line is `<IEEE 754 bits in hex>,<expected text>`.
  The file was generated with the repository's `testdata/numgen.go`, set to
  produce 1000 lines, and its SHA-256 matches the value that the project's
  `testdata/README.md` lists for the first 1000 lines
  (`be18b62b6f69cdab33a7e0dae0d9cfa869fda80ddc712221570f9f40a5878687`).
  The test checks that digest too, so the file cannot drift.

The examples printed in RFC 8785 itself are in `canonical_test.go`, with the
section they come from.
