package config

import (
	"os"
	"path/filepath"
	"testing"
)

const realShapeFixture = `{
  "nodes": [
    { "name": "node1", "host": "legacy-node-1" },
    { "name": "node2", "host": "legacy-node-2" }
  ],
  "cluster": {
    "rpcSecret": "0000000000000000000000000000000000000000000000000000000000000001",
    "adminToken": "0000000000000000000000000000000000000000000000000000000000000002",
    "capacityPerNode": "10G",
    "dataDir": "$HOME/storage/garage/data",
    "metaDir": "$HOME/storage/garage/meta",
    "workdir": "$HOME/storage/garage",
    "garageVersion": "v2.1.0",
    "replicationFactor": 2,
    "ports": { "s3Api": 3900, "rpc": 3901, "s3Web": 3902, "admin": 3903 }
  },
  "installedAt": "2026-01-03T19:01:32.809Z"
}`

func writeTempConfig(t *testing.T, contents string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("writing temp config: %v", err)
	}
	return path
}

func TestLoad_RealShape(t *testing.T) {
	path := writeTempConfig(t, realShapeFixture)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if len(cfg.Nodes) != 2 {
		t.Fatalf("len(Nodes) = %d, want 2", len(cfg.Nodes))
	}
	if cfg.Nodes[0].Name != "node1" || cfg.Nodes[0].Host != "legacy-node-1" {
		t.Errorf("Nodes[0] = %+v, want {node1 legacy-node-1}", cfg.Nodes[0])
	}
	if cfg.Nodes[1].Name != "node2" || cfg.Nodes[1].Host != "legacy-node-2" {
		t.Errorf("Nodes[1] = %+v, want {node2 legacy-node-2}", cfg.Nodes[1])
	}
	if cfg.Cluster.ReplicationFactor != 2 {
		t.Errorf("ReplicationFactor = %d, want 2", cfg.Cluster.ReplicationFactor)
	}
	if cfg.Cluster.Ports.Admin != 3903 {
		t.Errorf("Ports.Admin = %d, want 3903", cfg.Cluster.Ports.Admin)
	}
	if cfg.Cluster.AdminToken == "" {
		t.Error("AdminToken is empty, want non-empty")
	}
}

func TestLoad_MissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "does-not-exist.json"))
	if err == nil {
		t.Fatal("Load() error = nil, want non-nil for missing file")
	}
}

func TestLoad_MalformedJSON(t *testing.T) {
	path := writeTempConfig(t, "{not valid json")
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() error = nil, want non-nil for malformed JSON")
	}
}

func TestLoad_NoNodes(t *testing.T) {
	path := writeTempConfig(t, `{"nodes": [], "cluster": {"ports": {}}}`)
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() error = nil, want non-nil when nodes list is empty")
	}
}

func TestDefaultPath(t *testing.T) {
	path, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath() error = %v", err)
	}
	if filepath.Base(path) != "config.json" {
		t.Errorf("DefaultPath() = %q, want basename config.json", path)
	}
	if filepath.Base(filepath.Dir(path)) != ".garage-installer" {
		t.Errorf("DefaultPath() = %q, want parent dir .garage-installer", path)
	}
}
