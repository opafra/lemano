#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Stops the test lab, removes its containers, network and volumes, and
# deletes the throwaway keys and target files in lab/.state/. The images
# stay, so the next lab/up.sh is quick.
#
# It needs only a POSIX shell and docker. Run it from anywhere:
#   sh lab/down.sh
set -eu
MSYS_NO_PATHCONV=1
export MSYS_NO_PATHCONV

cd "$(dirname "$0")"

docker compose --file compose.yaml --profile '*' down --volumes --remove-orphans
rm -rf .state
