# ContainerMount

A bind mount of a container: the host folder or file a container uses,
and where it sees it. With these, a file no package owns under a folder a
container uses is explained by that container.

## Identity

The container's name followed by the path inside it:
`web/etc/nginx/conf.d`.

## What is read

| Field | Meaning |
|---|---|
| `engine` | `docker` or `podman`, whichever is installed (docker first). |
| `container` | The container's name. |
| `project` | Its compose project, from the `com.docker.compose.project` label; absent without one. |
| `source` | The host path. |
| `destination` | The path inside the container. |

Every container is read, running or not, with `container ls --all
--quiet` and `container inspect`: the mounts of type `bind`. Volumes and
temporary file systems are not host paths and are left out. The commands
only read.

## When it is off

Without docker or podman the kind is not supported on the host. When a
command fails, the step says so with an error and reads nothing.

## Root

The engines' commands usually need root, or membership of the engine's
group.
