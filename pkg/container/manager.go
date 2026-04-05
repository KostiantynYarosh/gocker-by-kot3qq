// Package container provides the high-level container lifecycle manager.
// It sits above the runtime layer and orchestrates image setup, networking,
// volumes, logging, and state persistence.
package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/wingocker/wingocker/internal/idgen"
	"github.com/wingocker/wingocker/pkg/image"
	"github.com/wingocker/wingocker/pkg/runtime"
	"github.com/wingocker/wingocker/pkg/storage"
	"github.com/wingocker/wingocker/pkg/types"
)

// ErrNotFound is returned when a container does not exist in the store.
var ErrNotFound = errors.New("container: not found")

// Manager is the high-level container orchestrator.
type Manager struct {
	mu         sync.RWMutex
	containers map[string]*types.Container // in-memory index

	runtime    runtime.Runtime
	imageStore *image.Store
	db         *storage.Store
	dataDir    string // root data directory, e.g. C:\ProgramData\wingocker
	log        *logrus.Logger
}

// NewManager creates a Manager and loads existing container state from the database.
func NewManager(
	rt runtime.Runtime,
	imgStore *image.Store,
	db *storage.Store,
	dataDir string,
	log *logrus.Logger,
) (*Manager, error) {
	m := &Manager{
		containers: make(map[string]*types.Container),
		runtime:    rt,
		imageStore: imgStore,
		db:         db,
		dataDir:    dataDir,
		log:        log,
	}
	if err := m.loadFromDB(); err != nil {
		return nil, err
	}
	return m, nil
}

// CreateOptions is passed to Create.
type CreateOptions struct {
	Name       string
	Config     types.ContainerConfig
	HostConfig types.HostConfig
	NetworkID  string
	EndpointID string // populated by the network layer before calling Create
}

// Create allocates a new container record, prepares its writable layer, and
// saves it to the database. It does NOT start the container.
func (m *Manager) Create(ctx context.Context, opts CreateOptions) (*types.Container, error) {
	// Resolve image.
	img, err := m.imageStore.Get(opts.Config.Image)
	if err != nil {
		return nil, fmt.Errorf("container create: image %q: %w", opts.Config.Image, err)
	}

	id := idgen.NewID()
	name := opts.Name
	if name == "" {
		name = idgen.NewName()
	}
	// Ensure name starts with "/".
	if len(name) > 0 && name[0] != '/' {
		name = "/" + name
	}

	// Merge image config with runtime overrides.
	cmd := opts.Config.Cmd
	if len(cmd) == 0 {
		cmd = img.Config.Cmd
	}
	entrypoint := opts.Config.Entrypoint
	if len(entrypoint) == 0 {
		entrypoint = img.Config.Entrypoint
	}
	env := mergeEnv(img.Config.Env, opts.Config.Env)
	workDir := opts.Config.WorkingDir
	if workDir == "" {
		workDir = img.Config.WorkingDir
	}

	// Set up log file path.
	logPath := filepath.Join(m.dataDir, "containers", id, "log.json")
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		return nil, fmt.Errorf("container create: mkdir log dir: %w", err)
	}

	c := &types.Container{
		ID:        id,
		ShortID:   idgen.ShortID(id),
		Name:      name,
		ImageID:   img.ID,
		ImageName: opts.Config.Image,
		Status:    types.StatusCreated,
		Config: types.ContainerConfig{
			Image:       opts.Config.Image,
			Cmd:         cmd,
			Entrypoint:  entrypoint,
			Env:         env,
			WorkingDir:  workDir,
			User:        opts.Config.User,
			Labels:      opts.Config.Labels,
			Tty:         opts.Config.Tty,
			OpenStdin:   opts.Config.OpenStdin,
			StopTimeout: 10,
		},
		HostConfig: opts.HostConfig,
		LogPath:    logPath,
		CreatedAt:  time.Now(),
	}

	if opts.EndpointID != "" {
		c.NetworkSettings.EndpointID = opts.EndpointID
		c.NetworkSettings.NetworkID = opts.NetworkID
	}

	// Ensure the image exists in the runtime's store (agent Linux side).
	// This is a no-op if already present; it pulls if not.
	if err := m.runtime.EnsureImage(ctx, c.ImageName, "", ""); err != nil {
		return nil, fmt.Errorf("container create: ensure image: %w", err)
	}

	// Instruct the runtime (WSL2 agent) to prepare the container.
	rtCfg := m.buildRuntimeConfig(c)
	if err := m.runtime.CreateContainer(ctx, rtCfg); err != nil {
		return nil, fmt.Errorf("container create: runtime: %w", err)
	}

	if err := m.save(c); err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.containers[id] = c
	m.mu.Unlock()

	m.log.WithFields(logrus.Fields{"id": c.ShortID, "name": c.Name}).Info("container created")
	return c, nil
}

// Start starts a previously created container.
func (m *Manager) Start(ctx context.Context, idOrName string, attach *runtime.AttachConfig) error {
	c, err := m.Get(idOrName)
	if err != nil {
		return err
	}
	if c.Status == types.StatusRunning {
		return nil
	}
	if c.Status != types.StatusCreated && c.Status != types.StatusStopped && c.Status != types.StatusExited {
		return fmt.Errorf("container start: cannot start container in state %s", c.Status)
	}

	c.Status = types.StatusRunning
	c.StartedAt = time.Now()
	if err := m.save(c); err != nil {
		return err
	}

	if err := m.runtime.StartContainer(ctx, c.ID, attach); err != nil {
		c.Status = types.StatusDead
		m.save(c)
		return fmt.Errorf("container start: %w", err)
	}

	// Watch for exit in background.
	go m.waitForExit(c.ID)

	return nil
}

// Stop sends a stop signal to the container, waiting up to timeoutSec seconds.
func (m *Manager) Stop(ctx context.Context, idOrName string, timeoutSec int) error {
	c, err := m.Get(idOrName)
	if err != nil {
		return err
	}
	if c.Status != types.StatusRunning {
		return nil
	}
	return m.runtime.StopContainer(ctx, c.ID, timeoutSec)
}

// Kill immediately terminates the container.
func (m *Manager) Kill(ctx context.Context, idOrName string) error {
	c, err := m.Get(idOrName)
	if err != nil {
		return err
	}
	if err := m.runtime.KillContainer(ctx, c.ID); err != nil {
		return err
	}
	c.Status = types.StatusExited
	c.FinishedAt = time.Now()
	m.save(c)
	return nil
}

// Remove deletes a stopped container and its data.
func (m *Manager) Remove(ctx context.Context, idOrName string, force bool) error {
	c, err := m.Get(idOrName)
	if err != nil {
		return err
	}
	if c.Status == types.StatusRunning {
		if !force {
			return fmt.Errorf("container remove: container %s is running; use force=true", c.ShortID)
		}
		if err := m.runtime.KillContainer(ctx, c.ID); err != nil {
			return err
		}
	}

	if err := m.runtime.RemoveContainer(ctx, c.ID); err != nil {
		return err
	}

	// Remove log directory.
	os.RemoveAll(filepath.Dir(c.LogPath))

	if err := m.db.Delete(storage.BucketContainers, c.ID); err != nil {
		return err
	}

	m.mu.Lock()
	delete(m.containers, c.ID)
	m.mu.Unlock()

	return nil
}

// Get returns a container by full ID, short ID prefix, or name.
func (m *Manager) Get(idOrName string) (*types.Container, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, c := range m.containers {
		if c.ID == idOrName || c.ShortID == idOrName || c.Name == idOrName || c.Name == "/"+idOrName {
			return c, nil
		}
		// Short prefix match.
		if len(idOrName) >= 3 && len(c.ID) >= len(idOrName) && c.ID[:len(idOrName)] == idOrName {
			return c, nil
		}
	}
	return nil, ErrNotFound
}

// List returns all containers. If all=false, only running containers are returned.
func (m *Manager) List(all bool) []*types.Container {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make([]*types.Container, 0, len(m.containers))
	for _, c := range m.containers {
		if all || c.Status == types.StatusRunning {
			result = append(result, c)
		}
	}
	return result
}

// Wait blocks until the container exits and returns its exit code.
func (m *Manager) Wait(ctx context.Context, idOrName string) (int, error) {
	c, err := m.Get(idOrName)
	if err != nil {
		return -1, err
	}
	result, err := m.runtime.WaitContainer(ctx, c.ID)
	if err != nil {
		return -1, err
	}
	return result.ExitCode, nil
}

// Logs returns a ReadCloser that streams a container's stdout+stderr via the runtime.
func (m *Manager) Logs(idOrName string, follow bool) (io.ReadCloser, error) {
	c, err := m.Get(idOrName)
	if err != nil {
		return nil, err
	}
	return m.runtime.ContainerLogs(context.Background(), c.ID)
}

// WriteLog appends a log entry to a container's log file.
func (m *Manager) WriteLog(id, stream, line string) error {
	c, err := m.Get(id)
	if err != nil {
		return err
	}
	entry := types.LogEntry{
		Stream:    stream,
		Log:       line,
		Timestamp: time.Now(),
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	f, err := os.OpenFile(c.LogPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

// Stats returns real-time resource usage for a running container.
func (m *Manager) Stats(ctx context.Context, idOrName string) (*runtime.Stats, error) {
	c, err := m.Get(idOrName)
	if err != nil {
		return nil, err
	}
	return m.runtime.ContainerStats(ctx, c.ID)
}

// waitForExit is called in a goroutine after StartContainer. When the process
// exits it updates the container state in the database.
func (m *Manager) waitForExit(id string) {
	result, _ := m.runtime.WaitContainer(context.Background(), id)

	m.mu.Lock()
	c, ok := m.containers[id]
	m.mu.Unlock()
	if !ok {
		return
	}

	c.Status = types.StatusExited
	c.ExitCode = result.ExitCode
	c.FinishedAt = time.Now()
	m.save(c)

	m.log.WithFields(logrus.Fields{
		"id":       c.ShortID,
		"exitCode": c.ExitCode,
	}).Info("container exited")
}

func (m *Manager) buildRuntimeConfig(c *types.Container) *runtime.CreateConfig {
	// Use container name (strip leading "/") as hostname — matches Docker behaviour.
	hostname := strings.TrimPrefix(c.Name, "/")
	return &runtime.CreateConfig{
		ContainerID:  c.ID,
		Name:         c.Name,
		ImageRef:     c.ImageName,
		Cmd:          c.Config.Cmd,
		Entrypoint:   c.Config.Entrypoint,
		Env:          c.Config.Env,
		WorkingDir:   c.Config.WorkingDir,
		User:         c.Config.User,
		Tty:          c.Config.Tty,
		OpenStdin:    c.Config.OpenStdin,
		NetworkMode:  c.HostConfig.NetworkMode,
		Hostname:     hostname,
		PortBindings: c.HostConfig.PortBindings,
		Mounts:       c.HostConfig.Mounts,
		Memory:       c.HostConfig.Memory,
		CPUShares:    c.HostConfig.CPUShares,
	}
}

func (m *Manager) save(c *types.Container) error {
	return m.db.Put(storage.BucketContainers, c.ID, c)
}

func (m *Manager) loadFromDB() error {
	raw, err := m.db.List(storage.BucketContainers, func() interface{} { return &types.Container{} })
	if err != nil {
		return err
	}
	for _, r := range raw {
		c := r.(*types.Container)
		// Containers that were "running" when the daemon died are now "exited".
		if c.Status == types.StatusRunning || c.Status == types.StatusRestarting {
			c.Status = types.StatusExited
			m.db.Put(storage.BucketContainers, c.ID, c)
		}
		m.containers[c.ID] = c
	}
	return nil
}

// mergeEnv returns image defaults overridden by runtime env.
func mergeEnv(imageEnv, runtimeEnv []string) []string {
	merged := make(map[string]string, len(imageEnv)+len(runtimeEnv))
	for _, e := range imageEnv {
		for i, c := range e {
			if c == '=' {
				merged[e[:i]] = e[i+1:]
				break
			}
		}
	}
	for _, e := range runtimeEnv {
		for i, c := range e {
			if c == '=' {
				merged[e[:i]] = e[i+1:]
				break
			}
		}
	}
	result := make([]string, 0, len(merged))
	for k, v := range merged {
		result = append(result, k+"="+v)
	}
	return result
}
