package network

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/wingocker/wingocker/internal/idgen"
	"github.com/wingocker/wingocker/pkg/storage"
	"github.com/wingocker/wingocker/pkg/types"
)

const (
	DefaultNetworkName   = "wingocker0"
	DefaultSubnet        = "172.20.0.0/16"
	DefaultGateway       = "172.20.0.1"
	DefaultNetworkDriver = "bridge"
)

var ErrNotFound = errors.New("network: not found")

type Manager struct {
	mu       sync.RWMutex
	networks map[string]*types.Network

	db  *storage.Store
	log *logrus.Logger
}

func NewManager(db *storage.Store, log *logrus.Logger) (*Manager, error) {
	m := &Manager{
		networks: make(map[string]*types.Network),
		db:       db,
		log:      log,
	}
	if err := m.loadFromDB(); err != nil {
		return nil, err
	}
	m.ensureDefaultNetwork()
	return m, nil
}

func (m *Manager) CreateNetwork(name, driver, subnet, gateway string, labels map[string]string) (*types.Network, error) {
	if _, err := m.Get(name); err == nil {
		return nil, fmt.Errorf("network %q already exists", name)
	}
	if subnet == "" {
		subnet = DefaultSubnet
	}
	if gateway == "" {
		gateway = DefaultGateway
	}
	if driver == "" {
		driver = DefaultNetworkDriver
	}

	n := &types.Network{
		ID:      idgen.NewID(),
		Name:    name,
		Driver:  driver,
		Subnet:  subnet,
		Gateway: gateway,
		Labels:  labels,
	}

	if err := m.db.Put(storage.BucketNetworks, n.ID, n); err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.networks[n.ID] = n
	m.mu.Unlock()

	m.log.WithFields(logrus.Fields{"name": name, "subnet": subnet}).Info("network created")
	return n, nil
}

func (m *Manager) RemoveNetwork(idOrName string) error {
	n, err := m.Get(idOrName)
	if err != nil {
		return err
	}
	m.db.Delete(storage.BucketNetworks, n.ID)
	m.mu.Lock()
	delete(m.networks, n.ID)
	m.mu.Unlock()
	return nil
}

func (m *Manager) Get(idOrName string) (*types.Network, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, n := range m.networks {
		if n.ID == idOrName || n.Name == idOrName ||
			(len(idOrName) >= 3 && len(n.ID) >= len(idOrName) && n.ID[:len(idOrName)] == idOrName) {
			return n, nil
		}
	}
	return nil, ErrNotFound
}

func (m *Manager) List() []*types.Network {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]*types.Network, 0, len(m.networks))
	for _, n := range m.networks {
		result = append(result, n)
	}
	return result
}

func (m *Manager) ensureDefaultNetwork() {
	if _, err := m.Get(DefaultNetworkName); err == nil {
		return
	}
	n := &types.Network{
		ID:        idgen.NewID(),
		Name:      DefaultNetworkName,
		Driver:    DefaultNetworkDriver,
		Subnet:    DefaultSubnet,
		Gateway:   DefaultGateway,
		CreatedAt: time.Now(),
	}
	m.db.Put(storage.BucketNetworks, n.ID, n)
	m.mu.Lock()
	m.networks[n.ID] = n
	m.mu.Unlock()
	m.log.WithField("subnet", DefaultSubnet).Info("default network created")
}

func (m *Manager) loadFromDB() error {
	raw, err := m.db.List(storage.BucketNetworks, func() interface{} { return &types.Network{} })
	if err != nil {
		return err
	}
	for _, r := range raw {
		n := r.(*types.Network)
		m.networks[n.ID] = n
	}
	return nil
}
