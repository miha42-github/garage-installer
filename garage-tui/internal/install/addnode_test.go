package install

import (
	"context"
	"io"
	"strings"
	"testing"

	"garage-tui/internal/config"
)

func singleToml() string {
	return GarageToml(TomlInput{ReplicationFactor: 1, RPCPublicAddr: "192.0.2.1:3901", Secrets: fakeSecrets, Region: "us-east-1"})
}

func TestParseNodeToml(t *testing.T) {
	c, err := ParseNodeToml(singleToml())
	if err != nil {
		t.Fatal(err)
	}
	if c != (NodeConfigText{ReplicationFactor: 1, RPCPublicAddr: "192.0.2.1:3901", Region: "us-east-1"}) {
		t.Errorf("got %+v", c)
	}
	for name, bad := range map[string]string{
		"not ours":   strings.ReplaceAll(singleToml(), generatedMarker, "written by hand"),
		"two RFs":    singleToml() + "replication_factor = 3\n",
		"no secret":  strings.Replace(singleToml(), "rpc_secret", "other", 1),
		"no address": strings.Replace(singleToml(), "rpc_public_addr", "other", 1),
	} {
		if _, err := ParseNodeToml(bad); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), fakeSecrets.RPCSecret) {
			t.Errorf("%s: the error quotes the secret", name)
		}
	}
}

// Both nodes' files come from the running node's, so hand edits survive and
// only what must differ does.
func TestDerivedTomls(t *testing.T) {
	old := strings.Replace(singleToml(), "compression_level = 2", "compression_level = 9", 1)

	gotOld := SetReplicationFactor(old, 2)
	if want := strings.Replace(old, "replication_factor = 1", "replication_factor = 2", 1); gotOld != want {
		t.Errorf("running node: more than replication_factor changed:\n%s", gotOld)
	}

	got := NewNodeToml(old, 2, "192.0.2.2:3901", "abc123@192.0.2.1:3901")
	for _, want := range []string{"replication_factor = 2", `rpc_public_addr = "192.0.2.2:3901"`, "bootstrap_peers = [\n  \"abc123@192.0.2.1:3901\"\n]",
		"compression_level = 9", `s3_region = "us-east-1"`, fakeSecrets.RPCSecret, fakeSecrets.AdminToken} {
		if !strings.Contains(got, want) {
			t.Errorf("new node's garage.toml lacks %q:\n%s", want, got)
		}
	}
	// Deriving again changes nothing more (a resumed run rewrites the files).
	if again := NewNodeToml(got, 2, "192.0.2.2:3901", "abc123@192.0.2.1:3901"); again != got {
		t.Errorf("not idempotent:\n%s", again)
	}
}

func TestComposeVersion(t *testing.T) {
	c := Compose(ComposeInput{GarageVersion: "v2.6.0", DockerKind: "colima", UID: 502, GID: 20, Hostname: "mac-node-1"})
	if v, err := ComposeVersion(c); err != nil || v != "v2.6.0" {
		t.Errorf("ComposeVersion = %q, %v", v, err)
	}
	if _, err := ComposeVersion("services: {}"); err == nil {
		t.Error("a compose file that isn't ours was accepted")
	}
}

// The shape of `garage stats` in v2.6.0, as read from a live node.
const statsSample = `==== NODE [0000000000000000] ====
Node ID:                0000000000000000
Hostname:               mac-node-1
Garage version:         v2.6.0

Table stats:
  Table                  Items  MklItems  MklTodo  InsQueue  GcTodo
  admin_token            0      0         0        0         0
  bucket_v2              4      5         0        0         0
  bucket_alias           4      5         0        0         0
  key                    2      3         0        0         0
  object                 7      8         0        0         0
  bucket_object_counter  1      1         0        0         1
  multipart_upload       0      0         0        0         0
  bucket_mpu_counter     1      1         0        0         1
  version                3      3         0        0         0
  block_ref              3      3         0        0         0

Block manager stats:
  number of RC entries:       3 (~= number of blocks)
  resync queue length:        0
  blocks with resync errors:  0
`

func TestStatsSync(t *testing.T) {
	a, err := ParseStats(statsSample)
	if err != nil {
		t.Fatal(err)
	}
	if a.Items["object"] != 7 || a.Items["bucket_v2"] != 4 || a.Blocks != 3 || a.ResyncQueue != 0 {
		t.Errorf("got %+v", a)
	}
	if d := SyncDiff(a, a); d != "" {
		t.Errorf("equal stats differ: %q", d)
	}
	b, err := ParseStats(strings.NewReplacer("object                 7", "object                 2", "resync queue length:        0", "resync queue length:        5").Replace(statsSample))
	if err != nil {
		t.Fatal(err)
	}
	if d := SyncDiff(a, b); !strings.Contains(d, "object 7/2") || !strings.Contains(d, "5 blocks queued") {
		t.Errorf("SyncDiff = %q", d)
	}
	if _, err := ParseStats("Error: timeout"); err == nil {
		t.Error("an unreadable answer must not count as synced")
	}
}

func TestInventoryDiff(t *testing.T) {
	before := Inventory{Buckets: []BucketCount{{ID: "a", Name: "data", Objects: 3, Bytes: 30}, {ID: "b", Name: "logs"}}, Keys: []string{"k1", "k2"}}
	after := Inventory{Buckets: []BucketCount{{ID: "a", Name: "data", Objects: 3, Bytes: 30}, {ID: "b", Name: "logs"}, {ID: "c", Name: "new"}}, Keys: []string{"k1", "k2", "k3"}}
	if d := before.Diff(after); d != "" {
		t.Errorf("additions aren't a loss: %q", d)
	}
	lost := Inventory{Buckets: []BucketCount{{ID: "a", Name: "data", Objects: 1, Bytes: 10}}, Keys: []string{"k1"}}
	d := before.Diff(lost)
	for _, want := range []string{"data had 3 objects", "logs is missing", "key k2 is missing"} {
		if !strings.Contains(d, want) {
			t.Errorf("Diff lacks %q: %s", want, d)
		}
	}
}

func TestGrownFile(t *testing.T) {
	before := &config.GarageClusterFile{ClusterName: "c", DeploymentType: "single",
		Nodes:   []config.Node{{Name: "c", Host: "mac-node-1", SSHUser: "garage", Workdir: "/Users/garage/garage"}},
		Cluster: config.Cluster{RPCSecret: "s", ReplicationFactor: 1}}
	s := &AddNodeState{New: config.Node{Host: "mac-node-2", SSHUser: "garage"}, Peers: []ExistingNode{{ID: "a"}}, Region: "us-east-1", Version: "v2.6.0"}
	got := GrownFile(before, s)
	if got.DeploymentType != "dual" || len(got.Nodes) != 2 || got.Cluster.ReplicationFactor != 2 || got.Cluster.Region != "us-east-1" || got.Cluster.RPCSecret != "s" {
		t.Errorf("got %+v", got)
	}
	// Monitoring pairs Garage's hostnames with node names.
	if got.Nodes[0].Name != "mac-node-1" || got.Nodes[1].Name != "mac-node-2" {
		t.Errorf("node names = %q, %q", got.Nodes[0].Name, got.Nodes[1].Name)
	}
	if len(before.Nodes) != 1 || before.Nodes[0].Name != "c" {
		t.Error("the original was modified")
	}
	// Running "record" again doesn't add a third node.
	if again := GrownFile(got, s); len(again.Nodes) != 2 {
		t.Errorf("a rerun gives %d nodes", len(again.Nodes))
	}
	third := &AddNodeState{New: config.Node{Host: "linux-node", SSHUser: "garage"}, Peers: []ExistingNode{{ID: "a"}, {ID: "b"}}, Version: "v2.6.0"}
	three := GrownFile(got, third)
	if three.DeploymentType != "triple" || len(three.Nodes) != 3 || three.Cluster.ReplicationFactor != 3 || three.Nodes[2].Name != "linux-node" {
		t.Errorf("two to three: %+v", three)
	}
}

// Refusals happen before anything is contacted.
func TestAddNodeRefusals(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	one := &config.GarageClusterFile{ClusterName: "one", Nodes: []config.Node{{Name: "one", Host: "mac-node-1", SSHUser: "garage", Workdir: "/Users/garage/garage"}}}
	two := &config.GarageClusterFile{ClusterName: "two", Nodes: []config.Node{one.Nodes[0], {Name: "n2", Host: "mac-node-2", SSHUser: "garage"}}}
	three := &config.GarageClusterFile{ClusterName: "three", Nodes: []config.Node{one.Nodes[0], two.Nodes[1], {Name: "n3", Host: "mac-node-3", SSHUser: "garage"}}}
	for _, c := range []*config.GarageClusterFile{one, two, three} {
		if _, err := config.SaveNew(c); err != nil {
			t.Fatal(err)
		}
	}
	for name, o := range map[string]AddNodeOptions{
		"no cluster":          {Host: "mac-node-2"},
		"legacy":              {Cluster: "legacy", Host: "mac-node-2"},
		"no host":             {Cluster: "one"},
		"same machine":        {Cluster: "one", Host: "MAC-NODE-1"},
		"already three":       {Cluster: "three", Host: "linux-node"},
		"no workdir":          {Cluster: "two", Host: "mac-node-3"},
		"nothing to rollback": {Cluster: "one", Rollback: true},
	} {
		err := RunAddNode(context.Background(), o, strings.NewReader(""), io.Discard)
		if _, ok := err.(UsageError); !ok {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
	}
}

func TestConfirmationMustMatch(t *testing.T) {
	for in, want := range map[string]bool{"c\n": true, "yes\n": false, "\n": false, "": false} {
		if got := confirmed(AddNodeOptions{Cluster: "c"}, strings.NewReader(in), io.Discard); got != want {
			t.Errorf("typed %q: %v, want %v", in, got, want)
		}
	}
	if confirmed(AddNodeOptions{Cluster: "c", Confirm: "other"}, strings.NewReader("c\n"), io.Discard) {
		t.Error("a wrong --confirm must not fall back to the prompt")
	}
}

func TestParseNodeID(t *testing.T) {
	id := strings.Repeat("ab", 32)
	if got, err := ParseNodeID(id + "@192.0.2.1:3901\n"); err != nil || got != id {
		t.Errorf("ParseNodeID = %q, %v", got, err)
	}
	for _, bad := range []string{"", "Error: no key", "abcd@192.0.2.1:3901"} {
		if _, err := ParseNodeID(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func twoNodeState() *State {
	st := &State{Settings: Settings{ClusterName: "lab", Host: "mac-node-1", SSHUser: "garage", CapacityGB: 10, GarageVersion: "v2.1.0", Region: DefaultRegion},
		Facts: Facts{Workdir: "/Users/garage/garage"}, RPCPublicAddr: "192.0.2.1:3901", Secrets: fakeSecrets, Done: map[string]bool{}}
	st.AddPeer("mac-node-2", "garage", &Facts{Workdir: "/Users/garage/garage", DockerKind: "colima"}, "192.0.2.2")
	return st
}

func TestTwoNodeInstallStateAndFile(t *testing.T) {
	st := twoNodeState()
	if st.Peers[0].RPCPublicAddr != "192.0.2.2:3901" {
		t.Errorf("peer address = %q", st.Peers[0].RPCPublicAddr)
	}
	if !st.SameNodes("garage", []string{"MAC-NODE-1", "mac-node-2"}) || st.SameNodes("garage", []string{"mac-node-1"}) ||
		st.SameNodes("other", []string{"mac-node-1", "mac-node-2"}) || st.SameNodes("garage", []string{"mac-node-2", "mac-node-1"}) {
		t.Error("SameNodes matches the wrong installs")
	}
	f := (&Engine{State: st}).ClusterFile()
	if f.DeploymentType != "dual" || f.Cluster.ReplicationFactor != 2 || len(f.Nodes) != 2 || f.Nodes[0].Name != "mac-node-1" || f.Nodes[1].Name != "mac-node-2" || f.Cluster.GarageVersion != "v2.1.0" {
		t.Errorf("cluster file: %+v", f)
	}
	single := &State{Settings: st.Settings}
	if f := (&Engine{State: single}).ClusterFile(); f.DeploymentType != "single" || f.Cluster.ReplicationFactor != 1 || f.Nodes[0].Name != "lab" {
		t.Errorf("a single node's file changed: %+v", f)
	}
}

func TestInstallSteps(t *testing.T) {
	names := func(st *State) string {
		var n []string
		for _, s := range (&Engine{State: st}).Steps() {
			n = append(n, s.Name)
		}
		return strings.Join(n, ",")
	}
	if got := names(&State{}); got != "files,pull,up,wait,layout,health,smoke,save" {
		t.Errorf("single node steps = %s", got)
	}
	if got := names(twoNodeState()); got != "files,pull,up,wait,connect,layout,health,smoke,save" {
		t.Errorf("two node steps = %s", got)
	}
}

func TestCheckHosts(t *testing.T) {
	for _, ok := range [][]string{{"a"}, {"a", "b"}} {
		if err := CheckHosts(ok); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][]string{nil, {"a", "A"}, {"a", " "}, {"a", "b", "c"}} {
		if err := CheckHosts(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// The joining node gets every existing node as a peer.
func TestThirdNodeToml(t *testing.T) {
	got := NewNodeToml(singleToml(), 3, "192.0.2.3:3901", "aa@192.0.2.1:3901", "bb@192.0.2.2:3901")
	for _, want := range []string{"replication_factor = 3", "bootstrap_peers = [\n  \"aa@192.0.2.1:3901\",\n  \"bb@192.0.2.2:3901\"\n]"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	// A file garage-tui didn't write is only read for an adopted cluster.
	theirs := strings.ReplaceAll(singleToml(), generatedMarker, "written by hand")
	if _, err := parseToml(theirs); err != nil {
		t.Errorf("parseToml: %v", err)
	}
}

func TestCopiedComposeAndVolumes(t *testing.T) {
	theirs := "services:\n  garage:\n    network_mode: host\n    user: \"1002:1002\"\n    volumes:\n      - $HOME/storage/garage/meta:/var/lib/garage/meta\n"
	got := CopiedCompose(theirs, 1005, 1006)
	if want := strings.Replace(theirs, "1002:1002", "1005:1006", 1); got != want {
		t.Errorf("more than the user changed:\n%s", got)
	}
	cfg := func(data string) []byte {
		return []byte(`{"services":{"garage":{"volumes":[{"source":"/w/garage.toml","target":"/etc/garage.toml"},{"source":"/w/meta","target":"/var/lib/garage/meta"},{"source":"` + data + `","target":"/var/lib/garage/data"}]}}}`)
	}
	if err := VolumesInWorkdir(cfg("/w/data"), "/w"); err != nil {
		t.Errorf("matching: %v", err)
	}
	if err := VolumesInWorkdir(cfg("/elsewhere/data"), "/w"); err == nil {
		t.Error("data outside the workdir was accepted")
	}
}

func TestNextZone(t *testing.T) {
	for want, used := range map[string][]string{"dc2": {"dc1"}, "dc3": {"dc1", "dc2"}, "zone3": {"zone1", "zone2"}, "dc4": {"dc3", "dc2"}} {
		if got := NextZone(used); got != want {
			t.Errorf("NextZone(%v) = %s, want %s", used, got, want)
		}
	}
}

func TestShortenTimeout(t *testing.T) {
	toml := singleToml()
	short := ShortenTimeout(toml)
	line, section := strings.Index(short, "rpc_timeout_msec"), strings.Index(short, "\n[")
	if line < 0 || line > section {
		t.Fatalf("the timeout isn't a top-level key:\n%s", short)
	}
	if ShortenTimeout(short) != short || RestoreTimeout(short) != toml {
		t.Error("adding twice or removing didn't give the original back")
	}
	// Someone's own setting is neither duplicated nor removed.
	own := "rpc_timeout_msec = 60000\n" + toml
	if ShortenTimeout(own) != own || RestoreTimeout(own) != own {
		t.Error("an existing timeout was changed")
	}
}
