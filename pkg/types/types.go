package types

import "time"

type ContainerStatus string

const (
	StatusCreated    ContainerStatus = "created"
	StatusRunning    ContainerStatus = "running"
	StatusStopped    ContainerStatus = "stopped"
	StatusExited     ContainerStatus = "exited"
	StatusDead       ContainerStatus = "dead"
	StatusPaused     ContainerStatus = "paused"
	StatusRestarting ContainerStatus = "restarting"
)

type PortBinding struct {
	HostIP        string `json:"host_ip"`
	HostPort      string `json:"host_port"`
	ContainerPort string `json:"container_port"`
	Protocol      string `json:"protocol"`
}

type Mount struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	ReadOnly    bool   `json:"read_only"`
	Type        string `json:"type"`
}

type NetworkSettings struct {
	NetworkID  string `json:"network_id"`
	IPAddress  string `json:"ip_address"`
	Gateway    string `json:"gateway"`
	MacAddress string `json:"mac_address"`
	EndpointID string `json:"endpoint_id"`
}

type HostConfig struct {
	PortBindings  []PortBinding `json:"port_bindings"`
	Mounts        []Mount       `json:"mounts"`
	NetworkMode   string        `json:"network_mode"`
	Memory        int64         `json:"memory"`
	CPUShares     int64         `json:"cpu_shares"`
	RestartPolicy string        `json:"restart_policy"`
	Privileged    bool          `json:"privileged"`
}

type ContainerConfig struct {
	Image        string            `json:"image"`
	Cmd          []string          `json:"cmd"`
	Entrypoint   []string          `json:"entrypoint"`
	Env          []string          `json:"env"`
	WorkingDir   string            `json:"working_dir"`
	User         string            `json:"user"`
	Labels       map[string]string `json:"labels"`
	ExposedPorts []string          `json:"exposed_ports"`
	Tty          bool              `json:"tty"`
	OpenStdin    bool              `json:"open_stdin"`
	StopSignal   string            `json:"stop_signal"`
	StopTimeout  int               `json:"stop_timeout"`
}

type Container struct {
	ID              string          `json:"id"`
	ShortID         string          `json:"short_id"`
	Name            string          `json:"name"`
	ImageID         string          `json:"image_id"`
	ImageName       string          `json:"image_name"`
	Status          ContainerStatus `json:"status"`
	ExitCode        int             `json:"exit_code"`
	PID             int             `json:"pid"`
	Config          ContainerConfig `json:"config"`
	HostConfig      HostConfig      `json:"host_config"`
	NetworkSettings NetworkSettings `json:"network_settings"`
	LogPath         string          `json:"log_path"`
	CreatedAt       time.Time       `json:"created_at"`
	StartedAt       time.Time       `json:"started_at"`
	FinishedAt      time.Time       `json:"finished_at"`
}

type ImageLayer struct {
	Digest    string `json:"digest"`
	DiffID    string `json:"diff_id"`
	Size      int64  `json:"size"`
	LayerPath string `json:"layer_path"`
}

type ImageConfig struct {
	Cmd          []string            `json:"Cmd"`
	Entrypoint   []string            `json:"Entrypoint"`
	Env          []string            `json:"Env"`
	WorkingDir   string              `json:"WorkingDir"`
	User         string              `json:"User"`
	Labels       map[string]string   `json:"Labels"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts"`
}

type Image struct {
	ID           string            `json:"id"`
	ShortID      string            `json:"short_id"`
	RepoTags     []string          `json:"repo_tags"`
	RepoDigests  []string          `json:"repo_digests"`
	Layers       []ImageLayer      `json:"layers"`
	Config       ImageConfig       `json:"config"`
	OS           string            `json:"os"`
	Architecture string            `json:"architecture"`
	Size         int64             `json:"size"`
	CreatedAt    time.Time         `json:"created_at"`
	Labels       map[string]string `json:"labels"`
}

type Network struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Driver    string            `json:"driver"`
	Subnet    string            `json:"subnet"`
	Gateway   string            `json:"gateway"`
	Labels    map[string]string `json:"labels"`
	Internal  bool              `json:"internal"`
	CreatedAt time.Time         `json:"created_at"`
}

type Volume struct {
	Name       string            `json:"name"`
	Driver     string            `json:"driver"`
	MountPoint string            `json:"mountpoint"`
	Labels     map[string]string `json:"labels"`
	CreatedAt  time.Time         `json:"created_at"`
}

type LogEntry struct {
	Stream    string    `json:"stream"`
	Log       string    `json:"log"`
	Timestamp time.Time `json:"time"`
}

type ExecConfig struct {
	Cmd          []string `json:"cmd"`
	Tty          bool     `json:"tty"`
	AttachStdin  bool     `json:"attach_stdin"`
	AttachStdout bool     `json:"attach_stdout"`
	AttachStderr bool     `json:"attach_stderr"`
	User         string   `json:"user"`
	WorkingDir   string   `json:"working_dir"`
	Env          []string `json:"env"`
}
