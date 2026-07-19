package poller

import (
	"context"
	"errors"
	"testing"

	"garage-tui/internal/garage"
)

// fakeSource is a poller.NodeSource test double. Each field is either a
// canned value or an error to return.
type fakeSource struct {
	status     *garage.ClusterStatus
	statusErr  error
	health     *garage.ClusterHealth
	healthErr  error
	buckets    []garage.Bucket
	bucketsErr error
	keys       []garage.Key
	keysErr    error
}

func (f *fakeSource) GetClusterStatus(context.Context) (*garage.ClusterStatus, error) {
	return f.status, f.statusErr
}
func (f *fakeSource) GetClusterHealth(context.Context) (*garage.ClusterHealth, error) {
	return f.health, f.healthErr
}
func (f *fakeSource) ListBuckets(context.Context) ([]garage.Bucket, error) {
	return f.buckets, f.bucketsErr
}
func (f *fakeSource) ListKeys(context.Context) ([]garage.Key, error) {
	return f.keys, f.keysErr
}

func healthySource() *fakeSource {
	return &fakeSource{
		status:  &garage.ClusterStatus{LayoutVersion: 1},
		health:  &garage.ClusterHealth{Status: "healthy"},
		buckets: []garage.Bucket{{ID: "b1"}},
		keys:    []garage.Key{{ID: "k1"}},
	}
}

func TestFetch_BothNodesHealthy(t *testing.T) {
	nodes := []Node{
		{Alias: "legacy-node-1", Source: healthySource()},
		{Alias: "legacy-node-2", Source: healthySource()},
	}

	snap := Fetch(context.Background(), nodes)

	if snap.ClusterErr != nil {
		t.Fatalf("ClusterErr = %v, want nil", snap.ClusterErr)
	}
	if snap.Status == nil {
		t.Fatal("Status = nil, want non-nil")
	}
	if snap.Health == nil || snap.Health.Status != "healthy" {
		t.Fatalf("Health = %+v, want status=healthy", snap.Health)
	}
	if len(snap.Buckets) != 1 || len(snap.Keys) != 1 {
		t.Errorf("Buckets/Keys = %d/%d, want 1/1", len(snap.Buckets), len(snap.Keys))
	}
	for _, r := range snap.NodeResults {
		if r.Err != nil {
			t.Errorf("NodeResult for %s = %v, want nil", r.Alias, r.Err)
		}
	}
}

func TestFetch_OneNodeDown_ClusterDataStillComesFromTheOther(t *testing.T) {
	nodes := []Node{
		{Alias: "legacy-node-1", Source: healthySource()},
		{Alias: "legacy-node-2", Source: &fakeSource{statusErr: errors.New("ssh: connection refused")}},
	}

	snap := Fetch(context.Background(), nodes)

	if snap.ClusterErr != nil {
		t.Fatalf("ClusterErr = %v, want nil (one node is still reachable)", snap.ClusterErr)
	}
	if snap.Status == nil {
		t.Fatal("Status = nil, want data from the reachable node")
	}

	var sawLegacy1OK, sawLegacy2Err bool
	for _, r := range snap.NodeResults {
		if r.Alias == "legacy-node-1" && r.Err == nil {
			sawLegacy1OK = true
		}
		if r.Alias == "legacy-node-2" && r.Err != nil {
			sawLegacy2Err = true
		}
	}
	if !sawLegacy1OK {
		t.Error("expected a nil-error NodeResult for legacy-node-1")
	}
	if !sawLegacy2Err {
		t.Error("expected a non-nil-error NodeResult for legacy-node-2 — this is the whole point of the tool, a dead node must be visible")
	}
}

func TestFetch_AllNodesDown(t *testing.T) {
	nodes := []Node{
		{Alias: "legacy-node-1", Source: &fakeSource{statusErr: errors.New("timeout")}},
		{Alias: "legacy-node-2", Source: &fakeSource{statusErr: errors.New("timeout")}},
	}

	snap := Fetch(context.Background(), nodes)

	if snap.ClusterErr == nil {
		t.Fatal("ClusterErr = nil, want non-nil when every node is unreachable")
	}
	if snap.Status != nil || snap.Health != nil || snap.Buckets != nil || snap.Keys != nil {
		t.Error("expected all cluster-wide fields to be nil when every node is unreachable")
	}
	for _, r := range snap.NodeResults {
		if r.Err == nil {
			t.Errorf("NodeResult for %s = nil error, want non-nil", r.Alias)
		}
	}
}

func TestFetch_PartialFailureOnReachableNode(t *testing.T) {
	// GetClusterStatus succeeds but ListBuckets fails on the same node —
	// Health/Keys (which succeeded) should still populate; Buckets stays
	// nil rather than the whole Snapshot being discarded.
	source := healthySource()
	source.bucketsErr = errors.New("garage: internal error")

	nodes := []Node{{Alias: "legacy-node-1", Source: source}}

	snap := Fetch(context.Background(), nodes)

	if snap.ClusterErr != nil {
		t.Fatalf("ClusterErr = %v, want nil", snap.ClusterErr)
	}
	if snap.Status == nil {
		t.Error("Status = nil, want non-nil")
	}
	if snap.Health == nil {
		t.Error("Health = nil, want non-nil (it succeeded)")
	}
	if snap.Buckets != nil {
		t.Errorf("Buckets = %v, want nil (ListBuckets failed)", snap.Buckets)
	}
	if snap.Keys == nil {
		t.Error("Keys = nil, want non-nil (it succeeded)")
	}
}

func TestFetch_EmptyNodeList(t *testing.T) {
	snap := Fetch(context.Background(), nil)
	if snap.ClusterErr == nil {
		t.Fatal("ClusterErr = nil, want non-nil for an empty node list")
	}
	if len(snap.NodeResults) != 0 {
		t.Errorf("len(NodeResults) = %d, want 0", len(snap.NodeResults))
	}
}
