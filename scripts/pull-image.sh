#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# Pulls a container image, trying up to three times. Docker makes a single
# attempt and gives up when the registry is slow to answer for a moment;
# a job pulls first with this script so that such a moment does not fail it.
#
#   sh scripts/pull-image.sh IMAGE
set -eu

image=${1:?usage: pull-image.sh IMAGE}
attempt=1
until docker pull --quiet "$image"; do
	if [ "$attempt" -ge 3 ]; then
		echo "could not pull $image after $attempt attempts" >&2
		exit 1
	fi
	attempt=$((attempt + 1))
	echo "pulling $image failed; trying again in 15 seconds" >&2
	sleep 15
done
