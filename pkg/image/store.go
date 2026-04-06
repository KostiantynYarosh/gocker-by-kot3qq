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

var ErrImageNotFound = errors.New("image: not found")

type Store struct {
	storageDir string
	db         *storage.Store
}

func NewStore(storageDir string, db *storage.Store) (*Store, error) {
	dirs := []string{
		storageDir,
		filepath.Join(storageDir, "layers"),
		filepath.Join(storageDir, "blobs"),
		filepath.Join(storageDir, "overlay"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return nil, fmt.Errorf("image store: mkdir %s: %w", d, err)
		}
	}
	return &Store{storageDir: storageDir, db: db}, nil
}

func (s *Store) Get(nameOrID string) (*types.Image, error) {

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

	for _, img := range all {
		if strings.HasPrefix(img.ID, nameOrID) || strings.HasPrefix(img.ShortID, nameOrID) {
			return img, nil
		}
	}
	return nil, ErrImageNotFound
}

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

func (s *Store) Save(img *types.Image) error {
	if img.ID == "" {
		img.ID = idgen.NewID()
	}
	img.ShortID = idgen.ShortID(img.ID)
	return s.db.Put(storage.BucketImages, img.ID, img)
}

func (s *Store) Remove(id string) error {
	img, err := s.Get(id)
	if err != nil {
		return err
	}
	return s.db.Delete(storage.BucketImages, img.ID)
}

func (s *Store) LayerDir(digest string) string {

	clean := strings.TrimPrefix(digest, "sha256:")
	return filepath.Join(s.storageDir, "layers", clean)
}

func (s *Store) BlobPath(digest string) string {
	clean := strings.TrimPrefix(digest, "sha256:")
	return filepath.Join(s.storageDir, "blobs", clean+".tar.gz")
}

func (s *Store) OverlayDir(containerID string) string {
	return filepath.Join(s.storageDir, "overlay", containerID)
}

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

func normalizeRef(ref string) string {

	if strings.Contains(ref, ":") || strings.Contains(ref, "@") {
		return ref
	}
	return ref + ":latest"
}
