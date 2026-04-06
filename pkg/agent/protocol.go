package agent

type AgentInfo struct {
	Version   string `json:"version"`
	Kernel    string `json:"kernel"`
	RuncPath  string `json:"runc_path"`
	OverlayFS bool   `json:"overlayfs"`
	DataDir   string `json:"data_dir"`
}

type PullRequest struct {
	Ref      string `json:"ref"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type ImageSummary struct {
	ID       string   `json:"id"`
	ShortID  string   `json:"short_id"`
	RepoTags []string `json:"repo_tags"`
	Size     int64    `json:"size"`
	OS       string   `json:"os"`
	Arch     string   `json:"architecture"`
}

type CreateContainerRequest struct {
	ID         string            `json:"id"`
	ImageRef   string            `json:"image_ref"`
	Cmd        []string          `json:"cmd"`
	Entrypoint []string          `json:"entrypoint"`
	Env        []string          `json:"env"`
	WorkingDir string            `json:"working_dir"`
	User       string            `json:"user"`
	Labels     map[string]string `json:"labels"`
	Tty        bool              `json:"tty"`
	OpenStdin  bool              `json:"open_stdin"`

	NetworkName  string        `json:"network_name"`
	PortBindings []PortBinding `json:"port_bindings"`
	Hostname     string        `json:"hostname"`

	Mounts []Mount `json:"mounts"`

	MemoryBytes int64 `json:"memory_bytes"`
	CPUShares   int64 `json:"cpu_shares"`
	CPUQuota    int64 `json:"cpu_quota"`
	CPUPeriod   int64 `json:"cpu_period"`
}

type PortBinding struct {
	HostIP        string `json:"host_ip"`
	HostPort      int    `json:"host_port"`
	ContainerPort int    `json:"container_port"`
	Protocol      string `json:"protocol"`
}

type Mount struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	ReadOnly    bool   `json:"read_only"`
}

type CreateContainerResponse struct {
	ID string `json:"id"`
}

type StartContainerRequest struct {
}

type ContainerState struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	PID        int    `json:"pid"`
	ExitCode   int    `json:"exit_code"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

type StopContainerRequest struct {
	TimeoutSec int `json:"timeout_sec"`
}

type ExecRequest struct {
	Cmd        []string `json:"cmd"`
	Env        []string `json:"env"`
	WorkingDir string   `json:"working_dir"`
	Tty        bool     `json:"tty"`
}

type StatsResponse struct {
	CPUPercent     float64 `json:"cpu_percent"`
	MemoryUsage    uint64  `json:"memory_usage"`
	MemoryLimit    uint64  `json:"memory_limit"`
	NetworkRxBytes uint64  `json:"network_rx_bytes"`
	NetworkTxBytes uint64  `json:"network_tx_bytes"`
}

type ErrorResponse struct {
	Message string `json:"message"`
}

type CreateNetworkRequest struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Subnet  string `json:"subnet"`
	Gateway string `json:"gateway"`
}

type BuildSummary struct {
	ImageID  string   `json:"image_id"`
	RepoTags []string `json:"repo_tags"`
	Size     int64    `json:"size"`
}
