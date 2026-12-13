package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"garage-tui/internal/config"
)

// State is the resumable checkpoint for one install (§7). It holds the
// generated secrets, because once garage.toml is on the node those are
// the cluster's secrets: losing them mid-install would strand the node.
// Mode 0600, in ~/.garage-installer/state/, removed once the cluster file
// has been written.
type State struct {
	Settings      Settings        `json:"settings"`
	Facts         Facts           `json:"facts"`
	Secrets       Secrets         `json:"secrets"`
	RPCPublicAddr string          `json:"rpcPublicAddr"`
	NodeID        string          `json:"nodeId,omitempty"`
	Done          map[string]bool `json:"done"`
	StartedAt     time.Time       `json:"startedAt"`
	ClusterFile   string          `json:"clusterFile,omitempty"`
	// Peers are the other nodes of a multi-node install. Settings, Facts,
	// RPCPublicAddr and NodeID above describe the first node.
	Peers []PeerState `json:"peers,omitempty"`
}

// PeerState is one further node of the install.
type PeerState struct {
	Host          string `json:"host"`
	SSHUser       string `json:"sshUser"`
	Facts         Facts  `json:"facts"`
	RPCPublicAddr string `json:"rpcPublicAddr"`
	NodeID        string `json:"nodeId,omitempty"`
}

// MaxNodes is the largest cluster the installer builds so far.
const MaxNodes = 2

// CheckHosts refuses a node list the installer can't build.
func CheckHosts(hosts []string) error {
	if len(hosts) == 0 {
		return errors.New("no node given")
	}
	if len(hosts) > MaxNodes {
		return fmt.Errorf("installing %d nodes isn't built yet; %d at most", len(hosts), MaxNodes)
	}
	seen := map[string]bool{}
	for _, h := range hosts {
		k := strings.ToLower(strings.TrimSpace(h))
		if k == "" {
			return errors.New("a node has no host")
		}
		if seen[k] {
			return fmt.Errorf("%s is listed twice; a cluster needs separate machines", h)
		}
		seen[k] = true
	}
	return nil
}

// Hosts lists every node of the install, the first one first.
func (s *State) Hosts() []string {
	h := []string{s.Settings.Host}
	for _, p := range s.Peers {
		h = append(h, p.Host)
	}
	return h
}

// SameNodes reports whether an unfinished install targets these nodes.
func (s *State) SameNodes(user string, hosts []string) bool {
	return s.Settings.SSHUser == user && slices.EqualFunc(s.Hosts(), hosts, strings.EqualFold)
}

// AddPeer records another node of a new install.
func (s *State) AddPeer(host, user string, f *Facts, rpcPublicIP string) {
	s.Peers = append(s.Peers, PeerState{Host: host, SSHUser: user, Facts: *f, RPCPublicAddr: net.JoinHostPort(rpcPublicIP, fmt.Sprint(Ports.RPC))})
}

// StatePath returns ~/.garage-installer/state/<cluster>.install.json.
func StatePath(cluster string) (string, error) {
	if err := config.ValidateClusterName(cluster); err != nil {
		return "", err
	}
	base, err := config.BaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "state", cluster+".install.json"), nil
}

// LoadState returns the saved state for cluster, or (nil, nil) if there
// is none.
func LoadState(cluster string) (*State, error) {
	p, err := StatePath(cluster)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", p, err)
	}
	if s.Done == nil {
		s.Done = map[string]bool{}
	}
	return &s, nil
}

// Save writes the state atomically with mode 0600.
func (s *State) Save() error {
	p, err := StatePath(s.Settings.ClusterName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// Remove deletes the state file. Called only after the cluster file (which
// holds the same secrets) has been written.
func (s *State) Remove() error {
	p, err := StatePath(s.Settings.ClusterName)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
