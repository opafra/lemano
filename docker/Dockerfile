# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: AGPL-3.0-only

# The release image. It is not built from the source: the release copies
# the programs it has already built into a folder per platform
# (linux/amd64, linux/arm64) beside this file, which is why a plain
# `docker build` of this folder finds nothing to copy.
#
# The image holds lemano and lemano-ansible and the OpenSSH client, which
# every read goes through. It does not hold Ansible: `lemano ansible`
# commands that run Ansible need it installed in a derived image.
FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

ARG TARGETPLATFORM

# A fixed, unprivileged account. The store is created in its home
# (~/.local/share/lemano) and the key file in ~/.config/lemano, so a volume
# mounted at either starts out owned by the account.
RUN apk add --no-cache openssh-client \
	&& adduser -D -u 10001 -h /home/lemano lemano \
	&& mkdir -p /home/lemano/.ssh /home/lemano/.config/lemano /home/lemano/.local/share/lemano \
	&& chmod 0700 /home/lemano/.ssh /home/lemano/.config/lemano /home/lemano/.local/share/lemano \
	&& chown -R lemano:lemano /home/lemano

COPY $TARGETPLATFORM/lemano $TARGETPLATFORM/lemano-ansible /usr/bin/
COPY LICENSE /usr/share/licenses/lemano/LICENSE

USER lemano
WORKDIR /home/lemano
ENTRYPOINT ["lemano"]
