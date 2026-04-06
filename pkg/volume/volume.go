package volume

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/wingocker/wingocker/pkg/storage"
	"github.com/wingocker/wingocker/pkg/types"
)

var ErrNotFound = errors.New("volume: not found")

type Manager struct {
	volumesDir string
	db         *storage.Store
	log        *logrus.Logger
}

func NewManager(dataDir string, db *storage.Store, log *logrus.Logger) (*Manager, error) {
	dir := filepath.Join(dataDir, "volumes")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("volume: mkdir %s: %w", dir, err)
	}
	return &Manager{volumesDir: dir, db: db, log: log}, nil
}

func (m *Manager) Create(name string, labels map[string]string) (*types.Volume, error) {
	if _, err := m.Get(name); err == nil {
		return nil, fmt.Errorf("volume: %q already exists", name)
	}

	mountPoint := filepath.Join(m.volumesDir, name, "_data")
	if err := os.MkdirAll(mountPoint, 0755); err != nil {
		return nil, fmt.Errorf("volume: mkdir %s: %w", mountPoint, err)
	}

	v := &types.Volume{
		Name:       name,
		Driver:     "local",
		MountPoint: mountPoint,
		Labels:     labels,
		CreatedAt:  time.Now(),
	}

	if err := m.db.Put(storage.BucketVolumes, name, v); err != nil {
		return nil, err
	}

	m.log.WithField("name", name).Info("volume created")
	return v, nil
}

func (m *Manager) Get(name string) (*types.Volume, error) {
	var v types.Volume
	err := m.db.Get(storage.BucketVolumes, name, &v)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, ErrNotFound
	}
	return &v, err
}

func (m *Manager) List() ([]*types.Volume, error) {
	raw, err := m.db.List(storage.BucketVolumes, func() interface{} { return &types.Volume{} })
	if err != nil {
		return nil, err
	}
	vols := make([]*types.Volume, 0, len(raw))
	for _, r := range raw {
		vols = append(vols, r.(*types.Volume))
	}
	return vols, nil
}

func (m *Manager) Remove(name string, force bool) error {
	v, err := m.Get(name)
	if err != nil {
		return err
	}

	if !force {

		entries, err := os.ReadDir(v.MountPoint)
		if err == nil && len(entries) > 0 {
			return fmt.Errorf("volume: %q is not empty; use force=true", name)
		}
	}

	if err := os.RemoveAll(filepath.Join(m.volumesDir, name)); err != nil {
		return fmt.Errorf("volume: remove dir: %w", err)
	}

	return m.db.Delete(storage.BucketVolumes, name)
}

func (m *Manager) ResolveMount(spec string) (types.Mount, error) {
	parts := splitMountSpec(spec)
	switch len(parts) {
	case 1:

		name := fmt.Sprintf("anon-%d", time.Now().UnixNano())
		v, err := m.Create(name, nil)
		if err != nil {
			return types.Mount{}, err
		}
		return types.Mount{
			Source:      v.MountPoint,
			Destination: parts[0],
			Type:        "volume",
		}, nil

	case 2:
		src, dst := parts[0], parts[1]
		readOnly := false
		if strings.HasSuffix(dst, ":ro") {
			dst = strings.TrimSuffix(dst, ":ro")
			readOnly = true
		}

		if isAbsPath(src) {
			return types.Mount{
				Source:      src,
				Destination: dst,
				ReadOnly:    readOnly,
				Type:        "bind",
			}, nil
		}

		v, err := m.Get(src)
		if err != nil {

			v, err = m.Create(src, nil)
			if err != nil {
				return types.Mount{}, err
			}
		}
		return types.Mount{
			Source:      v.MountPoint,
			Destination: dst,
			ReadOnly:    readOnly,
			Type:        "volume",
		}, nil

	default:
		return types.Mount{}, fmt.Errorf("volume: invalid mount spec %q", spec)
	}
}

func splitMountSpec(spec string) []string {

	var parts []string
	start := 0
	for i := 0; i < len(spec); i++ {
		if spec[i] == ':' {

			if i == 1 && i+1 < len(spec) && (spec[i+1] == '\\' || spec[i+1] == '/') {
				continue
			}
			parts = append(parts, spec[start:i])
			start = i + 1
		}
	}
	parts = append(parts, spec[start:])
	return parts
}

func isAbsPath(s string) bool {
	if len(s) == 0 {
		return false
	}
	if s[0] == '/' || s[0] == '\\' {
		return true
	}

	if len(s) >= 3 && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		return true
	}
	return false
}
