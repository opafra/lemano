# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only

# Lab host: Ubuntu 26.04 with systemd as PID 1, sshd and the lemano account.
# For the lab only; see ../../compose.yaml.
#
# Base image (official, by digest): ubuntu:resolute-20260927, pushed
# 2026-10-04. Packages come from the snapshot of the archive taken at the
# base image's date (APT_SNAPSHOT), so that a rebuild gives the same versions.
# To move both forward, see "Moving the lab's package snapshots" in
# CONTRIBUTING.md.
FROM ubuntu:resolute-20260927@sha256:f144425ff09be612d6d9ad965196e9cdc23dae1f42110a8a11a3e9a8198759f7

ARG DEBIAN_FRONTEND=noninteractive
ARG APT_SNAPSHOT=20260927T000000Z
# Build argument: 1 gives lemano passwordless sudo, 0 leaves it without sudo.
ARG LEMANO_SUDO=1

# systemd looks at this to know it runs in a container, and exits on
# SIGRTMIN+3, not on SIGTERM (https://systemd.io/CONTAINER_INTERFACE/).
ENV container=docker
STOPSIGNAL SIGRTMIN+3

# Both sudo implementations, as on a stock server: since Ubuntu 25.10,
# sudo-rs is installed alongside sudo and chosen as the default.
COPY common/apt-snapshot.sh /tmp/apt-snapshot.sh
RUN sh /tmp/apt-snapshot.sh \
        systemd systemd-sysv libpam-systemd dbus openssh-server sudo sudo-rs

# The tools the kinds read: sysctl (procps), the nftables firewall, cron,
# and ufw, installed but inactive as on a fresh Ubuntu server. A separate
# layer, so that the layer above stays cached.
RUN sh /tmp/apt-snapshot.sh procps nftables cron ufw

COPY common/ /tmp/lab/
RUN sh /tmp/lab/setup.sh "$LEMANO_SUDO" && rm -rf /tmp/lab

# Build argument: more packages, for the hosts that need them. Ansible's apt
# module installs python3-apt itself, which needs a network this lab lacks.
ARG LEMANO_EXTRA_PACKAGES=""
RUN if [ -n "$LEMANO_EXTRA_PACKAGES" ]; then \
        sh /tmp/apt-snapshot.sh $LEMANO_EXTRA_PACKAGES; \
    fi \
    && rm -f /tmp/apt-snapshot.sh

CMD ["/sbin/init"]
