package garage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeRunner serves canned bytes per verb, recorded from testdata/*.json —
// the real GetClusterStatus/GetClusterHealth/ListBuckets/ListKeys output
// captured against a live v2.1.0 cluster this session (see
// PHASE_1_GARAGE_INSTALLER.md §1), except where noted otherwise.
type fakeRunner struct {
	responses map[string][]byte
	errors    map[string]error
}

func (f *fakeRunner) JSONAPI(_ context.Context, verb string) ([]byte, error) {
	if err, ok := f.errors[verb]; ok {
		return nil, err
	}
	if data, ok := f.responses[verb]; ok {
		return data, nil
	}
	return nil, nil
}

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	// testdata is at the module root, three levels up from
	// internal/garage.
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", name))
	if err != nil {
		t.Fatalf("loading fixture %s: %v", name, err)
	}
	return data
}

func TestGetClusterStatus_RealFixture(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{
		"GetClusterStatus": loadFixture(t, "cluster_status.json"),
	}}
	client := New(runner)

	status, err := client.GetClusterStatus(context.Background())
	if err != nil {
		t.Fatalf("GetClusterStatus() error = %v", err)
	}

	if len(status.Nodes) != 2 {
		t.Fatalf("len(Nodes) = %d, want 2", len(status.Nodes))
	}

	byHostname := map[string]NodeStatus{}
	for _, n := range status.Nodes {
		byHostname[n.Hostname] = n
	}

	legacy1, ok := byHostname["legacy-node-1"]
	if !ok {
		t.Fatal("no node with hostname legacy-node-1")
	}
	if !legacy1.IsUp {
		t.Error("legacy-node-1 IsUp = false, want true")
	}
	if legacy1.LastSeenSecsAgo != nil {
		t.Errorf("legacy-node-1 LastSeenSecsAgo = %v, want nil (a node doesn't report seconds since it last saw itself)", *legacy1.LastSeenSecsAgo)
	}
	if legacy1.Role.Zone != "zone1" {
		t.Errorf("legacy-node-1 Role.Zone = %q, want zone1", legacy1.Role.Zone)
	}

	legacy2, ok := byHostname["legacy-node-2"]
	if !ok {
		t.Fatal("no node with hostname legacy-node-2")
	}
	if !legacy2.IsUp {
		t.Error("legacy-node-2 IsUp = false, want true")
	}
	if legacy2.LastSeenSecsAgo == nil {
		t.Error("legacy-node-2 LastSeenSecsAgo = nil, want a value")
	}

	if got, want := legacy1.DataPartition.Total, int64(499558383616); got != want {
		t.Errorf("legacy-node-1 DataPartition.Total = %d, want %d", got, want)
	}
}

func TestGetClusterStatus_Degraded(t *testing.T) {
	// cluster_status_degraded.json is a hand-constructed variant (isUp:
	// false + a large lastSeenSecsAgo for legacy-node-2) modeling the real
	// quorum-loss incident this session found via `garage status` — not a
	// live json-api capture of that exact incident, since we only
	// diagnosed it via the CLI's text output at the time. Kept distinct
	// from the verified fixtures above for that reason.
	runner := &fakeRunner{responses: map[string][]byte{
		"GetClusterStatus": loadFixture(t, "cluster_status_degraded.json"),
	}}
	client := New(runner)

	status, err := client.GetClusterStatus(context.Background())
	if err != nil {
		t.Fatalf("GetClusterStatus() error = %v", err)
	}

	for _, n := range status.Nodes {
		if n.Hostname == "legacy-node-2" && n.IsUp {
			t.Error("legacy-node-2 IsUp = true, want false in the degraded fixture")
		}
	}
}

func TestGetClusterHealth_RealFixture(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{
		"GetClusterHealth": loadFixture(t, "cluster_health.json"),
	}}
	client := New(runner)

	health, err := client.GetClusterHealth(context.Background())
	if err != nil {
		t.Fatalf("GetClusterHealth() error = %v", err)
	}

	if health.Status != "healthy" {
		t.Errorf("Status = %q, want healthy", health.Status)
	}
	if health.ConnectedNodes != 2 || health.KnownNodes != 2 {
		t.Errorf("ConnectedNodes/KnownNodes = %d/%d, want 2/2", health.ConnectedNodes, health.KnownNodes)
	}
	if health.PartitionsQuorum != health.Partitions {
		t.Errorf("PartitionsQuorum = %d, want equal to Partitions (%d) when healthy", health.PartitionsQuorum, health.Partitions)
	}
}

func TestListBuckets_RealFixture(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{
		"ListBuckets": loadFixture(t, "buckets.json"),
	}}
	client := New(runner)

	buckets, err := client.ListBuckets(context.Background())
	if err != nil {
		t.Fatalf("ListBuckets() error = %v", err)
	}
	if len(buckets) != 4 {
		t.Fatalf("len(buckets) = %d, want 4", len(buckets))
	}

	byAlias := map[string]Bucket{}
	for _, b := range buckets {
		byAlias[b.DisplayName()] = b
	}

	backup, ok := byAlias["vault-backup"]
	if !ok {
		t.Fatal("no bucket aliased vault-backup")
	}
	wantCreated := time.Date(2026, 7, 18, 4, 18, 12, 464000000, time.UTC)
	if !backup.Created.Equal(wantCreated) {
		t.Errorf("vault-backup Created = %v, want %v", backup.Created, wantCreated)
	}

	// A bucket with no global alias falls back to a truncated ID.
	for _, b := range buckets {
		if len(b.GlobalAliases) == 0 {
			if b.DisplayName() == "" {
				t.Errorf("DisplayName() for aliasless bucket %s is empty", b.ID)
			}
		}
	}
}

func TestListKeys_RealFixture(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{
		"ListKeys": loadFixture(t, "keys.json"),
	}}
	client := New(runner)

	keys, err := client.ListKeys(context.Background())
	if err != nil {
		t.Fatalf("ListKeys() error = %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("len(keys) = %d, want 1", len(keys))
	}
	if keys[0].Name != "vault-data-rw-user" {
		t.Errorf("Name = %q, want vault-data-rw-user", keys[0].Name)
	}
	if keys[0].Expiration != nil {
		t.Errorf("Expiration = %v, want nil", keys[0].Expiration)
	}
	if keys[0].Expired {
		t.Error("Expired = true, want false")
	}
}

func TestCall_TransportError(t *testing.T) {
	wantErr := context.DeadlineExceeded
	runner := &fakeRunner{errors: map[string]error{"GetClusterStatus": wantErr}}
	client := New(runner)

	_, err := client.GetClusterStatus(context.Background())
	if err == nil {
		t.Fatal("GetClusterStatus() error = nil, want non-nil when the runner fails")
	}
}

func TestCall_MalformedJSON(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{
		"GetClusterStatus": []byte("not json"),
	}}
	client := New(runner)

	_, err := client.GetClusterStatus(context.Background())
	if err == nil {
		t.Fatal("GetClusterStatus() error = nil, want non-nil for malformed JSON")
	}
}
