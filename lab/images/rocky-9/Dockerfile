# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only

# Lab host: Rocky Linux 9 with systemd as PID 1, sshd and the lemano
# account. For the lab only; see ../../compose.yaml.
#
# Base image (by digest): rockylinux/rockylinux:9.8.20260525.0, pushed
# 2026-06-12. The Rocky project publishes its images as rockylinux/rockylinux;
# the older "rockylinux" library image on Docker Hub stopped at 9.3 in 2024.
#
# Rocky publishes no dated snapshots of its repositories, so packages come
# from the vault tree of the base image's minor release (ROCKY_MINOR), which
# no longer changes once the next minor release is out. A build that cannot
# find the tree fails; it never takes other versions. To move both forward,
# see "Moving the lab's package snapshots" in CONTRIBUTING.md.
FROM rockylinux/rockylinux:9.8.20260525.0@sha256:8101994123cf3d0a8fee517bee7f39e555c7d92bd2d9eb3303cc988a0eeed00f

# Build argument: the minor release whose vault tree the packages come from.
ARG ROCKY_MINOR=9.8
# Build argument: 1 gives lemano passwordless sudo, 0 leaves it without sudo.
ARG LEMANO_SUDO=1

# systemd looks at this to know it runs in a container, and exits on
# SIGRTMIN+3, not on SIGTERM (https://systemd.io/CONTAINER_INTERFACE/).
ENV container=docker
STOPSIGNAL SIGRTMIN+3

COPY rocky-9/vault.repo /tmp/vault-repos/vault.repo
RUN dnf install --assumeyes --setopt=install_weak_deps=False \
        --setopt=reposdir=/tmp/vault-repos --releasever="$ROCKY_MINOR" \
        systemd openssh-server sudo \
    && dnf clean all \
    && systemctl enable sshd.service

# The tools the kinds read: sysctl (procps-ng), the nftables firewall,
# cron (cronie) and firewalld, the family's default firewall service. A
# separate layer, so that the layer above stays cached.
RUN dnf install --assumeyes --setopt=install_weak_deps=False \
        --setopt=reposdir=/tmp/vault-repos --releasever="$ROCKY_MINOR" \
        procps-ng nftables cronie firewalld \
    && dnf clean all \
    && systemctl enable crond.service firewalld.service

COPY common/ /tmp/lab/
RUN sh /tmp/lab/setup.sh "$LEMANO_SUDO" && rm -rf /tmp/lab /tmp/vault-repos

# The lab has no route out, so the timer that refreshes dnf's cache would
# fail ten minutes after the first boot and leave its service "failed": a
# change on the host that no test made, in the middle of a run.
RUN systemctl mask dnf-makecache.timer

CMD ["/sbin/init"]
