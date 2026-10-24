#!/bin/sh
# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Runs once while an image is built, after systemd, sshd and sudo are
# installed. The Dockerfiles copy the files of lab/images/common to
# /tmp/lab first.
#
# Usage: setup.sh <1|0>   1 gives the lemano account passwordless sudo,
#                         0 leaves it without any sudo rule.
set -eu

sudo_enabled=${1:?usage: setup.sh 1|0}
src=/tmp/lab

# The account that Lemano logs in as. Its password is "*", not "!": no
# password can match it, and sshd does not treat the account as locked, so
# a public key still works.
useradd --create-home --shell /bin/bash --user-group lemano
usermod --password '*' lemano
install -d -m 0700 -o lemano -g lemano /home/lemano/.ssh

install -d -m 0755 /etc/ssh/sshd_config.d
install -m 0644 "$src/sshd-lab.conf" /etc/ssh/sshd_config.d/00-lemano-lab.conf

if [ "$sudo_enabled" = 1 ]; then
	install -d -m 0750 /etc/sudoers.d
	install -m 0440 "$src/sudoers-lemano" /etc/sudoers.d/lemano
	visudo --check --file /etc/sudoers.d/lemano
fi

# Host keys are made at the first boot of each container. The RHEL family
# does it with its own sshd-keygen@ units; a second generator would race
# with them, so the Debian family gets ours.
rm -f /etc/ssh/ssh_host_*
if [ ! -e /usr/lib/systemd/system/sshd-keygen@.service ]; then
	install -m 0644 "$src/lemano-lab-hostkeys.service" /etc/systemd/system/lemano-lab-hostkeys.service
	systemctl enable lemano-lab-hostkeys.service
fi

# A container has no console tty and no kernel module tree: these units
# would only fail and leave systemd "degraded".
systemctl mask getty@tty1.service console-getty.service systemd-modules-load.service

# An empty /etc/machine-id makes systemd create a new machine ID at first
# boot, so every container gets its own. The package scripts of systemd
# write a real one while an image is built; it must not be kept, or every
# host of an image would share it.
: >/etc/machine-id
rm -f /var/lib/dbus/machine-id
