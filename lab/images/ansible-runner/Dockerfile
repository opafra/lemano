# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only

# The image the end-to-end tests run in when they exercise a real Ansible:
# the Go toolchain's image, plus Python and ansible-core. The tests that
# need ansible-inventory and ansible are skipped where those are not on
# PATH, so the ordinary test image runs everything else. jq is there for
# the test of the summary's webhook recipe, which pipes JSON through it;
# sshpass lets Ansible log in with a password, for the test that records
# a run on a host whose password comes from the inventory. Both come from
# the base image's Debian archive, like python3-venv.
#
# Base image (official, by digest): golang:1.27.3, the image the other
# tests run in.
FROM golang:1.27.3@sha256:f20d83a83e18dbd2a4714b8ffd4b30b287b6243962dd75608e86abcc63ba4efc

ARG DEBIAN_FRONTEND=noninteractive

# ansible-core is installed into its own virtual environment, from the
# hashed requirements only: pip refuses any file whose hash is not listed,
# and builds nothing (wheels only, dependencies named in the file).
# ansible-lint is there for the test that lints an exported project; its
# --version run imports it, so a dependency missing from the file fails
# the build.
RUN apt-get update \
    && apt-get install --yes --no-install-recommends python3-venv jq sshpass \
    && rm -rf /var/lib/apt/lists/*
COPY requirements.txt /tmp/requirements.txt
RUN python3 -m venv /opt/ansible \
    && /opt/ansible/bin/pip install --no-cache-dir --require-hashes \
        --only-binary=:all: --no-deps -r /tmp/requirements.txt \
    && rm /tmp/requirements.txt \
    && /opt/ansible/bin/ansible --version \
    && /opt/ansible/bin/ansible-lint --version

# Ansible wants a UTF-8 locale, and a home it can write to (the tests set
# their own).
ENV PATH=/opt/ansible/bin:${PATH} \
    LC_ALL=C.UTF-8
