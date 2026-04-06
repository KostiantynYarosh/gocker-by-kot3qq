package api

import (
	"context"
	"fmt"
	"net"
	"net/http"

	winio "github.com/Microsoft/go-winio"
	"github.com/sirupsen/logrus"
	"github.com/wingocker/wingocker/pkg/api/handlers"
	"github.com/wingocker/wingocker/pkg/container"
	"github.com/wingocker/wingocker/pkg/image"
	"github.com/wingocker/wingocker/pkg/network"
	"github.com/wingocker/wingocker/pkg/runtime"
	"github.com/wingocker/wingocker/pkg/volume"
)

const (
	PipeName = `\\.\pipe\wingocker`
)

type Server struct {
	mux        *http.ServeMux
	httpServer *http.Server
	log        *logrus.Logger
}

type Dependencies struct {
	Containers *container.Manager
	Images     *image.Store
	Puller     *image.Puller
	Networks   *network.Manager
	Volumes    *volume.Manager
	Runtime    runtime.Runtime
}

func NewServer(deps Dependencies, log *logrus.Logger) *Server {
	mux := http.NewServeMux()
	s := &Server{mux: mux, log: log}

	h := handlers.New(handlers.Deps{
		Containers: deps.Containers,
		Images:     deps.Images,
		Puller:     deps.Puller,
		Networks:   deps.Networks,
		Volumes:    deps.Volumes,
		Runtime:    deps.Runtime,
	}, log)

	mux.HandleFunc("GET /_ping", h.Ping)
	mux.HandleFunc("GET /v1.41/_ping", h.Ping)
	mux.HandleFunc("GET /v1.41/info", h.Info)
	mux.HandleFunc("GET /v1.41/version", h.Version)

	mux.HandleFunc("GET /v1.41/containers/json", h.ContainerList)
	mux.HandleFunc("POST /v1.41/containers/create", h.ContainerCreate)
	mux.HandleFunc("GET /v1.41/containers/{id}/json", h.ContainerInspect)
	mux.HandleFunc("POST /v1.41/containers/{id}/start", h.ContainerStart)
	mux.HandleFunc("POST /v1.41/containers/{id}/wait", h.ContainerWait)
	mux.HandleFunc("POST /v1.41/containers/{id}/stop", h.ContainerStop)
	mux.HandleFunc("POST /v1.41/containers/{id}/kill", h.ContainerKill)
	mux.HandleFunc("DELETE /v1.41/containers/{id}", h.ContainerRemove)
	mux.HandleFunc("GET /v1.41/containers/{id}/logs", h.ContainerLogs)
	mux.HandleFunc("GET /v1.41/containers/{id}/stats", h.ContainerStats)
	mux.HandleFunc("POST /v1.41/containers/{id}/exec", h.ContainerExecCreate)
	mux.HandleFunc("POST /v1.41/exec/{id}/start", h.ContainerExecStart)

	mux.HandleFunc("GET /v1.41/images/json", h.ImageList)
	mux.HandleFunc("POST /v1.41/images/create", h.ImagePull)
	mux.HandleFunc("POST /v1.41/images/build", h.ImageBuild)
	mux.HandleFunc("GET /v1.41/images/{name}/json", h.ImageInspect)
	mux.HandleFunc("DELETE /v1.41/images/{name}", h.ImageRemove)

	mux.HandleFunc("GET /v1.41/networks", h.NetworkList)
	mux.HandleFunc("POST /v1.41/networks/create", h.NetworkCreate)
	mux.HandleFunc("GET /v1.41/networks/{id}", h.NetworkInspect)
	mux.HandleFunc("DELETE /v1.41/networks/{id}", h.NetworkRemove)

	mux.HandleFunc("GET /v1.41/volumes", h.VolumeList)
	mux.HandleFunc("POST /v1.41/volumes/create", h.VolumeCreate)
	mux.HandleFunc("GET /v1.41/volumes/{name}", h.VolumeInspect)
	mux.HandleFunc("DELETE /v1.41/volumes/{name}", h.VolumeRemove)

	s.httpServer = &http.Server{
		Handler: logging(mux, log),
	}

	return s
}

func (s *Server) ListenAndServe() error {
	l, err := winio.ListenPipe(PipeName, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;WD)",
		MessageMode:        false,
		InputBufferSize:    65536,
		OutputBufferSize:   65536,
	})
	if err != nil {
		return fmt.Errorf("api: listen pipe %s: %w", PipeName, err)
	}

	s.log.Infof("API listening on %s", PipeName)
	return s.httpServer.Serve(l)
}

func (s *Server) ListenTCP(addr string) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("api: listen tcp %s: %w", addr, err)
	}
	s.log.Infof("API listening on tcp %s", addr)
	return s.httpServer.Serve(l)
}

func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}

func logging(next http.Handler, log *logrus.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.WithFields(logrus.Fields{
			"method": r.Method,
			"path":   r.URL.Path,
		}).Debug("api request")
		next.ServeHTTP(w, r)
	})
}
