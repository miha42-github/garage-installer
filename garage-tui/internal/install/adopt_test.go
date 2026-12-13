package install

import (
	"strings"
	"testing"

	"garage-tui/internal/config"
)

func wizardNodes() (*config.GarageClusterFile, []AdoptNode) {
	old := &config.GarageClusterFile{
		Nodes:   []config.Node{{Name: "node1", Host: "legacy-node-1"}, {Name: "node2", Host: "legacy-node-2"}},
		Cluster: config.Cluster{RPCSecret: "rpc-test", AdminToken: "admin-test", Workdir: "$HOME/storage/garage", GarageVersion: "v2.0.0"},
	}
	toml := "replication_factor = 2\nrpc_secret = \"rpc-test\"\n[s3_api]\ns3_region = \"garage\"\n[admin]\nadmin_token = \"admin-test\"\n"
	compose := "services:\n  garage:\n    image: " + Image + ":v2.1.0\n"
	var nodes []AdoptNode
	for _, h := range []string{"legacy-node-1", "legacy-node-2"} {
		nodes = append(nodes, AdoptNode{Toml: toml, Compose: compose, Node: config.Node{Host: h, SSHUser: "svc", Workdir: "/home/svc/storage/garage"}})
	}
	return old, nodes
}

func TestAdoptedFile(t *testing.T) {
	old, nodes := wizardNodes()
	got, err := AdoptedFile("lab", old, nodes)
	if err != nil {
		t.Fatal(err)
	}
	c := got.Cluster
	if got.AdoptedFrom != AdoptedFromWizard || got.DeploymentType != "dual" || got.Nodes[1].Name != "legacy-node-2" ||
		c.GarageVersion != "v2.1.0" || c.Region != "garage" || c.ReplicationFactor != 2 || c.Workdir != "/home/svc/storage/garage" || c.RPCSecret != "rpc-test" {
		t.Errorf("file: %+v", got)
	}
	if old.Cluster.GarageVersion != "v2.0.0" || old.Nodes[0].Name != "node1" {
		t.Error("the wizard's config was modified")
	}
	if StaleSecrets(old, got) {
		t.Error("matching secrets reported as stale")
	}
	// A wizard file left over from an earlier install doesn't win.
	old.Cluster.RPCSecret, old.Cluster.AdminToken = "old-rpc", "old-admin"
	got, err = AdoptedFile("lab", old, nodes)
	if err != nil || got.Cluster.RPCSecret != "rpc-test" || got.Cluster.AdminToken != "admin-test" || !StaleSecrets(old, got) {
		t.Errorf("stale wizard file: %v %+v", err, got)
	}
}

func TestAdoptedFileRefusesDisagreement(t *testing.T) {
	for want, change := range map[string]func([]AdoptNode){
		"secrets differ": func(n []AdoptNode) { n[1].Toml = strings.Replace(n[1].Toml, "rpc-test", "other", 1) },
		"no rpc_secret":  func(n []AdoptNode) { n[0].Toml = strings.Replace(n[0].Toml, "rpc-test", "", 1) },
		"differs from":   func(n []AdoptNode) { n[1].Compose = strings.Replace(n[1].Compose, "v2.1.0", "v2.6.0", 1) },
		"no " + Image:    func(n []AdoptNode) { n[0].Compose = "services: {}\n" },
	} {
		old, nodes := wizardNodes()
		change(nodes)
		_, err := AdoptedFile("lab", old, nodes)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		} else if strings.Contains(err.Error(), "-test") {
			t.Errorf("a secret is in the error: %v", err)
		}
	}
}
