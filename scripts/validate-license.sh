#!/usr/bin/env bash
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Checks that every source file starts with the project's licence header:
#
#   SPDX-FileCopyrightText: The Lemano Authors
#   SPDX-License-Identifier: AGPL-3.0-only   (Apache-2.0 under schemas/)
#
# in the file's comment syntax. Documentation, test data and files that
# cannot hold a comment are not checked; the LICENSE file of their
# directory applies to them.
set -euo pipefail

cd "$(dirname "$0")/.."

find_files() {
	find . \( -path ./.git -o -path ./bin -o -path ./lab/.state -o -name testdata \) -prune -o \
		-type f \( -name '*.go' -o -name '*.sh' -o -name '*.yaml' -o -name '*.yml' -o -name '*.sql' \
		-o -name '*.service' -o -name Dockerfile -o -name Makefile \) -print
}

failed=0
while IFS= read -r file; do
	license='AGPL-3.0-only'
	case "$file" in ./schemas/*) license='Apache-2.0' ;; esac
	header=$(head -n 12 "$file")
	if ! grep -q 'SPDX-FileCopyrightText: The Lemano Authors' <<<"$header" ||
		! grep -q "SPDX-License-Identifier: $license\$" <<<"$header"; then
		echo "missing or wrong licence header (want $license): $file"
		failed=1
	fi
done < <(find_files | sort)

exit "$failed"
