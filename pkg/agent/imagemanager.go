//go:build linux

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/sirupsen/logrus"
)

// LocalImage is an image stored in the agent's local image store.
type LocalImage struct {
	ID           string            `json:"id"`
	ShortID      string            `json:"short_id"`
	RepoTags     []string          `json:"repo_tags"`
	RepoDigests  []string          `json:"repo_digests"`
	LayerDirs    []string          `json:"layer_dirs"`    // extracted layer paths, base→top
	Config       ImageConfig       `json:"config"`
	OS           string            `json:"os"`
	Architecture string            `json:"architecture"`
	Size         int64             `json:"size"`
	CreatedAt    time.Time         `json:"created_at"`
}

// ImageConfig holds the runtime configuration extracted from the OCI config.
type ImageConfig struct {
	Cmd        []string          `json:"Cmd"`
	Entrypoint []string          `json:"Entrypoint"`
	Env        []string          `json:"Env"`
	WorkingDir string            `json:"WorkingDir"`
	User       string            `json:"User"`
	Labels     map[string]string `json:"Labels"`
}

// ImageManager pulls images from OCI registries and stores extracted layers
// in the agent's data directory.
//
// Directory layout:
//
//	<dataDir>/images/blobs/<sha256>          — raw compressed layer tarballs
//	<dataDir>/images/layers/<sha256>/        — extracted layer directories
//	<dataDir>/images/metadata/<id>.json      — LocalImage JSON record
type ImageManager struct {
	mu       sync.RWMutex
	images   map[string]*LocalImage // id → image
	dataDir  string
	log      *logrus.Logger
}

// NewImageManager creates an ImageManager rooted at dataDir/images.
func NewImageManager(dataDir string, log *logrus.Logger) (*ImageManager, error) {
	for _, sub := range []string{"blobs", "layers", "metadata"} {
		if err := os.MkdirAll(filepath.Join(dataDir, "images", sub), 0755); err != nil {
			return nil, fmt.Errorf("imagemanager: mkdir: %w", err)
		}
	}
	m := &ImageManager{
		images:  make(map[string]*LocalImage),
		dataDir: dataDir,
		log:     log,
	}
	if err := m.loadMetadata(); err != nil {
		return nil, err
	}
	return m, nil
}

// Pull downloads an image from a registry and stores it locally.
// If the image already exists in the local store (e.g. built with `build`),
// it is returned immediately without contacting the registry.
func (m *ImageManager) Pull(ctx context.Context, ref, username, password string) (*LocalImage, error) {
	m.log.WithField("ref", ref).Info("pulling image")

	// Short-circuit: return local image if already present by tag or ID.
	if existing, err := m.Get(ref); err == nil {
		m.log.WithField("ref", ref).Info("image already present locally")
		return existing, nil
	}

	nameRef, err := name.ParseReference(ref)
	if err != nil {
		return nil, fmt.Errorf("imagemanager: bad ref %q: %w", ref, err)
	}

	auth := authn.Anonymous
	if username != "" {
		auth = authn.FromConfig(authn.AuthConfig{Username: username, Password: password})
	}

	img, err := remote.Image(nameRef,
		remote.WithAuth(auth),
		remote.WithContext(ctx),
	)
	if err != nil {
		return nil, fmt.Errorf("imagemanager: fetch %s: %w", ref, err)
	}

	digest, err := img.Digest()
	if err != nil {
		return nil, err
	}
	imageID := strings.TrimPrefix(digest.String(), "sha256:")

	// Return cached image if already present.
	if existing := m.getByID(imageID); existing != nil {
		m.log.WithField("id", imageID[:12]).Info("image already present")
		return existing, nil
	}

	cfgFile, err := img.ConfigFile()
	if err != nil {
		return nil, err
	}

	layers, err := img.Layers()
	if err != nil {
		return nil, err
	}

	// Download and extract layers in parallel (max 3 concurrent).
	sem := make(chan struct{}, 3)
	errs := make([]error, len(layers))
	layerDirs := make([]string, len(layers))
	var wg sync.WaitGroup

	for i, layer := range layers {
		wg.Add(1)
		go func(idx int, l v1.Layer) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			d, e := l.Digest()
			if e != nil {
				errs[idx] = e
				return
			}
			layerDir := m.layerDir(d.Hex)

			// Skip if already extracted.
			if dirExists(layerDir) {
				layerDirs[idx] = layerDir
				return
			}

			m.log.WithField("layer", d.Hex[:12]).Info("extracting layer")

			rc, e := l.Uncompressed()
			if e != nil {
				errs[idx] = fmt.Errorf("layer %s uncompressed: %w", d.Hex[:12], e)
				return
			}
			defer rc.Close()

			if e = os.MkdirAll(layerDir, 0755); e != nil {
				errs[idx] = e
				return
			}
			if e = extractTar(rc, layerDir); e != nil {
				errs[idx] = fmt.Errorf("layer %s extract: %w", d.Hex[:12], e)
				return
			}
			layerDirs[idx] = layerDir
		}(i, layer)
	}
	wg.Wait()

	for _, e := range errs {
		if e != nil {
			return nil, e
		}
	}

	var totalSize int64
	for _, l := range layers {
		if sz, e := l.Size(); e == nil {
			totalSize += sz
		}
	}

	local := &LocalImage{
		ID:           imageID,
		ShortID:      imageID[:12],
		RepoTags:     []string{nameRef.String()},
		RepoDigests:  []string{digest.String()},
		LayerDirs:    layerDirs,
		OS:           cfgFile.OS,
		Architecture: cfgFile.Architecture,
		Size:         totalSize,
		CreatedAt:    time.Now(),
		Config: ImageConfig{
			Cmd:        cfgFile.Config.Cmd,
			Entrypoint: cfgFile.Config.Entrypoint,
			Env:        cfgFile.Config.Env,
			WorkingDir: cfgFile.Config.WorkingDir,
			User:       cfgFile.Config.User,
			Labels:     cfgFile.Config.Labels,
		},
	}

	if err := m.saveMetadata(local); err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.images[imageID] = local
	m.mu.Unlock()

	m.log.WithField("id", imageID[:12]).Info("image pull complete")
	return local, nil
}

// Get returns a local image by full ID, short-ID prefix, or repo tag.
func (m *ImageManager) Get(ref string) (*LocalImage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, img := range m.images {
		// Tag match.
		for _, t := range img.RepoTags {
			if t == ref || t == ref+":latest" {
				return img, nil
			}
		}
		// ID match (full or prefix).
		if img.ID == ref || strings.HasPrefix(img.ID, ref) || strings.HasPrefix(img.ShortID, ref) {
			return img, nil
		}
	}
	return nil, fmt.Errorf("imagemanager: %q not found", ref)
}

// List returns all local images.
func (m *ImageManager) List() []*LocalImage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]*LocalImage, 0, len(m.images))
	for _, img := range m.images {
		result = append(result, img)
	}
	return result
}

// Remove deletes the image metadata (does NOT delete shared layer directories).
func (m *ImageManager) Remove(ref string) error {
	img, err := m.Get(ref)
	if err != nil {
		return err
	}
	os.Remove(m.metadataPath(img.ID))
	m.mu.Lock()
	delete(m.images, img.ID)
	m.mu.Unlock()
	return nil
}

// ─── Private helpers ──────────────────────────────────────────────────────────

func (m *ImageManager) layerDir(hex string) string {
	return filepath.Join(m.dataDir, "images", "layers", hex)
}

func (m *ImageManager) metadataPath(id string) string {
	return filepath.Join(m.dataDir, "images", "metadata", id+".json")
}

func (m *ImageManager) saveMetadata(img *LocalImage) error {
	data, err := json.Marshal(img)
	if err != nil {
		return err
	}
	return os.WriteFile(m.metadataPath(img.ID), data, 0644)
}

func (m *ImageManager) loadMetadata() error {
	dir := filepath.Join(m.dataDir, "images", "metadata")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil // empty store is fine
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var img LocalImage
		if err := json.Unmarshal(data, &img); err != nil {
			continue
		}
		m.images[img.ID] = &img
	}
	return nil
}

func (m *ImageManager) getByID(id string) *LocalImage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.images[id]
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
