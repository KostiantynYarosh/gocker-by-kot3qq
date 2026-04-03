// Package types defines all shared data structures used across wingocker components.
package types

import "time"

// ContainerStatus represents the lifecycle state of a container.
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

// PortBinding maps a container port to a host port.
type PortBinding struct {
	HostIP        string `json:"host_ip"`
	HostPort      string `json:"host_port"`
	ContainerPort string `json:"container_port"`
	Protocol      string `json:"protocol"` // "tcp" or "udp"
}

// Mount describes a volume or bind mount inside a container.
type Mount struct {
	Source      string `json:"source"`       // host path or volume name
	Destination string `json:"destination"`  // path inside container
	ReadOnly    bool   `json:"read_only"`
	Type        string `json:"type"` // "bind" or "volume"
}

// NetworkSettings holds the container's network configuration.
type NetworkSettings struct {
	NetworkID   string `json:"network_id"`
	IPAddress   string `json:"ip_address"`
	Gateway     string `json:"gateway"`
	MacAddress  string `json:"mac_address"`
	EndpointID  string `json:"endpoint_id"` // HNS endpoint ID
}

// HostConfig holds host-level configuration for a container.
type HostConfig struct {
	PortBindings  []PortBinding `json:"port_bindings"`
	Mounts        []Mount       `json:"mounts"`
	NetworkMode   string        `json:"network_mode"` // "bridge", "host", "none"
	Memory        int64         `json:"memory"`       // bytes, 0 = unlimited
	CPUShares     int64         `json:"cpu_shares"`
	RestartPolicy string        `json:"restart_policy"` // "no", "always", "on-failure"
	Privileged    bool          `json:"privileged"`
}

// ContainerConfig holds image-level configuration for a container.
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
	StopTimeout  int               `json:"stop_timeout"` // seconds
}

// Container is the core data structure representing a container instance.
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
	LogPath    string    `json:"log_path"`
	CreatedAt  time.Time `json:"created_at"`
	StartedAt       time.Time       `json:"started_at"`
	FinishedAt      time.Time       `json:"finished_at"`
}

// ImageLayer represents a single layer of an image stored on disk.
type ImageLayer struct {
	Digest    string `json:"digest"`    // sha256:...
	DiffID    string `json:"diff_id"`   // uncompressed digest
	Size      int64  `json:"size"`
	LayerPath string `json:"layer_path"` // absolute path to extracted layer
}

// ImageConfig holds the image's runtime configuration (from OCI config.json).
type ImageConfig struct {
	Cmd        []string          `json:"Cmd"`
	Entrypoint []string          `json:"Entrypoint"`
	Env        []string          `json:"Env"`
	WorkingDir string            `json:"WorkingDir"`
	User       string            `json:"User"`
	Labels     map[string]string `json:"Labels"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts"`
}

// Image represents a pulled/built container image stored locally.
type Image struct {
	ID          string            `json:"id"`          // sha256 of config
	ShortID     string            `json:"short_id"`
	RepoTags    []string          `json:"repo_tags"`   // e.g. ["nginx:latest"]
	RepoDigests []string          `json:"repo_digests"`
	Layers      []ImageLayer      `json:"layers"`
	Config      ImageConfig       `json:"config"`
	OS          string            `json:"os"`
	Architecture string           `json:"architecture"`
	Size        int64             `json:"size"`
	CreatedAt   time.Time         `json:"created_at"`
	Labels      map[string]string `json:"labels"`
}

// Network represents a virtual network for containers.
type Network struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Driver    string            `json:"driver"`  // "bridge", "host", "none"
	Subnet    string            `json:"subnet"`  // CIDR e.g. "172.20.0.0/16"
	Gateway   string            `json:"gateway"` // e.g. "172.20.0.1"
	Labels    map[string]string `json:"labels"`
	Internal  bool              `json:"internal"`
	CreatedAt time.Time         `json:"created_at"`
}

// Volume represents a named volume.
type Volume struct {
	Name       string            `json:"name"`
	Driver     string            `json:"driver"`
	MountPoint string            `json:"mountpoint"` // host path
	Labels     map[string]string `json:"labels"`
	CreatedAt  time.Time         `json:"created_at"`
}

// LogEntry is a single line of container log output.
type LogEntry struct {
	Stream    string    `json:"stream"` // "stdout" or "stderr"
	Log       string    `json:"log"`
	Timestamp time.Time `json:"time"`
}

// ExecConfig holds the configuration for a docker exec command.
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
