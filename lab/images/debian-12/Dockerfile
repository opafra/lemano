# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only

# Lab host: Debian 12 with systemd as PID 1, sshd and the lemano account.
# For the lab only; see ../../compose.yaml.
#
# Base image (official, by digest): debian:bookworm-20261005-slim, pushed
# 2026-10-06. Packages come from the snapshot of the archive taken at the
# base image's date (APT_SNAPSHOT), so that a rebuild gives the same versions.
# To move both forward, see "Moving the lab's package snapshots" in
# CONTRIBUTING.md.
FROM debian:bookworm-20261005-slim@sha256:7c7b2c966bc9ee8cedfeef67e0e279108992c77681fa595db4a9d65c06ccc587

ARG DEBIAN_FRONTEND=noninteractive
ARG APT_SNAPSHOT=20261005T000000Z
# Build argument: 1 gives lemano passwordless sudo, 0 leaves it without sudo.
ARG LEMANO_SUDO=1

# systemd looks at this to know it runs in a container, and exits on
# SIGRTMIN+3, not on SIGTERM (https://systemd.io/CONTAINER_INTERFACE/).
ENV container=docker
STOPSIGNAL SIGRTMIN+3

COPY common/apt-snapshot.sh /tmp/apt-snapshot.sh
RUN sh /tmp/apt-snapshot.sh \
        systemd systemd-sysv libpam-systemd dbus openssh-server sudo

# The tools the kinds read: sysctl (procps), the nftables firewall and
# cron. A separate layer, so that the layer above stays cached.
RUN sh /tmp/apt-snapshot.sh procps nftables cron

# Build argument: more packages, for the hosts that need them. The lab has
# no route to the outside, so they are installed when the image is built.
ARG LEMANO_EXTRA_PACKAGES=""
RUN if [ -n "$LEMANO_EXTRA_PACKAGES" ]; then \
        sh /tmp/apt-snapshot.sh $LEMANO_EXTRA_PACKAGES; \
    fi

COPY common/ /tmp/lab/
RUN sh /tmp/lab/setup.sh "$LEMANO_SUDO" && rm -rf /tmp/lab /tmp/apt-snapshot.sh

CMD ["/sbin/init"]
