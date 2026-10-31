# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: Apache-2.0
#
# The ContainerMount kind's read step. With LEMANO_OP=discover it prints
# one object per bind mount of each container that Docker or Podman
# knows of, running or not: the host folder or file (Source) a container
# sees at a path inside it (Destination), as docker container inspect
# lists them under Mounts with Type bind. The compose project is the
# container's com.docker.compose.project label.
#
# The engines' commands only read. Without docker or podman the kind is
# not supported on the host; a command that fails is an error.
#
# The helper library is defined before this step runs.
# shellcheck disable=SC2154 # lemano_awk comes from the helper library
# shellcheck disable=SC2016 # a Go template for the engine, not shell

case ${LEMANO_OP:-discover} in
discover) ;;
*)
	lemano_emit_error ContainerMount "" "operation ${LEMANO_OP} is not supported"
	exit 0
	;;
esac

engine=
if command -v docker >/dev/null 2>&1; then
	engine=docker
elif command -v podman >/dev/null 2>&1; then
	engine=podman
else
	lemano_emit_unsupported ContainerMount
	exit 0
fi

tool_time=${LEMANO_COMMAND_TIMEOUT:-60}
tool_time=$((tool_time / 2))

rc=0
ids=$(lemano_with_timeout "$tool_time" "$engine" container ls --all --quiet 2>/dev/null) || rc=$?
if [ "$rc" -ne 0 ]; then
	lemano_emit_error ContainerMount "$engine" "$engine container ls failed"
	exit 0
fi
[ -n "$ids" ] || exit 0

# One line per bind mount: the container's name, its compose project,
# the mount's source and destination, tab-separated.
format='{{$n := .Name}}{{$p := index .Config.Labels "com.docker.compose.project"}}{{range .Mounts}}{{if eq .Type "bind"}}{{$n}}	{{$p}}	{{.Source}}	{{.Destination}}
{{end}}{{end}}'
rc=0
# shellcheck disable=SC2086 # one container ID per word
mounts=$(lemano_with_timeout "$tool_time" "$engine" container inspect --format "$format" $ids 2>/dev/null) || rc=$?
if [ "$rc" -ne 0 ]; then
	lemano_emit_error ContainerMount "$engine" "$engine container inspect failed"
	exit 0
fi

printf '%s\n' "$mounts" | awk -F '\t' -v engine="$engine" "$lemano_awk"'
	NF >= 4 && $3 ~ /^\// && $4 ~ /^\// {
		name = $1
		sub(/^\//, "", name)
		id = name $4
		lemano_o("ContainerMount", id, "engine", engine)
		lemano_o("ContainerMount", id, "container", name)
		if ($2 != "" && $2 != "<no value>") lemano_o("ContainerMount", id, "project", $2)
		lemano_o("ContainerMount", id, "source", $3)
		lemano_o("ContainerMount", id, "destination", $4)
	}'
