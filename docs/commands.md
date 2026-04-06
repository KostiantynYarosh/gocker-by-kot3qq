# wingocker CLI - Command Reference

All commands communicate with `wingockerd` over the named pipe `\\.\pipe\wingocker`. Make sure the daemon is running before using any command.

---

## run

Create and start a container. By default runs in the foreground - waits for the container to exit, then prints its output.

```
wingocker run [OPTIONS] IMAGE [CMD...]
```

**Arguments**

| Argument | Description |
|---|---|
| `IMAGE` | Image name and optional tag, e.g. `alpine`, `nginx:alpine`, `myapp:1.0` |
| `CMD...` | Command to run inside the container. Overrides the image's default `CMD`. Everything after the image name is treated as the command - flags like `-c` are passed through, not parsed by wingocker. |

**Flags**

| Flag | Short | Default | Description |
|---|---|---|---|
| `--name` | | | Assign a name to the container. Used for DNS resolution between containers. |
| `--network` | | `bridge` | Network to attach the container to. Use a network created with `network create`, or `none` to disable networking. |
| `--detach` | `-d` | `false` | Run in the background. Prints the short container ID and returns immediately. |
| `--rm` | | `false` | Remove the container automatically after it exits (foreground mode only). |
| `--env` | `-e` | | Set environment variables. Can be repeated. Format: `KEY=value`. |
| `--publish` | `-p` | | Publish a container port to the host. Format: `hostPort:containerPort`. Can be repeated. |
| `--volume` | `-v` | | Bind mount a host path into the container. Format: `hostPath:containerPath` or `hostPath:containerPath:ro`. Can be repeated. |
| `--tty` | `-t` | `false` | Allocate a pseudo-TTY. |
| `--interactive` | `-i` | `false` | Keep STDIN open. |
| `--memory` | `-m` | | Memory limit. Accepts suffixes: `512m`, `1g`. |

**Examples**

```powershell
# One-shot command
wingocker run alpine echo hello

# Background nginx, port forwarded
wingocker run -d -p 8080:80 --name web nginx:alpine

# Interactive shell
wingocker run -it alpine sh

# Mount a directory
wingocker run -v C:\data:/data alpine ls /data

# Custom env vars
wingocker run -e DEBUG=1 -e PORT=3000 myapp:latest

# Auto-remove after exit
wingocker run --rm alpine date

# Connect to a custom network
wingocker run --rm --network mynet alpine ping -c3 web

# Override the default command
wingocker run alpine sh -c "echo hello && sleep 1"
```

---

## ps

List containers.

```
wingocker ps [OPTIONS]
```

**Flags**

| Flag | Short | Default | Description |
|---|---|---|---|
| `--all` | `-a` | `false` | Show all containers, including stopped ones. Without this flag only running containers are shown. |

**Output columns**

`CONTAINER ID` - `IMAGE` - `COMMAND` - `STATUS` - `NAME`

---

## start

Start a container that was previously created or stopped.

```
wingocker start CONTAINER
```

**Arguments**

| Argument | Description |
|---|---|
| `CONTAINER` | Container name, full ID, or short ID prefix. |

---

## stop

Gracefully stop a running container. Sends SIGTERM, then SIGKILL after the timeout.

```
wingocker stop [OPTIONS] CONTAINER
```

**Arguments**

| Argument | Description |
|---|---|
| `CONTAINER` | Container name, full ID, or short ID prefix. |

**Flags**

| Flag | Short | Default | Description |
|---|---|---|---|
| `--time` | `-t` | `10` | Seconds to wait for graceful shutdown before sending SIGKILL. |

---

## kill

Immediately send SIGKILL to a container.

```
wingocker kill CONTAINER
```

**Arguments**

| Argument | Description |
|---|---|
| `CONTAINER` | Container name, full ID, or short ID prefix. |

---

## rm

Remove a stopped container and its data.

```
wingocker rm [OPTIONS] CONTAINER
```

**Arguments**

| Argument | Description |
|---|---|
| `CONTAINER` | Container name, full ID, or short ID prefix. |

**Flags**

| Flag | Short | Default | Description |
|---|---|---|---|
| `--force` | `-f` | `false` | Kill the container if it's still running, then remove it. |

---

## logs

Fetch the stdout and stderr of a container.

```
wingocker logs [OPTIONS] CONTAINER
```

**Arguments**

| Argument | Description |
|---|---|
| `CONTAINER` | Container name, full ID, or short ID prefix. |

**Flags**

| Flag | Short | Default | Description |
|---|---|---|---|
| `--follow` | `-f` | `false` | Keep streaming new log output. |

---

## inspect

Return the full internal state of a container as JSON.

```
wingocker inspect CONTAINER
```

**Arguments**

| Argument | Description |
|---|---|
| `CONTAINER` | Container name, full ID, or short ID prefix. |

---

## pull

Pull an image from a container registry (Docker Hub by default).

```
wingocker pull IMAGE
```

**Arguments**

| Argument | Description |
|---|---|
| `IMAGE` | Image reference. Examples: `alpine`, `nginx:1.25`, `ghcr.io/org/repo:tag`. |

---

## images

List all locally available images.

```
wingocker images
```

**Output columns**

`REPOSITORY` - `TAG` - `IMAGE ID` - `SIZE`

---

## rmi

Remove a local image.

```
wingocker rmi IMAGE
```

**Arguments**

| Argument | Description |
|---|---|
| `IMAGE` | Image name, tag, or ID. |

---

## build

Build an image from a Dockerfile and a build context directory.

```
wingocker build [OPTIONS] CONTEXT
```

**Arguments**

| Argument | Description |
|---|---|
| `CONTEXT` | Path to the build context directory. The Dockerfile is expected inside this directory unless `--file` is set. |

**Flags**

| Flag | Short | Default | Description |
|---|---|---|---|
| `--tag` | `-t` | | Name and optionally tag for the resulting image. Format: `name:tag`. Can be repeated to apply multiple tags. |
| `--file` | `-f` | `CONTEXT/Dockerfile` | Path to an alternative Dockerfile. |

**Supported Dockerfile instructions**

`FROM`, `RUN`, `COPY`, `ADD`, `WORKDIR`, `ENV`, `ARG`, `CMD`, `ENTRYPOINT`, `USER`, `LABEL`, `EXPOSE`, `VOLUME`

**Examples**

```powershell
# Build with a tag
wingocker build -t myapp:latest .

# Build from a subdirectory with a custom Dockerfile
wingocker build -t myapp:dev -f ./docker/Dockerfile.dev .

# Multiple tags
wingocker build -t myapp:latest -t myapp:1.0 .
```

---

## network create

Create a new bridge network. Containers on the same network can reach each other by name.

```
wingocker network create NAME
```

**Arguments**

| Argument | Description |
|---|---|
| `NAME` | Name for the new network. |

The default subnet is `172.20.0.0/16` with gateway `172.20.0.1`. A Linux bridge (`br-<id>`) and iptables MASQUERADE rule are created inside WSL2.

---

## network ls

List all networks.

```
wingocker network ls
```

**Output columns**

`NETWORK ID` - `NAME` - `DRIVER` - `SUBNET`

---

## network rm

Remove a network. The bridge and iptables rules are cleaned up inside WSL2.

```
wingocker network rm NETWORK
```

**Arguments**

| Argument | Description |
|---|---|
| `NETWORK` | Network name, full ID, or short ID prefix. |

---

## volume create

Create a named volume.

```
wingocker volume create NAME
```

**Arguments**

| Argument | Description |
|---|---|
| `NAME` | Name for the volume. |

---

## volume ls

List all volumes.

```
wingocker volume ls
```

**Output columns**

`DRIVER` - `VOLUME NAME`

---

## volume rm

Remove a named volume.

```
wingocker volume rm VOLUME
```

**Arguments**

| Argument | Description |
|---|---|
| `VOLUME` | Volume name. |

---

## version

Print version and runtime information.

```
wingocker version
```

---

## setup

One-time setup. Must be run as Administrator.

```
wingocker setup [OPTIONS]
```

Performs the full installation:
1. Enables WSL2 Windows features (may require a reboot)
2. Downloads a minimal Alpine Linux rootfs and imports it as a WSL2 distro named `wingocker`
3. Downloads and installs `runc` inside the distro
4. Installs `wingocker-agent` inside the distro
5. Registers `wingockerd.exe` as a Windows Service (auto-starts at boot)
6. Adds the install directory to the system `PATH`

**Flags**

| Flag | Default | Description |
|---|---|---|
| `--data-dir` | `C:\ProgramData\wingocker` | Where wingocker stores images, containers, volumes, and the database. |
| `--install-dir` | `C:\Program Files\wingocker` | Where the binaries are installed. |
| `--agent-bin` | `<install-dir>\wingocker-agent` | Path to a pre-built Linux agent binary. Useful for development builds. |
| `--skip-service` | `false` | Skip Windows Service registration. The daemon won't auto-start at boot. |
| `--skip-path` | `false` | Skip adding the install directory to `PATH`. |

---

## uninstall

Remove wingocker. Prompts for confirmation before doing anything.

```
wingocker uninstall [OPTIONS]
```

Stops the Windows Service, unregisters it, and removes the WSL2 distro.

**Flags**

| Flag | Default | Description |
|---|---|---|
| `--delete-data` | `false` | Also delete `C:\ProgramData\wingocker` - this removes all images, containers, and volumes. |

---

## wingockerd (daemon flags)

`wingockerd` is the Windows daemon, normally run as a Windows Service. You can also launch it manually for debugging.

```
wingockerd [FLAGS]
```

| Flag | Default | Description |
|---|---|---|
| `--data-dir` | `C:\ProgramData\wingocker` | Root data directory for all wingocker state. |
| `--log-level` | `info` | Log verbosity: `debug`, `info`, `warn`, `error`. |
| `--tcp` | | Also expose the API on a TCP address, e.g. `:2375`. Disabled by default. |
| `--skip-wsl-setup` | `false` | Skip WSL2 distro setup and agent launch. Useful when testing the daemon in isolation. |

Logs are written to `<data-dir>\wingockerd.log`.

---

## wingocker-agent (agent flags)

`wingocker-agent` is the Linux binary that runs inside WSL2. It is managed by `wingockerd` automatically, but can be launched manually for debugging.

```
wingocker-agent [FLAGS]
```

| Flag | Default | Description |
|---|---|---|
| `--socket` | `/run/wingocker-agent.sock` | Unix socket path to listen on. |
| `--tcp` | `:2376` | TCP address to listen on. WSL2 auto-forwards this to Windows localhost. Set to empty string to disable. |
| `--data-dir` | `/var/lib/wingocker` | Agent data directory inside WSL2. Stores image layers, container bundles, runc state. |
| `--log-level` | `info` | Log verbosity: `debug`, `info`, `warn`, `error`. |
| `--runc` | auto-detect | Explicit path to the `runc` binary. |
