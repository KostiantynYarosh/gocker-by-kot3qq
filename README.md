# wingocker

A Docker-like container runtime for Windows, built on top of WSL2. Instead of shipping a full Linux VM like Docker Desktop, wingocker runs a minimal Alpine WSL2 distro internally and manages containers using `runc` and OverlayFS - all from a native Windows CLI.

## How it works

```
wingocker (CLI)
    │  Named Pipe \\.\pipe\wingocker
    ▼
wingockerd.exe (Windows daemon)
    │  HTTP over TCP :2376
    ▼
wingocker-agent (Linux binary inside WSL2)
    │
    ├── runc (OCI container runtime)
    ├── OverlayFS (image layers)
    └── iproute2 / iptables (networking)
```

The CLI talks to the Windows daemon over a named pipe. The daemon forwards operations to a Linux agent running inside a WSL2 distro. The agent does the actual Linux work - namespaces, cgroups, overlayfs mounts, bridge networking.

## Requirements

- Windows 10/11 with WSL2 enabled
- Administrator rights (for setup only)

## Installation

Run the installer once as Administrator:

```
wingocker setup
```

This will:
- Enable WSL2 Windows features
- Download and import a minimal Alpine Linux rootfs (~3 MB)
- Download and install `runc` inside the distro
- Register `wingockerd.exe` as a Windows Service (auto-starts at boot)
- Add the install directory to `PATH`

## Quick start

```powershell
# Pull an image
wingocker pull alpine

# Run a one-shot container
wingocker run alpine echo "hello from Linux"

# Run in the background
wingocker run -d --name web nginx:alpine

# List running containers
wingocker ps

# Tail logs
wingocker logs web

# Stop and remove
wingocker stop web
wingocker rm web
```

## Networking

Containers get a bridge network and can talk to each other by name:

```powershell
wingocker network create mynet

wingocker run -d --network mynet --name api alpine sleep 3600
wingocker run --rm --network mynet alpine ping -c3 api
```

## Build images

```powershell
wingocker build -t myapp:latest .
wingocker run --rm myapp:latest
```

Supported Dockerfile instructions: `FROM`, `RUN`, `COPY`, `ADD`, `WORKDIR`, `ENV`, `ARG`, `CMD`, `ENTRYPOINT`, `USER`, `LABEL`, `EXPOSE`, `VOLUME`.

## Commands

| Command | What it does |
|---|---|
| `run` | Create and start a container |
| `ps` | List containers |
| `start` | Start a stopped container |
| `stop` | Gracefully stop a container |
| `kill` | Send SIGKILL to a container |
| `rm` | Remove a container |
| `logs` | Fetch container stdout/stderr |
| `inspect` | Show container details as JSON |
| `pull` | Pull an image from a registry |
| `images` | List local images |
| `rmi` | Remove an image |
| `build` | Build an image from a Dockerfile |
| `network create` | Create a bridge network |
| `network ls` | List networks |
| `network rm` | Remove a network |
| `volume create` | Create a named volume |
| `volume ls` | List volumes |
| `volume rm` | Remove a volume |
| `version` | Show version info |
| `setup` | Install wingocker (run once as Admin) |
| `uninstall` | Remove wingocker |

Full flag reference: [docs/commands.md](docs/commands.md)

## Project structure

```
cmd/
  wingocker/          CLI binary (Windows)
  wingockerd/         Daemon binary (Windows)
  wingocker-agent/    Agent binary (Linux, runs inside WSL2)
  wingocker-installer/ Standalone installer
pkg/
  agent/              Agent HTTP server, container runner, image manager, networking
  api/                Daemon HTTP API server + handlers
  container/          High-level container lifecycle manager
  image/              Image store + pull logic
  network/            Network metadata store
  volume/             Volume manager
  runtime/            Runtime interface
  runtime/wsl2/       WSL2 runtime implementation
  wsl/                WSL2 distro management
  setup/              Installation logic
  types/              Shared types
  storage/            BoltDB wrapper
```

## Architecture notes

- The daemon stores metadata (containers, images, networks, volumes) in a BoltDB file at `C:\ProgramData\wingocker\wingocker.db`
- Image layers are stored as directories under `C:\ProgramData\wingocker\images\layers\`
- Container rootfs is assembled via OverlayFS inside WSL2 at `/var/lib/wingocker/containers/<id>/`
- Bridge networking uses Linux bridges + veth pairs + iptables MASQUERADE - all managed by `wingocker-agent`
- The agent auto-creates a default bridge (`br-wingocker0`) with subnet `172.20.0.0/16`
