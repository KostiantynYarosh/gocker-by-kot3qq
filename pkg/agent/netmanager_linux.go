//go:build linux

package agent

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/sirupsen/logrus"
)

const (
	defaultNetID      = "wingocker0"
	defaultNetName    = "wingocker0"
	defaultNetSubnet  = "172.20.0.0/16"
	defaultNetGateway = "172.20.0.1"
)

type netRecord struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Subnet    string            `json:"subnet"`
	Gateway   string            `json:"gateway"`
	Allocs    map[string]string `json:"allocs"`
	Hostnames map[string]string `json:"hostnames"`
}

type PeerInfo struct {
	IP       string
	Hostname string
}

type NetManager struct {
	mu      sync.Mutex
	nets    map[string]*netRecord
	dataDir string
	log     *logrus.Logger
}

func NewNetManager(dataDir string, log *logrus.Logger) (*NetManager, error) {
	if err := os.MkdirAll(filepath.Join(dataDir, "networks"), 0755); err != nil {
		return nil, fmt.Errorf("netmanager: mkdir: %w", err)
	}
	m := &NetManager{
		nets:    make(map[string]*netRecord),
		dataDir: dataDir,
		log:     log,
	}
	m.loadAll()

	for _, rec := range m.nets {
		if err := m.ensureBridge(rec); err != nil {
			log.WithError(err).Warnf("netmanager: recreate bridge %s", rec.Name)
		}
	}

	if _, ok := m.nets[defaultNetID]; !ok {
		if err := m.Create(defaultNetID, defaultNetName, defaultNetSubnet, defaultNetGateway); err != nil {
			log.WithError(err).Warn("netmanager: create default bridge")
		}
	}

	return m, nil
}

func (m *NetManager) Create(id, name, subnet, gateway string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.nets[id]; ok {
		return nil
	}

	rec := &netRecord{
		ID:      id,
		Name:    name,
		Subnet:  subnet,
		Gateway: gateway,
		Allocs:  make(map[string]string),
	}
	if err := m.ensureBridge(rec); err != nil {
		return err
	}
	m.nets[id] = rec
	return m.save(rec)
}

func (m *NetManager) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rec, ok := m.nets[id]
	if !ok {
		return nil
	}

	brName := bridgeName(id)
	exec.Command("iptables", "-t", "nat", "-D", "POSTROUTING",
		"-s", rec.Subnet, "!", "-o", brName, "-j", "MASQUERADE").Run()
	exec.Command("ip", "link", "set", brName, "down").Run()
	exec.Command("ip", "link", "del", brName).Run()

	os.Remove(m.netPath(id))
	delete(m.nets, id)
	return nil
}

func (m *NetManager) GetByName(name string) *netRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range m.nets {
		if rec.Name == name || rec.ID == name {
			return rec
		}
	}
	return nil
}

func (m *NetManager) GetPeers(networkID, excludeID string) []PeerInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.nets[networkID]
	if !ok {
		return nil
	}
	out := make([]PeerInfo, 0, len(rec.Allocs))
	for cid, ip := range rec.Allocs {
		if cid == excludeID {
			continue
		}
		hostname := rec.Hostnames[cid]
		if hostname == "" {
			hostname = cid[:12]
		}
		out = append(out, PeerInfo{IP: ip, Hostname: hostname})
	}
	return out
}

func (m *NetManager) SetupContainerNetwork(containerID, networkID, hostname string) (ip, netnsPath string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rec, ok := m.nets[networkID]
	if !ok {
		return "", "", fmt.Errorf("netmanager: network %s not found", networkID)
	}

	ip, err = allocateIP(rec)
	if err != nil {
		return "", "", err
	}

	brName := bridgeName(networkID)
	vethHost := "veth" + containerID[:8]
	netnsName := containerID
	netnsPath = "/var/run/netns/" + netnsName

	if err := os.MkdirAll("/var/run/netns", 0755); err != nil {
		return "", "", fmt.Errorf("netmanager: mkdir netns: %w", err)
	}

	if out, e := exec.Command("ip", "netns", "add", netnsName).CombinedOutput(); e != nil {
		return "", "", fmt.Errorf("netmanager: ip netns add: %w\n%s", e, out)
	}

	if out, e := exec.Command("ip", "link", "add", vethHost,
		"type", "veth", "peer", "name", "ceth0",
		"netns", netnsName).CombinedOutput(); e != nil {
		exec.Command("ip", "netns", "del", netnsName).Run()
		return "", "", fmt.Errorf("netmanager: ip link add veth: %w\n%s", e, out)
	}

	if out, e := exec.Command("ip", "link", "set", vethHost, "master", brName).CombinedOutput(); e != nil {
		exec.Command("ip", "link", "del", vethHost).Run()
		exec.Command("ip", "netns", "del", netnsName).Run()
		return "", "", fmt.Errorf("netmanager: set master: %w\n%s", e, out)
	}
	exec.Command("ip", "link", "set", vethHost, "up").Run()

	_, ipnet, _ := net.ParseCIDR(rec.Subnet)
	prefixLen, _ := ipnet.Mask.Size()
	cidr := fmt.Sprintf("%s/%d", ip, prefixLen)

	nsExec := func(args ...string) {
		a := append([]string{"netns", "exec", netnsName}, args...)
		exec.Command("ip", a...).Run()
	}
	nsExec("ip", "addr", "add", cidr, "dev", "ceth0")
	nsExec("ip", "link", "set", "ceth0", "up")
	nsExec("ip", "link", "set", "lo", "up")
	nsExec("ip", "route", "add", "default", "via", rec.Gateway)

	rec.Allocs[containerID] = ip
	if rec.Hostnames == nil {
		rec.Hostnames = make(map[string]string)
	}
	rec.Hostnames[containerID] = hostname
	m.save(rec)
	return ip, netnsPath, nil
}

func (m *NetManager) TeardownContainerNetwork(containerID, networkID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	vethHost := "veth" + containerID[:8]
	exec.Command("ip", "link", "del", vethHost).Run()
	exec.Command("ip", "netns", "del", containerID).Run()

	if rec, ok := m.nets[networkID]; ok {
		delete(rec.Allocs, containerID)
		delete(rec.Hostnames, containerID)
		m.save(rec)
	}
	return nil
}

func (m *NetManager) ensureBridge(rec *netRecord) error {
	brName := bridgeName(rec.ID)

	exec.Command("ip", "link", "add", brName, "type", "bridge").Run()

	exec.Command("ip", "addr", "flush", "dev", brName).Run()
	_, ipnet, err := net.ParseCIDR(rec.Subnet)
	if err != nil {
		return fmt.Errorf("netmanager: bad subnet %q: %w", rec.Subnet, err)
	}
	prefixLen, _ := ipnet.Mask.Size()
	gatewayCIDR := fmt.Sprintf("%s/%d", rec.Gateway, prefixLen)
	exec.Command("ip", "addr", "add", gatewayCIDR, "dev", brName).Run()
	exec.Command("ip", "link", "set", brName, "up").Run()

	os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0644)

	check := exec.Command("iptables", "-t", "nat", "-C", "POSTROUTING",
		"-s", rec.Subnet, "!", "-o", brName, "-j", "MASQUERADE")
	if check.Run() != nil {
		exec.Command("iptables", "-t", "nat", "-A", "POSTROUTING",
			"-s", rec.Subnet, "!", "-o", brName, "-j", "MASQUERADE").Run()
	}

	m.log.WithFields(logrus.Fields{"bridge": brName, "subnet": rec.Subnet}).
		Info("netmanager: bridge ready")
	return nil
}

func (m *NetManager) save(rec *netRecord) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return os.WriteFile(m.netPath(rec.ID), data, 0644)
}

func (m *NetManager) loadAll() {
	dir := filepath.Join(m.dataDir, "networks")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var rec netRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			continue
		}
		if rec.Allocs == nil {
			rec.Allocs = make(map[string]string)
		}
		if rec.Hostnames == nil {
			rec.Hostnames = make(map[string]string)
		}
		m.nets[rec.ID] = &rec
	}
}

func (m *NetManager) netPath(id string) string {
	return filepath.Join(m.dataDir, "networks", id+".json")
}

func bridgeName(networkID string) string {
	if len(networkID) > 12 {
		return "br-" + networkID[:12]
	}
	return "br-" + networkID
}

func allocateIP(rec *netRecord) (string, error) {
	_, ipnet, err := net.ParseCIDR(rec.Subnet)
	if err != nil {
		return "", fmt.Errorf("netmanager: parse subnet: %w", err)
	}

	used := make(map[string]bool)
	used[rec.Gateway] = true
	for _, ip := range rec.Allocs {
		used[ip] = true
	}

	ip := cloneIP(ipnet.IP)
	incIP(ip)
	incIP(ip)

	for ipnet.Contains(ip) {
		if !used[ip.String()] {
			return ip.String(), nil
		}
		incIP(ip)
	}
	return "", fmt.Errorf("netmanager: no IPs available in %s", rec.Subnet)
}

func cloneIP(ip net.IP) net.IP {
	clone := make(net.IP, len(ip))
	copy(clone, ip)
	return clone
}

func incIP(ip net.IP) {
	for i := len(ip) - 1; i >= 0; i-- {
		ip[i]++
		if ip[i] != 0 {
			break
		}
	}
}
