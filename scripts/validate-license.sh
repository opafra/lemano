#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# Checks that every source file starts with the project's licence header:
#
#   SPDX-FileCopyrightText: The Lemano Authors
#   SPDX-License-Identifier: Apache-2.0   (GPL-3.0-or-later under
#                                          integrations/ansible/ and for
#                                          the scripts that use Ansible's
#                                          own code)
#
# in the file's comment syntax. Documentation (docs/, its example files
# included), test data and files that cannot hold a comment are not
# checked; the LICENSE file of their directory applies to them.
set -eu

cd "$(dirname "$0")/.."

find_files() {
	find . \( -path ./.git -o -path ./bin -o -path ./lab/.state -o -path ./docs -o -name testdata \) -prune -o \
		-type f \( -name '*.go' -o -name '*.sh' -o -name '*.yaml' -o -name '*.yml' -o -name '*.sql' \
		-o -name '*.py' -o -name '*.service' -o -name Dockerfile -o -name Makefile \) -print
}

failed=0
list=$(find_files | sort)
while IFS= read -r file; do
	[ -n "$file" ] || continue
	license='Apache-2.0'
	case "$file" in
	./integrations/ansible/* | ./internal/integrations/ansible/scan.py | ./internal/integrations/ansible/evalcallback.py) license='GPL-3.0-or-later' ;;
	esac
	header=$(head -n 12 "$file")
	if ! printf '%s\n' "$header" | grep -q 'SPDX-FileCopyrightText: The Lemano Authors' ||
		! printf '%s\n' "$header" | grep -q "SPDX-License-Identifier: $license\$"; then
		echo "missing or wrong licence header (want $license): $file"
		failed=1
	fi
done <<EOF
$list
EOF

exit "$failed"
