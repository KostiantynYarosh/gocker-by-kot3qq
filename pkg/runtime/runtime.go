package runtime

import (
	"context"
	"io"

	"github.com/wingocker/wingocker/pkg/types"
)

type CreateConfig struct {
	ContainerID string
	Name        string

	ImageRef string

	Cmd        []string
	Entrypoint []string
	Env        []string
	WorkingDir string
	User       string

	Tty       bool
	OpenStdin bool

	NetworkMode  string
	PortBindings []types.PortBinding
	Hostname     string

	Mounts []types.Mount

	Memory    int64
	CPUShares int64
	CPUQuota  int64
	CPUPeriod int64
}

type AttachConfig struct {
	ContainerID string
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	Tty         bool
}

type ExecResult struct {
	ExitCode int
}

type Stats struct {
	CPUPercent     float64
	MemoryUsage    uint64
	MemoryLimit    uint64
	NetworkRxBytes uint64
	NetworkTxBytes uint64
}

type BuildOptions struct {
	ContextTar io.Reader

	Dockerfile string

	Tags []string
}

type BuildResult struct {
	ImageID  string
	RepoTags []string
	Size     int64

	Log string
}

type Runtime interface {
	Name() string

	EnsureImage(ctx context.Context, ref, username, password string) error

	CreateContainer(ctx context.Context, cfg *CreateConfig) error

	StartContainer(ctx context.Context, id string, attach *AttachConfig) error

	WaitContainer(ctx context.Context, id string) (ExecResult, error)

	StopContainer(ctx context.Context, id string, timeoutSec int) error

	KillContainer(ctx context.Context, id string) error

	RemoveContainer(ctx context.Context, id string) error

	ExecInContainer(ctx context.Context, id string, cfg *CreateConfig, attach *AttachConfig) (ExecResult, error)

	ContainerStats(ctx context.Context, id string) (*Stats, error)

	ContainerLogs(ctx context.Context, id string) (io.ReadCloser, error)

	BuildImage(ctx context.Context, opts BuildOptions) (*BuildResult, error)

	CreateNetwork(ctx context.Context, id, name, subnet, gateway string) error

	RemoveNetwork(ctx context.Context, id string) error
}
