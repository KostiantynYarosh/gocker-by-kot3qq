//go:build linux

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/sirupsen/logrus"
)

type ContainerRecord struct {
	ID         string
	BundleDir  string
	OverlayDir string
	Overlay    *OverlayMount
	logPath    string

	Status     string
	PID        int
	ExitCode   int
	StartedAt  time.Time
	FinishedAt time.Time

	waitCh chan struct{}

	NetworkID string
	IP        string
	NetnsPath string
	Hostname  string
}

type Runner struct {
	mu         sync.Mutex
	containers map[string]*ContainerRecord

	images   *ImageManager
	netMgr   *NetManager
	dataDir  string
	runcPath string
	log      *logrus.Logger
}

func (r *Runner) RuncPath() string { return r.runcPath }

func NewRunner(images *ImageManager, netMgr *NetManager, dataDir, runcPath string, log *logrus.Logger) *Runner {
	if runcPath == "" {
		if p, err := exec.LookPath("runc"); err == nil {
			runcPath = p
		}
	}
	return &Runner{
		containers: make(map[string]*ContainerRecord),
		images:     images,
		netMgr:     netMgr,
		dataDir:    dataDir,
		runcPath:   runcPath,
		log:        log,
	}
}

func (r *Runner) Create(ctx context.Context, req *CreateContainerRequest) error {
	img, err := r.images.Get(req.ImageRef)
	if err != nil {
		return fmt.Errorf("runner create: image %q: %w", req.ImageRef, err)
	}

	containerDir := filepath.Join(r.dataDir, "containers", req.ID)
	bundleDir := filepath.Join(containerDir, "bundle")
	overlayDir := filepath.Join(containerDir, "overlay")

	for _, d := range []string{bundleDir, overlayDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return fmt.Errorf("runner create: mkdir: %w", err)
		}
	}

	overlay, err := PrepareOverlay(overlayDir, req.ID, img.LayerDirs)
	if err != nil {
		return fmt.Errorf("runner create: overlay: %w", err)
	}

	cmd := req.Cmd
	entrypoint := req.Entrypoint
	if len(entrypoint) == 0 {
		entrypoint = img.Config.Entrypoint
	}
	if len(cmd) == 0 {
		cmd = img.Config.Cmd
	}
	fullCmd := append(entrypoint, cmd...)
	if len(fullCmd) == 0 {
		fullCmd = []string{"/bin/sh"}
	}

	workDir := req.WorkingDir
	if workDir == "" {
		workDir = img.Config.WorkingDir
	}
	if workDir == "" {
		workDir = "/"
	}

	env := mergeEnvs(img.Config.Env, req.Env)

	hostname := req.Hostname
	if hostname == "" {
		hostname = req.ID[:12]
	}

	var containerIP, netnsPath, networkID string
	if req.NetworkName != "" && req.NetworkName != "none" {
		netName := req.NetworkName
		if netName == "bridge" {
			netName = defaultNetName
		}
		net := r.netMgr.GetByName(netName)
		if net == nil {
			r.log.WithField("network", req.NetworkName).Warn("runner: unknown network, skipping")
		} else {
			networkID = net.ID
			var err error
			containerIP, netnsPath, err = r.netMgr.SetupContainerNetwork(req.ID, net.ID, hostname)
			if err != nil {
				return fmt.Errorf("runner create: network: %w", err)
			}
		}
	}

	etcDir := filepath.Join(containerDir, "etc")
	if err := os.MkdirAll(etcDir, 0755); err != nil {
		return fmt.Errorf("runner create: mkdir etc: %w", err)
	}
	writeEtcFiles(etcDir, hostname, containerIP, r.netMgr, networkID, req.ID)
	allMounts := append(req.Mounts, buildEtcMounts(etcDir, containerIP)...)

	spec := buildSpec(req.ID, overlay.MergedDir, fullCmd, env, workDir, req.User, req.Tty, allMounts, req.MemoryBytes, req.CPUShares, hostname, netnsPath)

	specJSON, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "config.json"), specJSON, 0644); err != nil {
		return err
	}

	record := &ContainerRecord{
		ID:         req.ID,
		BundleDir:  bundleDir,
		OverlayDir: overlayDir,
		Overlay:    overlay,
		Status:     "created",
		waitCh:     make(chan struct{}),
		NetworkID:  networkID,
		IP:         containerIP,
		NetnsPath:  netnsPath,
		Hostname:   hostname,
	}

	r.mu.Lock()
	r.containers[req.ID] = record
	r.mu.Unlock()

	return nil
}

func (r *Runner) Start(ctx context.Context, id string) error {
	r.mu.Lock()
	rec, ok := r.containers[id]
	r.mu.Unlock()
	if !ok {
		return fmt.Errorf("runner: container %s not found", id)
	}

	logPath := filepath.Join(r.dataDir, "containers", id, "stdout.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		return fmt.Errorf("runner: mkdir log: %w", err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("runner: open log: %w", err)
	}

	r.mu.Lock()
	rec.waitCh = make(chan struct{})
	r.mu.Unlock()

	exec.Command(r.runcPath,
		"--root", filepath.Join(r.dataDir, "runc-state"),
		"delete", "--force", id,
	).Run()

	cmd := exec.Command(r.runcPath,
		"--root", filepath.Join(r.dataDir, "runc-state"),
		"run",
		"--bundle", rec.BundleDir,
		id,
	)
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	if err := cmd.Start(); err != nil {
		logFile.Close()
		rec.Status = "dead"
		return fmt.Errorf("runner: runc start %s: %w", id, err)
	}

	rec.PID = cmd.Process.Pid
	rec.Status = "running"
	rec.StartedAt = time.Now()
	rec.logPath = logPath

	go func() {
		defer logFile.Close()
		cmd.Wait()
		r.mu.Lock()
		rec.ExitCode = cmd.ProcessState.ExitCode()
		rec.Status = "exited"
		rec.FinishedAt = time.Now()
		close(rec.waitCh)
		r.mu.Unlock()
	}()

	return nil
}

func (r *Runner) Logs(id string) (interface {
	Read([]byte) (int, error)
	Close() error
}, error) {
	r.mu.Lock()
	rec, ok := r.containers[id]
	r.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("runner: container %s not found", id)
	}
	if rec.logPath == "" {
		return nil, fmt.Errorf("runner: no log for container %s", id)
	}
	return os.Open(rec.logPath)
}

func (r *Runner) Wait(ctx context.Context, id string) (int, error) {
	r.mu.Lock()
	rec, ok := r.containers[id]
	r.mu.Unlock()
	if !ok {
		return -1, fmt.Errorf("runner: container %s not found", id)
	}
	select {
	case <-ctx.Done():
		return -1, ctx.Err()
	case <-rec.waitCh:
		return rec.ExitCode, nil
	}
}

func (r *Runner) Stop(ctx context.Context, id string, timeoutSec int) error {
	if err := r.runcKill(id, "SIGTERM"); err != nil {
		return err
	}

	r.mu.Lock()
	rec, ok := r.containers[id]
	r.mu.Unlock()
	if !ok {
		return nil
	}

	select {
	case <-rec.waitCh:
		return nil
	case <-time.After(time.Duration(timeoutSec) * time.Second):
		return r.Kill(ctx, id)
	}
}

func (r *Runner) Kill(_ context.Context, id string) error {
	return r.runcKill(id, "SIGKILL")
}

func (r *Runner) Remove(_ context.Context, id string) error {

	exec.Command(r.runcPath,
		"--root", filepath.Join(r.dataDir, "runc-state"),
		"delete", "--force", id,
	).Run()

	r.mu.Lock()
	rec, ok := r.containers[id]
	if ok {
		delete(r.containers, id)
	}
	r.mu.Unlock()

	if ok {

		if rec.NetworkID != "" {
			r.netMgr.TeardownContainerNetwork(id, rec.NetworkID)
		}
		if rec.Overlay != nil {
			containerDir := filepath.Join(r.dataDir, "containers", id)
			rec.Overlay.Remove(rec.OverlayDir)
			os.RemoveAll(containerDir)
		}
	}
	return nil
}

func (r *Runner) Exec(ctx context.Context, id string, req *ExecRequest) (int, error) {
	processSpec := specs.Process{
		Args: req.Cmd,
		Env:  req.Env,
		Cwd:  req.WorkingDir,
	}
	if processSpec.Cwd == "" {
		processSpec.Cwd = "/"
	}

	procJSON, err := json.Marshal(processSpec)
	if err != nil {
		return -1, err
	}

	procFile := filepath.Join(r.dataDir, "containers", id, "exec-proc.json")
	if err := os.WriteFile(procFile, procJSON, 0600); err != nil {
		return -1, err
	}
	defer os.Remove(procFile)

	cmd := exec.CommandContext(ctx, r.runcPath,
		"--root", filepath.Join(r.dataDir, "runc-state"),
		"exec",
		"--process", procFile,
		id,
	)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode(), nil
		}
		return -1, err
	}
	return 0, nil
}

func (r *Runner) State(id string) (*ContainerRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.containers[id]
	if !ok {
		return nil, fmt.Errorf("runner: container %s not found", id)
	}
	return rec, nil
}

func (r *Runner) runcKill(id, signal string) error {
	cmd := exec.Command(r.runcPath,
		"--root", filepath.Join(r.dataDir, "runc-state"),
		"kill", id, signal,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		lower := strings.ToLower(string(out))
		if strings.Contains(lower, "does not exist") ||
			strings.Contains(lower, "container not found") {
			return nil
		}
		return fmt.Errorf("runner: runc kill %s %s: %w\n%s", id, signal, err, out)
	}
	return nil
}

func (r *Runner) runcPID(id string) int {
	out, err := exec.Command(r.runcPath,
		"--root", filepath.Join(r.dataDir, "runc-state"),
		"state", id,
	).Output()
	if err != nil {
		return 0
	}
	var state struct {
		Pid int `json:"pid"`
	}
	json.Unmarshal(out, &state)
	return state.Pid
}

func (r *Runner) waitForExit(rec *ContainerRecord) {
	defer close(rec.waitCh)

	for {
		out, err := exec.Command(r.runcPath,
			"--root", filepath.Join(r.dataDir, "runc-state"),
			"state", rec.ID,
		).Output()
		if err != nil {

			break
		}
		var state struct {
			Status string `json:"status"`
			Pid    int    `json:"pid"`
		}
		if json.Unmarshal(out, &state) == nil {
			if state.Status == "stopped" {
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
	}

	out, err := exec.Command(r.runcPath,
		"--root", filepath.Join(r.dataDir, "runc-state"),
		"delete", rec.ID,
	).CombinedOutput()
	_ = out
	_ = err

	rec.Status = "exited"
	rec.FinishedAt = time.Now()
}

func writeEtcFiles(etcDir, hostname, ip string, nm *NetManager, networkID, containerID string) {
	os.WriteFile(etcDir+"/resolv.conf", []byte("nameserver 8.8.8.8\nnameserver 8.8.4.4\n"), 0644)
	os.WriteFile(etcDir+"/hostname", []byte(hostname+"\n"), 0644)

	var b strings.Builder
	b.WriteString("127.0.0.1\tlocalhost\n")
	if ip != "" {
		b.WriteString(ip + "\t" + hostname + "\n")
		for _, peer := range nm.GetPeers(networkID, containerID) {
			b.WriteString(peer.IP + "\t" + peer.Hostname + "\n")
		}
	}
	os.WriteFile(etcDir+"/hosts", []byte(b.String()), 0644)
}

func buildEtcMounts(etcDir, ip string) []Mount {
	if ip == "" {
		return nil
	}
	return []Mount{
		{Source: etcDir + "/resolv.conf", Destination: "/etc/resolv.conf"},
		{Source: etcDir + "/hostname", Destination: "/etc/hostname"},
		{Source: etcDir + "/hosts", Destination: "/etc/hosts"},
	}
}

func buildSpec(id, rootfsPath string, cmd, env []string, workDir, user string, tty bool, mounts []Mount, memBytes, cpuShares int64, hostname, netnsPath string) *specs.Spec {
	spec := &specs.Spec{
		Version: specs.Version,
		Process: &specs.Process{
			Terminal: tty,
			User:     specs.User{},
			Args:     cmd,
			Env:      env,
			Cwd:      workDir,
			Capabilities: &specs.LinuxCapabilities{
				Bounding:  defaultCaps(),
				Effective: defaultCaps(),
				Permitted: defaultCaps(),
			},
			Rlimits: []specs.POSIXRlimit{
				{Type: "RLIMIT_NOFILE", Hard: 1024, Soft: 1024},
			},
		},
		Root: &specs.Root{
			Path:     rootfsPath,
			Readonly: false,
		},
		Hostname: hostname,
		Mounts:   defaultMounts(mounts),
		Linux: &specs.Linux{
			Namespaces: []specs.LinuxNamespace{
				{Type: specs.PIDNamespace},
				networkNamespace(netnsPath),
				{Type: specs.IPCNamespace},
				{Type: specs.UTSNamespace},
				{Type: specs.MountNamespace},
			},
			MaskedPaths: []string{
				"/proc/kcore", "/proc/latency_stats",
				"/proc/timer_list", "/proc/timer_stats",
				"/proc/sched_debug", "/sys/firmware",
			},
			ReadonlyPaths: []string{
				"/proc/asound", "/proc/bus", "/proc/fs",
				"/proc/irq", "/proc/sys", "/proc/sysrq-trigger",
			},
		},
	}

	if memBytes > 0 || cpuShares > 0 {
		spec.Linux.Resources = &specs.LinuxResources{}
		if memBytes > 0 {
			spec.Linux.Resources.Memory = &specs.LinuxMemory{
				Limit: &memBytes,
			}
		}
		if cpuShares > 0 {
			spec.Linux.Resources.CPU = &specs.LinuxCPU{
				Shares: uptr(uint64(cpuShares)),
			}
		}
	}

	if user != "" {

		parts := splitUser(user)
		if uid, err := strconv.ParseUint(parts[0], 10, 32); err == nil {
			spec.Process.User.UID = uint32(uid)
		}
		if len(parts) > 1 {
			if gid, err := strconv.ParseUint(parts[1], 10, 32); err == nil {
				spec.Process.User.GID = uint32(gid)
			}
		}
	}

	return spec
}

func networkNamespace(path string) specs.LinuxNamespace {
	ns := specs.LinuxNamespace{Type: specs.NetworkNamespace}
	if path != "" {
		ns.Path = path
	}
	return ns
}

func defaultMounts(extra []Mount) []specs.Mount {
	m := []specs.Mount{
		{Destination: "/proc", Type: "proc", Source: "proc"},
		{Destination: "/dev", Type: "tmpfs", Source: "tmpfs",
			Options: []string{"nosuid", "strictatime", "mode=755", "size=65536k"}},
		{Destination: "/dev/pts", Type: "devpts", Source: "devpts",
			Options: []string{"nosuid", "noexec", "newinstance", "ptmxmode=0666", "mode=0620"}},
		{Destination: "/dev/shm", Type: "tmpfs", Source: "shm",
			Options: []string{"nosuid", "noexec", "nodev", "mode=1777", "size=65536k"}},
		{Destination: "/dev/mqueue", Type: "mqueue", Source: "mqueue",
			Options: []string{"nosuid", "noexec", "nodev"}},
		{Destination: "/sys", Type: "sysfs", Source: "sysfs",
			Options: []string{"nosuid", "noexec", "nodev", "ro"}},
		{Destination: "/run", Type: "tmpfs", Source: "tmpfs",
			Options: []string{"nosuid", "nodev", "mode=755"}},
	}
	for _, em := range extra {
		opts := []string{"bind"}
		if em.ReadOnly {
			opts = append(opts, "ro")
		}
		m = append(m, specs.Mount{
			Destination: em.Destination,
			Source:      em.Source,
			Type:        "bind",
			Options:     opts,
		})
	}
	return m
}

func defaultCaps() []string {
	return []string{
		"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FSETID", "CAP_FOWNER",
		"CAP_MKNOD", "CAP_NET_RAW", "CAP_SETGID", "CAP_SETUID",
		"CAP_SETFCAP", "CAP_SETPCAP", "CAP_NET_BIND_SERVICE",
		"CAP_SYS_CHROOT", "CAP_KILL", "CAP_AUDIT_WRITE",
	}
}

func mergeEnvs(base, override []string) []string {
	m := make(map[string]string, len(base)+len(override))
	for _, e := range base {
		if i := indexOf(e, '='); i >= 0 {
			m[e[:i]] = e[i+1:]
		}
	}
	for _, e := range override {
		if i := indexOf(e, '='); i >= 0 {
			m[e[:i]] = e[i+1:]
		}
	}
	result := make([]string, 0, len(m))
	for k, v := range m {
		result = append(result, k+"="+v)
	}
	return result
}

func indexOf(s string, c byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return i
		}
	}
	return -1
}

func splitUser(user string) []string {
	for i := 0; i < len(user); i++ {
		if user[i] == ':' {
			return []string{user[:i], user[i+1:]}
		}
	}
	return []string{user}
}

func uptr(v uint64) *uint64 { return &v }
