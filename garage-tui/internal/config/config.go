// Package config loads the cluster config file written by the Deno wizard
// (src/wizard/services/configLoader.ts). This package only reads it — no
// writer in Phase 1 (see PHASE_1_GARAGE_INSTALLER.md §2, deferred to Phase 3).
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Node mirrors one entry of GarageClusterFile.nodes in configLoader.ts.
type Node struct {
	Name string `json:"name"`
	Host string `json:"host"`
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
	CapacityPerNode   string `json:"capacityPerNode,omitempty"`
	DataDir           string `json:"dataDir,omitempty"`
	MetaDir           string `json:"metaDir,omitempty"`
	Workdir           string `json:"workdir,omitempty"`
	GarageVersion     string `json:"garageVersion,omitempty"`
	ReplicationFactor int    `json:"replicationFactor,omitempty"`
	Ports             Ports  `json:"ports"`
}

// GarageClusterFile mirrors configLoader.ts's GarageClusterFile interface.
type GarageClusterFile struct {
	Nodes       []Node  `json:"nodes"`
	Cluster     Cluster `json:"cluster"`
	InstalledAt string  `json:"installedAt,omitempty"`
}

// DefaultPath returns ~/.garage-installer/config.json, matching
// src/wizard/services/paths.ts's getConfigPath().
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, ".garage-installer", "config.json"), nil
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
