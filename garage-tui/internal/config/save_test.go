package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// withHome points os.UserHomeDir (and so every path in this package) at a
// temp dir, so these tests can never touch the real ~/.garage-installer.
func withHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func sampleCluster(name string) *GarageClusterFile {
	return &GarageClusterFile{
		ClusterName:    name,
		DeploymentType: "single",
		Nodes:          []Node{{Name: name, Host: name, SSHUser: "garage", Platform: "linux", Arch: "amd64", DockerKind: "system"}},
		Cluster:        Cluster{RPCSecret: "00", AdminToken: "00", ReplicationFactor: 1},
	}
}

func TestSaveNew_WritesPrivateFileInClustersDir(t *testing.T) {
	home := withHome(t)
	path, err := SaveNew(sampleCluster("linux-node"))
	if err != nil {
		t.Fatalf("SaveNew: %v", err)
	}
	want := filepath.Join(home, ".garage-installer", "clusters", "linux-node.json")
	if path != want {
		t.Fatalf("path = %s, want %s", path, want)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, want 0700", di.Mode().Perm())
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load round trip: %v", err)
	}
	if got.ClusterName != "linux-node" || got.Nodes[0].SSHUser != "garage" || got.Nodes[0].DockerKind != "system" {
		t.Errorf("round trip lost fields: %+v", got)
	}
}

func TestSaveNew_RefusesExistingCluster(t *testing.T) {
	withHome(t)
	if _, err := SaveNew(sampleCluster("linux-node")); err != nil {
		t.Fatal(err)
	}
	path, _ := ClusterPath("linux-node")
	before, _ := os.ReadFile(path)

	second := sampleCluster("linux-node")
	second.Cluster.RPCSecret = "ff"
	_, err := SaveNew(second)
	if !errors.Is(err, ErrClusterExists) {
		t.Fatalf("err = %v, want ErrClusterExists", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("existing cluster file was modified")
	}
}

// The hard requirement from docs/plans/PHASE_3_GARAGE_INSTALLER.md §6.2: no write
// path in this package can touch the legacy config.json.
func TestWrites_NeverTouchLegacyConfig(t *testing.T) {
	home := withHome(t)
	base := filepath.Join(home, ".garage-installer")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(base, "config.json")
	original := []byte(realShapeFixture)
	if err := os.WriteFile(legacy, original, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := guardWritePath(legacy); err == nil {
		t.Error("guardWritePath accepted the legacy config.json")
	}
	for _, p := range []string{
		filepath.Join(base, "other.json"),
		filepath.Join(base, "clusters", "..", "config.json"),
		filepath.Join(base, "clusters", "sub", "x.json"),
		filepath.Join(base, "clusters", "Bad_Name.json"),
		filepath.Join(base, "clusters", "x.txt"),
		"/tmp/x.json",
	} {
		if err := guardWritePath(p); err == nil {
			t.Errorf("guardWritePath accepted %s", p)
		}
	}

	// A symlink in clusters/ pointing at the legacy file must not be written through.
	clusters := filepath.Join(base, "clusters")
	if err := os.MkdirAll(clusters, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(legacy, filepath.Join(clusters, "sneaky.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(sampleCluster("sneaky")); err == nil {
		t.Error("Update wrote through a symlink")
	}
	if _, err := SaveNew(sampleCluster("sneaky")); err == nil {
		t.Error("SaveNew wrote through a symlink")
	}
	if _, err := RenameUninstalled("sneaky", "x"); err == nil {
		t.Error("RenameUninstalled moved a symlink")
	}

	got, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatal("legacy config.json was modified")
	}
	fi, _ := os.Stat(legacy)
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("legacy config.json mode changed to %v", fi.Mode().Perm())
	}
}

func TestUpdate_RequiresExistingFile(t *testing.T) {
	withHome(t)
	if _, err := Update(sampleCluster("linux-node")); err == nil {
		t.Fatal("Update created a file that didn't exist")
	}
	if _, err := SaveNew(sampleCluster("linux-node")); err != nil {
		t.Fatal(err)
	}
	c := sampleCluster("linux-node")
	c.Nodes[0].Workdir = "/home/garage/garage"
	path, err := Update(c)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, _ := Load(path)
	if got.Nodes[0].Workdir != "/home/garage/garage" {
		t.Errorf("update not persisted: %+v", got.Nodes[0])
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode after update = %v", fi.Mode().Perm())
	}
}

func TestRenameUninstalled_KeepsFile(t *testing.T) {
	withHome(t)
	path, _ := SaveNew(sampleCluster("linux-node"))
	dest, err := RenameUninstalled("linux-node", "2026-12-07")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("original still present")
	}
	if _, err := os.Stat(dest); err != nil {
		t.Errorf("renamed file missing: %v", err)
	}
}

func TestValidateClusterName(t *testing.T) {
	for _, ok := range []string{"linux-node", "mac-node", "a", "mac-node-1"} {
		if err := ValidateClusterName(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-x", "Linux node", "a_b", "a.b", "../x", "config"[:0]} {
		if err := ValidateClusterName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestLoad_LegacyShapeStillLoads(t *testing.T) {
	path := writeTempConfig(t, realShapeFixture)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClusterName != "" || cfg.Nodes[0].DockerBin != "" || cfg.Nodes[0].SSHUser != "" {
		t.Errorf("new fields should be empty for a legacy file: %+v", cfg)
	}
}

// Cluster files without s3Region (the Deno wizard's, and garage-tui's
// before --region) were all installed with region "garage".
func TestClusterS3Region(t *testing.T) {
	if got := (Cluster{}).S3Region(); got != "garage" {
		t.Errorf("no region recorded: got %q, want garage", got)
	}
	if got := (Cluster{Region: "us-east-1"}).S3Region(); got != "us-east-1" {
		t.Errorf("got %q, want us-east-1", got)
	}
}
