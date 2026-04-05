// Package runtime defines the container Runtime interface and common types.
// The concrete implementation for the Windows daemon is pkg/runtime/wsl2 —
// it forwards all operations to the Linux agent running inside WSL2.
package runtime

import (
	"context"
	"io"

	"github.com/wingocker/wingocker/pkg/types"
)

// CreateConfig holds everything needed to create a container.
type CreateConfig struct {
	ContainerID string
	Name        string

	// Image reference used to look up the local image inside the agent.
	ImageRef string // e.g. "nginx:latest" or sha256 digest

	// Process.
	Cmd        []string
	Entrypoint []string
	Env        []string
	WorkingDir string
	User       string

	// Terminal.
	Tty       bool
	OpenStdin bool

	// Networking.
	NetworkMode  string // "bridge", "host", "none"
	PortBindings []types.PortBinding
	Hostname     string

	// Storage.
	Mounts []types.Mount

	// Resource limits — mapped to cgroups v2 inside the Linux agent.
	Memory    int64 // bytes, 0 = unlimited
	CPUShares int64
	CPUQuota  int64  // microseconds per period
	CPUPeriod int64
}

// AttachConfig describes how to attach stdio to a running container.
type AttachConfig struct {
	ContainerID string
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	Tty         bool
}

// ExecResult is returned when a container process exits.
type ExecResult struct {
	ExitCode int
}

// Stats holds a snapshot of a container's resource usage.
type Stats struct {
	CPUPercent     float64
	MemoryUsage    uint64
	MemoryLimit    uint64
	NetworkRxBytes uint64
	NetworkTxBytes uint64
}

// BuildOptions holds the parameters for a image build request.
type BuildOptions struct {
	// ContextTar is the build context as a tar stream.
	ContextTar io.Reader
	// Dockerfile path inside the context (default "Dockerfile").
	Dockerfile string
	// Tags to apply to the resulting image (e.g. ["myapp:latest"]).
	Tags []string
}

// BuildResult is returned after a successful build.
type BuildResult struct {
	ImageID  string
	RepoTags []string
	Size     int64
	// Log contains the full build output streamed from the agent.
	Log string
}

// Runtime is the interface every container backend must implement.
type Runtime interface {
	// Name returns a human-readable backend name.
	Name() string

	// EnsureImage pulls the image into the runtime's local store if it is not
	// already present. Callers (e.g. container manager) must call this before
	// CreateContainer so the runtime has the image layers ready.
	EnsureImage(ctx context.Context, ref, username, password string) error

	// CreateContainer prepares the container (overlayfs, OCI bundle, network).
	// Does NOT start the process.
	CreateContainer(ctx context.Context, cfg *CreateConfig) error

	// StartContainer starts the container's primary process.
	// If attach is non-nil, stdio is connected before the process starts.
	StartContainer(ctx context.Context, id string, attach *AttachConfig) error

	// WaitContainer blocks until the container's primary process exits.
	WaitContainer(ctx context.Context, id string) (ExecResult, error)

	// StopContainer sends a graceful stop signal, then kills after timeoutSec.
	StopContainer(ctx context.Context, id string, timeoutSec int) error

	// KillContainer immediately terminates the container.
	KillContainer(ctx context.Context, id string) error

	// RemoveContainer cleans up all resources for a stopped container.
	RemoveContainer(ctx context.Context, id string) error

	// ExecInContainer runs a new process inside an already-running container.
	ExecInContainer(ctx context.Context, id string, cfg *CreateConfig, attach *AttachConfig) (ExecResult, error)

	// ContainerStats returns real-time resource usage.
	ContainerStats(ctx context.Context, id string) (*Stats, error)

	// ContainerLogs returns a ReadCloser streaming the container's stdout+stderr.
	ContainerLogs(ctx context.Context, id string) (io.ReadCloser, error)

	// BuildImage builds an image from a context tar and Dockerfile.
	BuildImage(ctx context.Context, opts BuildOptions) (*BuildResult, error)

	// CreateNetwork creates a bridge network inside the Linux agent.
	CreateNetwork(ctx context.Context, id, name, subnet, gateway string) error

	// RemoveNetwork tears down a bridge network inside the Linux agent.
	RemoveNetwork(ctx context.Context, id string) error
}
