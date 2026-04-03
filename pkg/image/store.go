// Package image manages the local image store: pull, inspect, list, remove.
package image

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wingocker/wingocker/internal/idgen"
	"github.com/wingocker/wingocker/pkg/storage"
	"github.com/wingocker/wingocker/pkg/types"
)

// ErrImageNotFound is returned when a requested image is not in the local store.
var ErrImageNotFound = errors.New("image: not found")

// Store manages locally cached images on disk.
type Store struct {
	storageDir string       // e.g. C:\ProgramData\wingocker\images
	db         *storage.Store
}

// NewStore creates an image store rooted at storageDir.
func NewStore(storageDir string, db *storage.Store) (*Store, error) {
	dirs := []string{
		storageDir,
		filepath.Join(storageDir, "layers"),   // extracted layer directories
		filepath.Join(storageDir, "blobs"),    // raw compressed blobs (by digest)
		filepath.Join(storageDir, "overlay"),  // per-container overlay dirs
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return nil, fmt.Errorf("image store: mkdir %s: %w", d, err)
		}
	}
	return &Store{storageDir: storageDir, db: db}, nil
}

// Get returns the image matching id or tag (e.g. "nginx:latest" or full sha256).
// If nameOrID looks like a full or short ID, we search by prefix.
func (s *Store) Get(nameOrID string) (*types.Image, error) {
	// First try exact tag match.
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	for _, img := range all {
		for _, tag := range img.RepoTags {
			if tag == nameOrID || tag == normalizeRef(nameOrID) {
				return img, nil
			}
		}
	}
	// Then try ID prefix match.
	for _, img := range all {
		if strings.HasPrefix(img.ID, nameOrID) || strings.HasPrefix(img.ShortID, nameOrID) {
			return img, nil
		}
	}
	return nil, ErrImageNotFound
}

// List returns all images in the local store.
func (s *Store) List() ([]*types.Image, error) {
	raw, err := s.db.List(storage.BucketImages, func() interface{} { return &types.Image{} })
	if err != nil {
		return nil, err
	}
	imgs := make([]*types.Image, 0, len(raw))
	for _, r := range raw {
		imgs = append(imgs, r.(*types.Image))
	}
	return imgs, nil
}

// Save writes an image record to the database. Called after a successful pull/build.
func (s *Store) Save(img *types.Image) error {
	if img.ID == "" {
		img.ID = idgen.NewID()
	}
	img.ShortID = idgen.ShortID(img.ID)
	return s.db.Put(storage.BucketImages, img.ID, img)
}

// Remove deletes an image from the database.
// It does NOT delete layer data from disk (layers may be shared).
func (s *Store) Remove(id string) error {
	img, err := s.Get(id)
	if err != nil {
		return err
	}
	return s.db.Delete(storage.BucketImages, img.ID)
}

// LayerDir returns the path where a layer's files are extracted.
func (s *Store) LayerDir(digest string) string {
	// Strip "sha256:" prefix for the directory name.
	clean := strings.TrimPrefix(digest, "sha256:")
	return filepath.Join(s.storageDir, "layers", clean)
}

// BlobPath returns the path for a compressed layer blob.
func (s *Store) BlobPath(digest string) string {
	clean := strings.TrimPrefix(digest, "sha256:")
	return filepath.Join(s.storageDir, "blobs", clean+".tar.gz")
}

// OverlayDir returns the directory used for a container's writable layer.
func (s *Store) OverlayDir(containerID string) string {
	return filepath.Join(s.storageDir, "overlay", containerID)
}

// WriteConfig serialises an image config JSON to the blobs directory and
// returns the path, for use when constructing new images during build.
func (s *Store) WriteConfig(cfg types.ImageConfig) (string, error) {
	data, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	id := idgen.NewID()
	path := filepath.Join(s.storageDir, "blobs", id+".json")
	if err := os.WriteFile(path, data, 0644); err != nil {
		return "", err
	}
	return path, nil
}

// normalizeRef turns "nginx" into "docker.io/library/nginx:latest", etc.
// This is a simplified version — a full implementation would follow the
// Docker reference grammar.
func normalizeRef(ref string) string {
	// Already has a tag or digest.
	if strings.Contains(ref, ":") || strings.Contains(ref, "@") {
		return ref
	}
	return ref + ":latest"
}
