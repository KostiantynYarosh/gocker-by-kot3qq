//go:build linux

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"

	"github.com/sirupsen/logrus"
)

// flushWriter wraps an http.ResponseWriter and flushes after every Write.
type flushWriter struct {
	w http.ResponseWriter
	f http.Flusher
}

func newFlushWriter(w http.ResponseWriter) *flushWriter {
	fw := &flushWriter{w: w}
	if f, ok := w.(http.Flusher); ok {
		fw.f = f
	}
	return fw
}

func (fw *flushWriter) Write(p []byte) (int, error) {
	n, err := fw.w.Write(p)
	if fw.f != nil {
		fw.f.Flush()
	}
	return n, err
}

// Server is the HTTP server running inside WSL2.
// The Windows daemon connects to it via the Unix socket.
type Server struct {
	images *ImageManager
	runner *Runner
	netMgr *NetManager
	log    *logrus.Logger
	srv    *http.Server
}

// NewServer wires up all HTTP routes and returns a ready-to-serve Server.
func NewServer(images *ImageManager, runner *Runner, netMgr *NetManager, log *logrus.Logger) *Server {
	s := &Server{images: images, runner: runner, netMgr: netMgr, log: log}

	mux := http.NewServeMux()

	// Agent info.
	mux.HandleFunc("GET /agent/info", s.handleInfo)

	// Images.
	mux.HandleFunc("GET /images", s.handleImageList)
	mux.HandleFunc("POST /images/pull", s.handleImagePull)
	mux.HandleFunc("POST /images/build", s.handleImageBuild)
	mux.HandleFunc("DELETE /images/{ref}", s.handleImageRemove)

	// Networks.
	mux.HandleFunc("POST /networks/create", s.handleNetworkCreate)
	mux.HandleFunc("DELETE /networks/{id}", s.handleNetworkRemove)

	// Containers.
	mux.HandleFunc("POST /containers/create", s.handleContainerCreate)
	mux.HandleFunc("POST /containers/{id}/start", s.handleContainerStart)
	mux.HandleFunc("GET /containers/{id}/wait", s.handleContainerWait)
	mux.HandleFunc("POST /containers/{id}/stop", s.handleContainerStop)
	mux.HandleFunc("DELETE /containers/{id}/kill", s.handleContainerKill)
	mux.HandleFunc("DELETE /containers/{id}", s.handleContainerRemove)
	mux.HandleFunc("GET /containers/{id}", s.handleContainerState)
	mux.HandleFunc("GET /containers/{id}/stats", s.handleContainerStats)
	mux.HandleFunc("GET /containers/{id}/logs", s.handleContainerLogs)
	mux.HandleFunc("POST /containers/{id}/exec", s.handleContainerExec)

	s.srv = &http.Server{Handler: requestLog(mux, log)}
	return s
}

// ListenAndServe starts the Unix socket listener and serves HTTP.
func (s *Server) ListenAndServe(socketPath string) error {
	os.Remove(socketPath)
	l, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("agent: listen %s: %w", socketPath, err)
	}
	if err := os.Chmod(socketPath, 0660); err != nil {
		return err
	}
	s.log.Infof("agent: listening on %s", socketPath)
	return s.srv.Serve(l)
}

// ListenAndServeTCP starts a TCP listener on addr (e.g. ":2376") and serves HTTP.
// WSL2 auto-forwards TCP ports to the Windows host, so the Windows daemon can
// reach the agent at http://localhost:2376 without AF_UNIX UNC path issues.
func (s *Server) ListenAndServeTCP(addr string) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("agent: listen tcp %s: %w", addr, err)
	}
	s.log.Infof("agent: listening on tcp %s", addr)
	return s.srv.Serve(l)
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}

// ─── Handlers ─────────────────────────────────────────────────────────────────

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, AgentInfo{
		Version:   "1.0.0",
		Kernel:    readFile("/proc/version"),
		RuncPath:  s.runner.runcPath,
		OverlayFS: overlayfsSupported(),
	})
}

func (s *Server) handleImageList(w http.ResponseWriter, r *http.Request) {
	imgs := s.images.List()
	summaries := make([]ImageSummary, 0, len(imgs))
	for _, img := range imgs {
		summaries = append(summaries, ImageSummary{
			ID:       img.ID,
			ShortID:  img.ShortID,
			RepoTags: img.RepoTags,
			Size:     img.Size,
			OS:       img.OS,
			Arch:     img.Architecture,
		})
	}
	writeJSON(w, http.StatusOK, summaries)
}

func (s *Server) handleImagePull(w http.ResponseWriter, r *http.Request) {
	var req PullRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	img, err := s.images.Pull(r.Context(), req.Ref, req.Username, req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ImageSummary{
		ID: img.ID, ShortID: img.ShortID, RepoTags: img.RepoTags,
		Size: img.Size, OS: img.OS, Arch: img.Architecture,
	})
}

func (s *Server) handleImageBuild(w http.ResponseWriter, r *http.Request) {
	// Parse tags from ?t=name:tag (repeatable).
	tags := r.URL.Query()["t"]

	// The request body is a tar archive of the build context.
	// The Dockerfile path within the context is passed as ?dockerfile=… (default "Dockerfile").
	dockerfilePath := r.URL.Query().Get("dockerfile")
	if dockerfilePath == "" {
		dockerfilePath = "Dockerfile"
	}

	// Extract the build context tar into a temp directory.
	contextDir, err := os.MkdirTemp("", "wingocker-build-ctx-")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "build: create context dir: "+err.Error())
		return
	}
	defer os.RemoveAll(contextDir)

	if err := extractTar(r.Body, contextDir); err != nil {
		writeError(w, http.StatusBadRequest, "build: extract context: "+err.Error())
		return
	}

	// Read Dockerfile from extracted context.
	dfPath := contextDir + "/" + dockerfilePath
	dfBytes, err := os.ReadFile(dfPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, "build: read Dockerfile: "+err.Error())
		return
	}

	// Stream build output back as plain text, flushing every line.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	fw := newFlushWriter(w)

	builder := NewBuilder(s.runner, s.images, fw)
	img, err := builder.Build(r.Context(), string(dfBytes), contextDir, tags)
	if err != nil {
		fmt.Fprintf(fw, "ERROR: %s\n", err.Error())
		// Write a sentinel so the client knows the build failed.
		json.NewEncoder(fw).Encode(map[string]string{"error": err.Error()})
		return
	}

	// Write the final summary JSON line so the daemon can register the image.
	json.NewEncoder(fw).Encode(BuildSummary{
		ImageID:  img.ID,
		RepoTags: img.RepoTags,
		Size:     img.Size,
	})
}

func (s *Server) handleImageRemove(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	if err := s.images.Remove(ref); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleContainerCreate(w http.ResponseWriter, r *http.Request) {
	var req CreateContainerRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.runner.Create(r.Context(), &req); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, CreateContainerResponse{ID: req.ID})
}

func (s *Server) handleContainerStart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.runner.Start(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleContainerWait(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	exitCode, err := s.runner.Wait(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ContainerState{
		ID:       id,
		Status:   "exited",
		ExitCode: exitCode,
	})
}

func (s *Server) handleContainerStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req StopContainerRequest
	readJSON(r, &req)
	if req.TimeoutSec == 0 {
		req.TimeoutSec = 10
	}
	if err := s.runner.Stop(r.Context(), id, req.TimeoutSec); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleContainerKill(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.runner.Kill(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleContainerRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.runner.Remove(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleContainerState(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, err := s.runner.State(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ContainerState{
		ID:         rec.ID,
		Status:     rec.Status,
		PID:        rec.PID,
		ExitCode:   rec.ExitCode,
		StartedAt:  rec.StartedAt.Format("2006-01-02T15:04:05Z"),
		FinishedAt: rec.FinishedAt.Format("2006-01-02T15:04:05Z"),
	})
}

func (s *Server) handleContainerStats(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, err := s.runner.State(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	var memUsage, memLimit uint64
	if rec.PID > 0 {
		memUsage = readCgroupUint(fmt.Sprintf("/sys/fs/cgroup/memory/proc/%d/mem_current", rec.PID))
		memLimit = readCgroupUint("/sys/fs/cgroup/memory/memory.max")
	}
	writeJSON(w, http.StatusOK, StatsResponse{
		MemoryUsage: memUsage,
		MemoryLimit: memLimit,
	})
}

func (s *Server) handleContainerLogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rc, err := s.runner.Logs(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	io.Copy(w, rc)
}

func (s *Server) handleNetworkCreate(w http.ResponseWriter, r *http.Request) {
	var req CreateNetworkRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.netMgr.Create(req.ID, req.Name, req.Subnet, req.Gateway); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) handleNetworkRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.netMgr.Remove(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleContainerExec(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req ExecRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	exitCode, err := s.runner.Exec(r.Context(), id, &req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ContainerState{ID: id, ExitCode: exitCode})
}

// ─── Shared helpers ───────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorResponse{Message: msg})
}

func readJSON(r *http.Request, v interface{}) error {
	return json.NewDecoder(r.Body).Decode(v)
}

func requestLog(next http.Handler, log *logrus.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.WithFields(logrus.Fields{"method": r.Method, "path": r.URL.Path}).Debug("agent request")
		next.ServeHTTP(w, r)
	})
}

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func readCgroupUint(path string) uint64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseUint(string(b[:len(b)-1]), 10, 64)
	return v
}

func overlayfsSupported() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	b, err := os.ReadFile("/proc/filesystems")
	if err != nil {
		return false
	}
	return contains(string(b), "overlay")
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
