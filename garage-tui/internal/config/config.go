// Package config loads cluster config files: the legacy one written by the
// Deno wizard (src/wizard/services/configLoader.ts), and the per-cluster
// files garage-tui's installer writes under ~/.garage-installer/clusters/
// (docs/plans/PHASE_3_GARAGE_INSTALLER.md §6.2). The legacy file is read-only to this
// package: see save.go.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Node mirrors one entry of GarageClusterFile.nodes in configLoader.ts.
// Everything after Host was added in Phase 3 and is optional: absent
// fields mean "behave exactly as for a Deno-wizard install" (the default
// SSH user from ~/.ssh/config, `docker` on the PATH, the default socket).
type Node struct {
	Name string `json:"name"`
	Host string `json:"host"`

	SSHUser    string `json:"sshUser,omitempty"`
	Platform   string `json:"platform,omitempty"`   // "linux" | "darwin"
	Arch       string `json:"arch,omitempty"`       // Docker naming: "amd64" | "arm64"
	DockerKind string `json:"dockerKind,omitempty"` // "system" | "rootless" | "colima"
	DockerBin  string `json:"dockerBin,omitempty"`
	DockerHost string `json:"dockerHost,omitempty"`
	Workdir    string `json:"workdir,omitempty"`
}

// Ports mirrors GarageClusterFile.cluster.ports.
type Ports struct {
	S3API int `json:"s3Api"`
	Admin int `json:"admin"`
	RPC   int `json:"rpc"`
	S3Web int `json:"s3Web"`
}

// Cluster mirrors GarageClusterFile.cluster. Extra fields present in the
// real on-disk file (capacityPerNode, dataDir, metaDir, workdir,
// installedAt) are captured too, even though Phase 1 doesn't use them, so
// round-tripping this struct never silently drops data a later phase (the
// eventual config editor, Phase 3) would need.
type Cluster struct {
	RPCSecret         string `json:"rpcSecret,omitempty"`
	AdminToken        string `json:"adminToken,omitempty"`
	MetricsToken      string `json:"metricsToken,omitempty"`
	CapacityPerNode   string `json:"capacityPerNode,omitempty"`
	DataDir           string `json:"dataDir,omitempty"`
	MetaDir           string `json:"metaDir,omitempty"`
	Workdir           string `json:"workdir,omitempty"`
	GarageVersion     string `json:"garageVersion,omitempty"`
	Region            string `json:"s3Region,omitempty"`
	ReplicationFactor int    `json:"replicationFactor,omitempty"`
	Ports             Ports  `json:"ports"`
}

// LegacyRegion is the S3 region of clusters whose file records none: the
// Deno wizard's and garage-tui's before --region existed.
const LegacyRegion = "garage"

// S3Region is the region S3 clients must sign with.
func (c Cluster) S3Region() string {
	if c.Region == "" {
		return LegacyRegion
	}
	return c.Region
}

// TLS records the HTTPS proxy garage-tui put in front of each node's S3 port.
type TLS struct {
	Port  int      `json:"port"`
	Names []string `json:"extraNames,omitempty"`
}

// GarageClusterFile mirrors configLoader.ts's GarageClusterFile interface.
type GarageClusterFile struct {
	ClusterName    string  `json:"clusterName,omitempty"`
	DeploymentType string  `json:"deploymentType,omitempty"` // "single" | "dual" | "triple"
	Nodes          []Node  `json:"nodes"`
	Cluster        Cluster `json:"cluster"`
	TLS            *TLS    `json:"tls,omitempty"`
	InstalledAt    string  `json:"installedAt,omitempty"`
	// AdoptedFrom is set on a cluster garage-tui didn't install, such as
	// "deno-wizard". Its files on the nodes aren't garage-tui's.
	AdoptedFrom string `json:"adoptedFrom,omitempty"`
}

// BaseDir returns ~/.garage-installer.
func BaseDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, ".garage-installer"), nil
}

// DefaultPath returns ~/.garage-installer/config.json, matching
// src/wizard/services/paths.ts's getConfigPath(). This is the legacy,
// Deno-wizard-owned file (legacy-node-1/legacy-node-2 today): Load reads it, Save
// refuses to write it.
func DefaultPath() (string, error) {
	base, err := BaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "config.json"), nil
}

// Load reads and parses the cluster config file at path. If path is empty,
// DefaultPath() is used.
func Load(path string) (*GarageClusterFile, error) {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return nil, err
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config %s: %w", path, err)
	}

	var cfg GarageClusterFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}

	if len(cfg.Nodes) == 0 {
		return nil, fmt.Errorf("config %s has no nodes", path)
	}

	return &cfg, nil
}
