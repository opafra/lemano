# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only

# Lab host: Ubuntu 26.04 with systemd as PID 1, sshd and the lemano account.
# For the lab only; see ../../compose.yaml.
#
# Base image (official, by digest): ubuntu:resolute-20260927, pushed
# 2026-10-04.
FROM ubuntu:resolute-20260927@sha256:f144425ff09be612d6d9ad965196e9cdc23dae1f42110a8a11a3e9a8198759f7

ARG DEBIAN_FRONTEND=noninteractive
# Build argument: 1 gives lemano passwordless sudo, 0 leaves it without sudo.
ARG LEMANO_SUDO=1

# systemd looks at this to know it runs in a container, and exits on
# SIGRTMIN+3, not on SIGTERM (https://systemd.io/CONTAINER_INTERFACE/).
ENV container=docker
STOPSIGNAL SIGRTMIN+3

# Both sudo implementations, as on a stock server: since Ubuntu 25.10,
# sudo-rs is installed alongside sudo and chosen as the default.
RUN apt-get update \
    && apt-get install --yes --no-install-recommends \
        systemd systemd-sysv libpam-systemd dbus openssh-server sudo sudo-rs \
    && rm -rf /var/lib/apt/lists/*

# The tools the kinds read: sysctl (procps), the nftables firewall, cron,
# and ufw, installed but inactive as on a fresh Ubuntu server. A separate
# layer, so that the layer above stays cached.
RUN apt-get update \
    && apt-get install --yes --no-install-recommends procps nftables cron ufw \
    && rm -rf /var/lib/apt/lists/*

COPY common/ /tmp/lab/
RUN sh /tmp/lab/setup.sh "$LEMANO_SUDO" && rm -rf /tmp/lab

# Build argument: more packages, for the hosts that need them. Ansible's apt
# module installs python3-apt itself, which needs a network this lab lacks.
ARG LEMANO_EXTRA_PACKAGES=""
RUN if [ -n "$LEMANO_EXTRA_PACKAGES" ]; then \
        apt-get update \
        && apt-get install --yes --no-install-recommends $LEMANO_EXTRA_PACKAGES \
        && rm -rf /var/lib/apt/lists/*; \
    fi

CMD ["/sbin/init"]
