//go:build windows

package wsl2

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/sirupsen/logrus"
	agentpkg "github.com/wingocker/wingocker/pkg/agent"
	"github.com/wingocker/wingocker/pkg/runtime"
)

const AgentTCPPort = "2376"

type Runtime struct {
	client  *http.Client
	baseURL string
	log     *logrus.Logger
}

func New(log *logrus.Logger) *Runtime {
	return &Runtime{
		client:  &http.Client{},
		baseURL: "http://localhost:" + AgentTCPPort,
		log:     log,
	}
}

func (r *Runtime) Name() string { return "wsl2" }

func (r *Runtime) EnsureImage(ctx context.Context, ref, username, password string) error {
	return r.post(ctx, "/images/pull", agentpkg.PullRequest{
		Ref:      ref,
		Username: username,
		Password: password,
	}, nil)
}

func (r *Runtime) CreateContainer(ctx context.Context, cfg *runtime.CreateConfig) error {
	req := agentpkg.CreateContainerRequest{
		ID:          cfg.ContainerID,
		ImageRef:    cfg.ImageRef,
		Cmd:         cfg.Cmd,
		Entrypoint:  cfg.Entrypoint,
		Env:         cfg.Env,
		WorkingDir:  cfg.WorkingDir,
		User:        cfg.User,
		Tty:         cfg.Tty,
		OpenStdin:   cfg.OpenStdin,
		NetworkName: cfg.NetworkMode,
		Hostname:    cfg.Hostname,
		MemoryBytes: cfg.Memory,
		CPUShares:   cfg.CPUShares,
	}

	for _, pb := range cfg.PortBindings {
		req.PortBindings = append(req.PortBindings, agentpkg.PortBinding{
			HostIP:        pb.HostIP,
			HostPort:      mustParsePort(pb.HostPort),
			ContainerPort: mustParsePort(pb.ContainerPort),
			Protocol:      pb.Protocol,
		})
	}
	for _, m := range cfg.Mounts {
		req.Mounts = append(req.Mounts, agentpkg.Mount{
			Source:      m.Source,
			Destination: m.Destination,
			ReadOnly:    m.ReadOnly,
		})
	}

	var resp agentpkg.CreateContainerResponse
	return r.post(ctx, "/containers/create", req, &resp)
}

func (r *Runtime) StartContainer(ctx context.Context, id string, attach *runtime.AttachConfig) error {

	_ = attach
	return r.post(ctx, fmt.Sprintf("/containers/%s/start", id), agentpkg.StartContainerRequest{}, nil)
}

func (r *Runtime) WaitContainer(ctx context.Context, id string) (runtime.ExecResult, error) {

	resp, err := r.get(ctx, fmt.Sprintf("/containers/%s/wait", id))
	if err != nil {
		return runtime.ExecResult{}, err
	}
	defer resp.Body.Close()

	var state agentpkg.ContainerState
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		return runtime.ExecResult{}, err
	}
	return runtime.ExecResult{ExitCode: state.ExitCode}, nil
}

func (r *Runtime) StopContainer(ctx context.Context, id string, timeoutSec int) error {
	return r.post(ctx, fmt.Sprintf("/containers/%s/stop", id),
		agentpkg.StopContainerRequest{TimeoutSec: timeoutSec}, nil)
}

func (r *Runtime) KillContainer(ctx context.Context, id string) error {
	return r.delete(ctx, fmt.Sprintf("/containers/%s/kill", id))
}

func (r *Runtime) RemoveContainer(ctx context.Context, id string) error {
	return r.delete(ctx, fmt.Sprintf("/containers/%s", id))
}

func (r *Runtime) ExecInContainer(ctx context.Context, id string, cfg *runtime.CreateConfig, _ *runtime.AttachConfig) (runtime.ExecResult, error) {
	req := agentpkg.ExecRequest{
		Cmd:        cfg.Cmd,
		Env:        cfg.Env,
		WorkingDir: cfg.WorkingDir,
	}
	var state agentpkg.ContainerState
	if err := r.post(ctx, fmt.Sprintf("/containers/%s/exec", id), req, &state); err != nil {
		return runtime.ExecResult{}, err
	}
	return runtime.ExecResult{ExitCode: state.ExitCode}, nil
}

func (r *Runtime) ContainerLogs(ctx context.Context, id string) (io.ReadCloser, error) {
	resp, err := r.get(ctx, fmt.Sprintf("/containers/%s/logs", id))
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (r *Runtime) ContainerStats(ctx context.Context, id string) (*runtime.Stats, error) {
	resp, err := r.get(ctx, fmt.Sprintf("/containers/%s/stats", id))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var s agentpkg.StatsResponse
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return nil, err
	}
	return &runtime.Stats{
		CPUPercent:     s.CPUPercent,
		MemoryUsage:    s.MemoryUsage,
		MemoryLimit:    s.MemoryLimit,
		NetworkRxBytes: s.NetworkRxBytes,
		NetworkTxBytes: s.NetworkTxBytes,
	}, nil
}

func (r *Runtime) post(ctx context.Context, path string, body, out interface{}) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("wsl2 agent POST %s: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		var e agentpkg.ErrorResponse
		json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("wsl2 agent POST %s: %s", path, e.Message)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (r *Runtime) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wsl2 agent GET %s: %w", path, err)
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("wsl2 agent GET %s: %s", path, b)
	}
	return resp, nil
}

func (r *Runtime) delete(ctx context.Context, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, r.baseURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("wsl2 agent DELETE %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("wsl2 agent DELETE %s: %s", path, b)
	}
	return nil
}

func (r *Runtime) CreateNetwork(ctx context.Context, id, name, subnet, gateway string) error {
	return r.post(ctx, "/networks/create", agentpkg.CreateNetworkRequest{
		ID:      id,
		Name:    name,
		Subnet:  subnet,
		Gateway: gateway,
	}, nil)
}

func (r *Runtime) RemoveNetwork(ctx context.Context, id string) error {
	return r.delete(ctx, "/networks/"+id)
}

func (r *Runtime) BuildImage(ctx context.Context, opts runtime.BuildOptions) (*runtime.BuildResult, error) {
	q := url.Values{}
	for _, t := range opts.Tags {
		q.Add("t", t)
	}
	df := opts.Dockerfile
	if df == "" {
		df = "Dockerfile"
	}
	q.Set("dockerfile", df)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		r.baseURL+"/images/build?"+q.Encode(), opts.ContextTar)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-tar")

	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wsl2 agent POST /images/build: %w", err)
	}
	defer resp.Body.Close()

	var logBuf strings.Builder
	var summary agentpkg.BuildSummary
	var buildErr string

	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		logBuf.WriteString(line)
		logBuf.WriteByte('\n')

		if len(line) > 0 && line[0] == '{' {
			var errObj struct {
				Error string `json:"error"`
			}
			if json.Unmarshal([]byte(line), &errObj) == nil && errObj.Error != "" {
				buildErr = errObj.Error
				continue
			}
			json.Unmarshal([]byte(line), &summary)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("wsl2 agent build: read response: %w", err)
	}

	if resp.StatusCode >= 400 || buildErr != "" {
		if buildErr != "" {
			return nil, fmt.Errorf("build: %s", buildErr)
		}
		return nil, fmt.Errorf("build: agent returned status %d", resp.StatusCode)
	}
	if summary.ImageID == "" {
		return nil, fmt.Errorf("build: agent did not return image summary")
	}

	return &runtime.BuildResult{
		ImageID:  summary.ImageID,
		RepoTags: summary.RepoTags,
		Size:     summary.Size,
		Log:      logBuf.String(),
	}, nil
}

func mustParsePort(s string) int {
	var p int
	fmt.Sscanf(s, "%d", &p)
	return p
}
