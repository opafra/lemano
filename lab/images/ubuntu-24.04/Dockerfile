# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only

# Lab host: Ubuntu 24.04 with systemd as PID 1, sshd and the lemano account.
# For the lab only; see ../../compose.yaml.
#
# Base image (official, by digest): ubuntu:noble-20260917, pushed 2026-10-04.
# Packages come from the snapshot of the archive taken at the base image's
# date (APT_SNAPSHOT), so that a rebuild gives the same versions. To move
# both forward, see "Moving the lab's package snapshots" in CONTRIBUTING.md.
FROM ubuntu:noble-20260917@sha256:534baea6a22c03a63003dbc8dbe78fe34bc0d7e595d9a9dc9834884ff530eb55

ARG DEBIAN_FRONTEND=noninteractive
ARG APT_SNAPSHOT=20260917T000000Z
# Build argument: 1 gives lemano passwordless sudo, 0 leaves it without sudo.
ARG LEMANO_SUDO=1

# systemd looks at this to know it runs in a container, and exits on
# SIGRTMIN+3, not on SIGTERM (https://systemd.io/CONTAINER_INTERFACE/).
ENV container=docker
STOPSIGNAL SIGRTMIN+3

COPY common/apt-snapshot.sh /tmp/apt-snapshot.sh
RUN sh /tmp/apt-snapshot.sh \
        systemd systemd-sysv libpam-systemd dbus openssh-server sudo

# The tools the kinds read: sysctl (procps), the nftables firewall, cron,
# and ufw, installed but inactive as on a fresh Ubuntu server. A separate
# layer, so that the layer above stays cached.
RUN sh /tmp/apt-snapshot.sh procps nftables cron ufw

COPY common/ /tmp/lab/
RUN sh /tmp/lab/setup.sh "$LEMANO_SUDO" && rm -rf /tmp/lab /tmp/apt-snapshot.sh

CMD ["/sbin/init"]
