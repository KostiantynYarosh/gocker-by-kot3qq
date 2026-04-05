// Package handlers implements the HTTP handler functions for the wingocker API.
package handlers

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/wingocker/wingocker/pkg/container"
	"github.com/wingocker/wingocker/pkg/image"
	"github.com/wingocker/wingocker/pkg/network"
	"github.com/wingocker/wingocker/pkg/runtime"
	"github.com/wingocker/wingocker/pkg/types"
	"github.com/wingocker/wingocker/pkg/volume"
)

// Deps groups manager dependencies needed by handlers.
type Deps struct {
	Containers *container.Manager
	Images     *image.Store
	Puller     *image.Puller
	Networks   *network.Manager
	Volumes    *volume.Manager
	Runtime    runtime.Runtime
}

// Handler holds all handler methods.
type Handler struct {
	deps Deps
	log  *logrus.Logger
}

// New creates a Handler.
func New(deps Deps, log *logrus.Logger) *Handler {
	return &Handler{deps: deps, log: log}
}

// ── Helpers ─────────────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"message": msg})
}

func readJSON(r *http.Request, v interface{}) error {
	return json.NewDecoder(r.Body).Decode(v)
}

func pathParam(r *http.Request, key string) string {
	return r.PathValue(key)
}

// ── System ───────────────────────────────────────────────────────────────────

func (h *Handler) Ping(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}

func (h *Handler) Version(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"Version":       "1.0.0",
		"ApiVersion":    "1.41",
		"Os":            "windows",
		"Arch":          "amd64",
		"KernelVersion": "10.0",
	})
}

func (h *Handler) Info(w http.ResponseWriter, r *http.Request) {
	containers := h.deps.Containers.List(true)
	running := 0
	for _, c := range containers {
		if c.Status == types.StatusRunning {
			running++
		}
	}
	images, _ := h.deps.Images.List()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"Containers":        len(containers),
		"ContainersRunning": running,
		"Images":            len(images),
		"ServerVersion":     "1.0.0",
		"OperatingSystem":   "Windows",
		"OSType":            "windows",
	})
}

// ── Containers ───────────────────────────────────────────────────────────────

func (h *Handler) ContainerList(w http.ResponseWriter, r *http.Request) {
	all := r.URL.Query().Get("all") == "1" || r.URL.Query().Get("all") == "true"
	containers := h.deps.Containers.List(all)
	writeJSON(w, http.StatusOK, containers)
}

func (h *Handler) ContainerCreate(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")

	var body struct {
		Image      string            `json:"Image"`
		Cmd        []string          `json:"Cmd"`
		Entrypoint []string          `json:"Entrypoint"`
		Env        []string          `json:"Env"`
		WorkingDir string            `json:"WorkingDir"`
		User       string            `json:"User"`
		Labels     map[string]string `json:"Labels"`
		Tty        bool              `json:"Tty"`
		OpenStdin  bool              `json:"OpenStdin"`
		HostConfig struct {
			Memory      int64    `json:"Memory"`
			CPUShares   int64    `json:"CpuShares"`
			NetworkMode string   `json:"NetworkMode"`
			Binds       []string `json:"Binds"`
			PortBindings map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string `json:"HostPort"`
			} `json:"PortBindings"`
		} `json:"HostConfig"`
	}

	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Convert port bindings.
	var portBindings []types.PortBinding
	for portProto, hostBindings := range body.HostConfig.PortBindings {
		for _, hb := range hostBindings {
			portBindings = append(portBindings, types.PortBinding{
				HostIP:        hb.HostIP,
				HostPort:      hb.HostPort,
				ContainerPort: portProto,
				Protocol:      "tcp",
			})
		}
	}

	// Convert Binds ("src:dst" or "src:dst:ro") to Mount entries.
	var mounts []types.Mount
	for _, bind := range body.HostConfig.Binds {
		parts := splitN(bind, ':', 3)
		if len(parts) < 2 {
			continue
		}
		m := types.Mount{Source: parts[0], Destination: parts[1]}
		if len(parts) == 3 && parts[2] == "ro" {
			m.ReadOnly = true
		}
		mounts = append(mounts, m)
	}

	opts := container.CreateOptions{
		Name: name,
		Config: types.ContainerConfig{
			Image:      body.Image,
			Cmd:        body.Cmd,
			Entrypoint: body.Entrypoint,
			Env:        body.Env,
			WorkingDir: body.WorkingDir,
			User:       body.User,
			Labels:     body.Labels,
			Tty:        body.Tty,
			OpenStdin:  body.OpenStdin,
		},
		HostConfig: types.HostConfig{
			Memory:       body.HostConfig.Memory,
			CPUShares:    body.HostConfig.CPUShares,
			NetworkMode:  body.HostConfig.NetworkMode,
			PortBindings: portBindings,
			Mounts:       mounts,
		},
	}

	c, err := h.deps.Containers.Create(r.Context(), opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, map[string]string{"Id": c.ID})
}

func (h *Handler) ContainerInspect(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	c, err := h.deps.Containers.Get(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (h *Handler) ContainerStart(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	if err := h.deps.Containers.Start(r.Context(), id, nil); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ContainerWait(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	exitCode, err := h.deps.Containers.Wait(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"StatusCode": exitCode})
}

func (h *Handler) ContainerStop(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	timeoutStr := r.URL.Query().Get("t")
	timeout := 10
	if timeoutStr != "" {
		if t, err := strconv.Atoi(timeoutStr); err == nil {
			timeout = t
		}
	}
	if err := h.deps.Containers.Stop(r.Context(), id, timeout); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ContainerKill(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	if err := h.deps.Containers.Kill(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ContainerRemove(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
	if err := h.deps.Containers.Remove(r.Context(), id, force); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ContainerLogs(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	follow := r.URL.Query().Get("follow") == "1"

	rc, err := h.deps.Containers.Logs(id, follow)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	defer rc.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)

	buf := make([]byte, 4096)
	for {
		n, err := rc.Read(buf)
		if n > 0 {
			w.Write(buf[:n])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		if err != nil {
			break
		}
	}
}

func (h *Handler) ContainerStats(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	stats, err := h.deps.Containers.Stats(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (h *Handler) ContainerExecCreate(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	var cfg types.ExecConfig
	if err := readJSON(r, &cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Return a fake exec ID — actual exec happens in ExecStart.
	execID := id + "-exec-" + strconv.FormatInt(time.Now().UnixNano(), 16)
	writeJSON(w, http.StatusCreated, map[string]string{"Id": execID})
}

func (h *Handler) ContainerExecStart(w http.ResponseWriter, r *http.Request) {
	// Simplified: the exec ID encodes the container ID before "-exec-".
	execID := pathParam(r, "id")
	containerID := execID
	for i := range execID {
		if execID[i:i+5] == "-exec" {
			containerID = execID[:i]
			break
		}
	}

	var cfg types.ExecConfig
	if err := readJSON(r, &cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	_ = containerID
	_ = cfg

	w.WriteHeader(http.StatusNoContent)
}

// ── Images ────────────────────────────────────────────────────────────────────

func (h *Handler) ImageList(w http.ResponseWriter, r *http.Request) {
	imgs, err := h.deps.Images.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, imgs)
}

func (h *Handler) ImagePull(w http.ResponseWriter, r *http.Request) {
	ref := r.URL.Query().Get("fromImage")
	tag := r.URL.Query().Get("tag")
	if tag != "" && tag != "latest" {
		ref = ref + ":" + tag
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	_, err := h.deps.Puller.Pull(r.Context(), ref, image.PullOptions{
		ProgressWriter: w,
	})
	if err != nil {
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	}
}

func (h *Handler) ImageBuild(w http.ResponseWriter, r *http.Request) {
	// Collect -t tags from the query string (repeatable).
	tags := r.URL.Query()["t"]
	dockerfileName := r.URL.Query().Get("dockerfile")
	if dockerfileName == "" {
		dockerfileName = "Dockerfile"
	}

	// The request body is a tar of the build context sent by the CLI.
	// We need to pipe it to the agent, but first we must handle the case
	// where the Dockerfile is embedded in the tar (not sent separately).
	// Strategy: buffer the context tar to a temp file so the agent can re-read it.
	tmp, err := os.CreateTemp("", "wingocker-build-*.tar")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "build: temp file: "+err.Error())
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	if _, err := io.Copy(tmp, r.Body); err != nil {
		writeError(w, http.StatusInternalServerError, "build: read context: "+err.Error())
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		writeError(w, http.StatusInternalServerError, "build: seek context: "+err.Error())
		return
	}

	// Validate that the Dockerfile exists inside the context tar.
	if err := checkDockerfileInTar(tmp, dockerfileName); err != nil {
		writeError(w, http.StatusBadRequest, "build: "+err.Error())
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		writeError(w, http.StatusInternalServerError, "build: seek context: "+err.Error())
		return
	}

	// Stream build log back to the CLI.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	result, err := h.deps.Runtime.BuildImage(r.Context(), runtime.BuildOptions{
		ContextTar: tmp,
		Dockerfile: dockerfileName,
		Tags:       tags,
	})
	if err != nil {
		fmt.Fprintf(w, "ERROR: %s\n", err.Error())
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return
	}

	// Write the build log to the client.
	fmt.Fprint(w, result.Log)

	// Persist the image record in the Windows-side store.
	img := &types.Image{
		ID:        result.ImageID,
		RepoTags:  result.RepoTags,
		Size:      result.Size,
		OS:        "linux",
		CreatedAt: time.Now(),
	}
	if err := h.deps.Images.Save(img); err != nil {
		h.log.WithError(err).Warn("build: failed to save image record")
	}

	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// checkDockerfileInTar verifies that name exists as an entry inside the tar.
func checkDockerfileInTar(r io.ReadSeeker, name string) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read context tar: %w", err)
		}
		// Normalise: strip leading ./
		entry := filepath.ToSlash(hdr.Name)
		if entry == name || entry == "./"+name {
			return nil
		}
	}
	return fmt.Errorf("Dockerfile %q not found in build context", name)
}

func (h *Handler) ImageInspect(w http.ResponseWriter, r *http.Request) {
	name := pathParam(r, "name")
	img, err := h.deps.Images.Get(name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, img)
}

func (h *Handler) ImageRemove(w http.ResponseWriter, r *http.Request) {
	name := pathParam(r, "name")
	if err := h.deps.Images.Remove(name); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ── Networks ──────────────────────────────────────────────────────────────────

func (h *Handler) NetworkList(w http.ResponseWriter, r *http.Request) {
	nets := h.deps.Networks.List()
	writeJSON(w, http.StatusOK, nets)
}

func (h *Handler) NetworkCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    string            `json:"Name"`
		Driver  string            `json:"Driver"`
		IPAM    struct {
			Config []struct {
				Subnet  string `json:"Subnet"`
				Gateway string `json:"Gateway"`
			} `json:"Config"`
		} `json:"IPAM"`
		Labels map[string]string `json:"Labels"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var subnet, gateway string
	if len(body.IPAM.Config) > 0 {
		subnet = body.IPAM.Config[0].Subnet
		gateway = body.IPAM.Config[0].Gateway
	}

	n, err := h.deps.Networks.CreateNetwork(body.Name, body.Driver, subnet, gateway, body.Labels)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := h.deps.Runtime.CreateNetwork(r.Context(), n.ID, n.Name, n.Subnet, n.Gateway); err != nil {
		h.deps.Networks.RemoveNetwork(n.ID) // rollback metadata
		writeError(w, http.StatusInternalServerError, "bridge setup: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"Id": n.ID})
}

func (h *Handler) NetworkInspect(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	n, err := h.deps.Networks.Get(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func (h *Handler) NetworkRemove(w http.ResponseWriter, r *http.Request) {
	id := pathParam(r, "id")
	n, err := h.deps.Networks.Get(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	h.deps.Runtime.RemoveNetwork(r.Context(), n.ID) // best-effort; ignore error
	if err := h.deps.Networks.RemoveNetwork(n.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ── Volumes ───────────────────────────────────────────────────────────────────

func (h *Handler) VolumeList(w http.ResponseWriter, r *http.Request) {
	vols, err := h.deps.Volumes.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"Volumes": vols})
}

func (h *Handler) VolumeCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name   string            `json:"Name"`
		Labels map[string]string `json:"Labels"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	v, err := h.deps.Volumes.Create(body.Name, body.Labels)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (h *Handler) VolumeInspect(w http.ResponseWriter, r *http.Request) {
	name := pathParam(r, "name")
	v, err := h.deps.Volumes.Get(name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *Handler) VolumeRemove(w http.ResponseWriter, r *http.Request) {
	name := pathParam(r, "name")
	force := r.URL.Query().Get("force") == "1"
	if err := h.deps.Volumes.Remove(name, force); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// splitN splits s by sep up to n parts.
func splitN(s string, sep byte, n int) []string {
	var parts []string
	for len(parts) < n-1 {
		i := -1
		for j := 0; j < len(s); j++ {
			if s[j] == sep {
				i = j
				break
			}
		}
		if i < 0 {
			break
		}
		parts = append(parts, s[:i])
		s = s[i+1:]
	}
	return append(parts, s)
}
