#!/usr/bin/env bash
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Stops the test lab, removes its containers, network and volumes, and
# deletes the throwaway keys and target files in lab/.state/. The images
# stay, so the next lab/up.sh is quick.
#
# It needs only bash and docker.  Run it from anywhere:  bash lab/down.sh
set -euo pipefail
export MSYS_NO_PATHCONV=1

cd "${BASH_SOURCE[0]%/*}"

docker compose --file compose.yaml --profile '*' down --volumes --remove-orphans
rm -rf .state
