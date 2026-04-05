// Package agent defines the HTTP protocol between the Windows daemon (wingockerd)
// and the Linux agent (wingocker-agent) running inside WSL2.
//
// Architecture:
//
//   Windows side                       WSL2 (Linux kernel)
//   ─────────────                      ───────────────────
//   wingockerd                         wingocker-agent
//   (Windows service)  ──HTTP──►       (runs as root)
//   pkg/runtime/wsl2                   cmd/wingocker-agent
//                                       ├── overlayfs mounts
//                                       ├── runc (OCI runtime)
//                                       ├── image pull & layers
//                                       └── bridge networking
//
// The agent listens on a Unix socket inside WSL2:
//   /run/wingocker-agent.sock
// which is accessible from Windows at:
//   \\wsl$\<distro>\run\wingocker-agent.sock  (via winio or direct WSL path)
//
// All request/response types in this file are used on BOTH sides.
package agent

// AgentInfo is returned by GET /agent/info.
type AgentInfo struct {
	Version    string `json:"version"`
	Kernel     string `json:"kernel"`
	RuncPath   string `json:"runc_path"`
	OverlayFS  bool   `json:"overlayfs"`
	DataDir    string `json:"data_dir"`
}

// ─── Image ────────────────────────────────────────────────────────────────────

// PullRequest is sent to POST /images/pull.
type PullRequest struct {
	Ref      string `json:"ref"`       // e.g. "nginx:latest"
	Username string `json:"username"`
	Password string `json:"password"`
}

// ImageSummary is returned by GET /images.
type ImageSummary struct {
	ID       string   `json:"id"`
	ShortID  string   `json:"short_id"`
	RepoTags []string `json:"repo_tags"`
	Size     int64    `json:"size"`
	OS       string   `json:"os"`
	Arch     string   `json:"architecture"`
}

// ─── Container ────────────────────────────────────────────────────────────────

// CreateContainerRequest is sent to POST /containers/create.
type CreateContainerRequest struct {
	ID         string            `json:"id"`
	ImageRef   string            `json:"image_ref"`   // tag or digest used to look up local image
	Cmd        []string          `json:"cmd"`
	Entrypoint []string          `json:"entrypoint"`
	Env        []string          `json:"env"`
	WorkingDir string            `json:"working_dir"`
	User       string            `json:"user"`
	Labels     map[string]string `json:"labels"`
	Tty        bool              `json:"tty"`
	OpenStdin  bool              `json:"open_stdin"`

	// Networking
	NetworkName string        `json:"network_name"` // "bridge", "host", "none"
	PortBindings []PortBinding `json:"port_bindings"`
	Hostname     string        `json:"hostname"`

	// Storage
	Mounts []Mount `json:"mounts"`

	// Resource limits (applied via cgroups v2)
	MemoryBytes int64   `json:"memory_bytes"` // 0 = unlimited
	CPUShares   int64   `json:"cpu_shares"`
	CPUQuota    int64   `json:"cpu_quota"`   // microseconds per period
	CPUPeriod   int64   `json:"cpu_period"`  // microseconds
}

// PortBinding maps a container port to a host port.
type PortBinding struct {
	HostIP        string `json:"host_ip"`
	HostPort      int    `json:"host_port"`
	ContainerPort int    `json:"container_port"`
	Protocol      string `json:"protocol"` // "tcp" or "udp"
}

// Mount describes a bind mount or named volume.
type Mount struct {
	Source      string `json:"source"`      // absolute Linux path on the agent host
	Destination string `json:"destination"` // path inside container
	ReadOnly    bool   `json:"read_only"`
}

// CreateContainerResponse is returned by POST /containers/create.
type CreateContainerResponse struct {
	ID string `json:"id"`
}

// StartContainerRequest is sent to POST /containers/{id}/start.
type StartContainerRequest struct {
	// Empty for now; attach happens over a separate WebSocket endpoint.
}

// ContainerState is returned by GET /containers/{id}.
type ContainerState struct {
	ID         string `json:"id"`
	Status     string `json:"status"`   // "created","running","exited","dead"
	PID        int    `json:"pid"`
	ExitCode   int    `json:"exit_code"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

// StopContainerRequest is sent to POST /containers/{id}/stop.
type StopContainerRequest struct {
	TimeoutSec int `json:"timeout_sec"`
}

// ExecRequest is sent to POST /containers/{id}/exec.
type ExecRequest struct {
	Cmd        []string `json:"cmd"`
	Env        []string `json:"env"`
	WorkingDir string   `json:"working_dir"`
	Tty        bool     `json:"tty"`
}

// StatsResponse is returned by GET /containers/{id}/stats.
type StatsResponse struct {
	CPUPercent    float64 `json:"cpu_percent"`
	MemoryUsage   uint64  `json:"memory_usage"`
	MemoryLimit   uint64  `json:"memory_limit"`
	NetworkRxBytes uint64 `json:"network_rx_bytes"`
	NetworkTxBytes uint64 `json:"network_tx_bytes"`
}

// ErrorResponse is returned on any 4xx/5xx.
type ErrorResponse struct {
	Message string `json:"message"`
}

// ─── Network ─────────────────────────────────────────────────────────────────

// CreateNetworkRequest is sent to POST /networks/create.
type CreateNetworkRequest struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Subnet  string `json:"subnet"`
	Gateway string `json:"gateway"`
}

// ─── Build ────────────────────────────────────────────────────────────────────

// BuildSummary is written as the final JSON line of a build stream so the
// Windows daemon can persist the new image to its own store.
type BuildSummary struct {
	ImageID  string   `json:"image_id"`
	RepoTags []string `json:"repo_tags"`
	Size     int64    `json:"size"`
}
