package garage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeRunner serves canned bytes per verb, recorded from testdata/*.json —
// the real GetClusterStatus/GetClusterHealth/ListBuckets/ListKeys output
// captured against a live v2.1.0 cluster this session (see
// docs/plans/PHASE_1_GARAGE_INSTALLER.md §1), except where noted otherwise. For
// mutating (payload-carrying) verbs, receivedPayloads records what was
// actually sent so Phase 2 tests can assert on request shape, not just
// response handling — see TestCreateBucket_SendsGlobalAliasNotEmptyPayload
// for why that specifically matters here.
type fakeRunner struct {
	responses map[string][]byte
	errors    map[string]error

	receivedPayloads map[string][]byte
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

func (f *fakeRunner) JSONAPIWithPayload(_ context.Context, verb string, payload []byte) ([]byte, error) {
	if f.receivedPayloads == nil {
		f.receivedPayloads = map[string][]byte{}
	}
	f.receivedPayloads[verb] = payload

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

// --- Phase 2: mutating operations ---
//
// These tests assert on the ACTUAL REQUEST SHAPE sent (via
// fakeRunner.receivedPayloads), not just how the client handles a canned
// response. That's deliberate: docs/plans/PHASE_2_GARAGE_INSTALLER.md §0 happened
// because nobody had a test — automated or otherwise — that would have
// caught "this call sends `{}`" before it reached a real server. A test
// that only feeds in a canned response and checks the parsed result
// can't catch that class of bug; only inspecting the outgoing bytes can.

func TestCreateBucket_SendsGlobalAliasNotEmptyPayload(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{
		"CreateBucket": []byte(`{"id":"newbucketid","created":"2026-01-01T00:00:00Z","globalAliases":["my-bucket"],"localAliases":[]}`),
	}}
	client := New(runner)

	bucket, err := client.CreateBucket(context.Background(), "my-bucket")
	if err != nil {
		t.Fatalf("CreateBucket() error = %v", err)
	}
	if bucket.ID != "newbucketid" {
		t.Errorf("bucket.ID = %q, want newbucketid", bucket.ID)
	}

	got := string(runner.receivedPayloads["CreateBucket"])
	want := `{"globalAlias":"my-bucket"}`
	if got != want {
		t.Errorf("CreateBucket sent payload %s, want %s", got, want)
	}
}

func TestCreateBucket_RejectsEmptyAliasWithoutCallingRunner(t *testing.T) {
	for _, alias := range []string{"", "   ", "\t\n"} {
		runner := &fakeRunner{}
		client := New(runner)

		_, err := client.CreateBucket(context.Background(), alias)
		if err == nil {
			t.Errorf("CreateBucket(%q) error = nil, want non-nil", alias)
		}
		if runner.receivedPayloads != nil {
			t.Errorf("CreateBucket(%q): Runner was called, want it never reached for a blank alias — this is the exact class of mistake docs/plans/PHASE_2_GARAGE_INSTALLER.md §0 describes", alias)
		}
	}
}

func TestCreateBucket_RejectsInvalidS3NameWithoutCallingRunner(t *testing.T) {
	// "test_bucket" (underscore) is the exact name that produced a raw,
	// multi-line Garage 400 in production use — catching it locally,
	// fast, before ever opening an SSH connection, is the whole point.
	cases := []string{
		"test_bucket",    // underscore
		"Test-Bucket",    // uppercase
		"ab",             // too short (< 3 chars)
		"-leading-dash",  // must start with letter/digit
		"trailing-dash-", // must end with letter/digit
		"has a space",
	}
	for _, alias := range cases {
		t.Run(alias, func(t *testing.T) {
			runner := &fakeRunner{}
			client := New(runner)

			_, err := client.CreateBucket(context.Background(), alias)
			if err == nil {
				t.Fatalf("CreateBucket(%q) error = nil, want non-nil", alias)
			}
			if !strings.Contains(err.Error(), "invalid bucket name") {
				t.Errorf("CreateBucket(%q) error = %q, want it to explain the naming rule", alias, err.Error())
			}
			if runner.receivedPayloads != nil {
				t.Errorf("CreateBucket(%q): Runner was called for an invalid name, want a local rejection instead of a round trip", alias)
			}
		})
	}
}

func TestCreateBucket_AcceptsValidS3Names(t *testing.T) {
	for _, alias := range []string{"a-b", "abc", "my-bucket-123", "my.bucket.name", strings.Repeat("a", 63)} {
		t.Run(alias, func(t *testing.T) {
			runner := &fakeRunner{responses: map[string][]byte{
				"CreateBucket": []byte(`{"id":"x","created":"2026-01-01T00:00:00Z","globalAliases":[],"localAliases":[]}`),
			}}
			client := New(runner)

			if _, err := client.CreateBucket(context.Background(), alias); err != nil {
				t.Errorf("CreateBucket(%q) error = %v, want a valid name to be accepted", alias, err)
			}
		})
	}
}

func TestDeleteBucket_SendsID(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{"DeleteBucket": []byte("null")}}
	client := New(runner)

	if err := client.DeleteBucket(context.Background(), "bucket123"); err != nil {
		t.Fatalf("DeleteBucket() error = %v", err)
	}

	got := string(runner.receivedPayloads["DeleteBucket"])
	want := `{"id":"bucket123"}`
	if got != want {
		t.Errorf("DeleteBucket sent payload %s, want %s", got, want)
	}
}

func TestDeleteBucket_RejectsEmptyIDWithoutCallingRunner(t *testing.T) {
	runner := &fakeRunner{}
	client := New(runner)

	if err := client.DeleteBucket(context.Background(), ""); err == nil {
		t.Fatal("DeleteBucket(\"\") error = nil, want non-nil")
	}
	if runner.receivedPayloads != nil {
		t.Error("DeleteBucket(\"\"): Runner was called, want it never reached")
	}
}

func TestCreateKey_SendsNameAndParsesSecret(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{
		"CreateKey": []byte(`{"accessKeyId":"GKnewkey123","name":"my-key","created":"2026-01-01T00:00:00Z","secretAccessKey":"supersecretvalue"}`),
	}}
	client := New(runner)

	key, err := client.CreateKey(context.Background(), "my-key")
	if err != nil {
		t.Fatalf("CreateKey() error = %v", err)
	}
	if key.AccessKeyID != "GKnewkey123" {
		t.Errorf("AccessKeyID = %q, want GKnewkey123", key.AccessKeyID)
	}
	if key.SecretAccessKey != "supersecretvalue" {
		t.Errorf("SecretAccessKey = %q, want supersecretvalue", key.SecretAccessKey)
	}

	got := string(runner.receivedPayloads["CreateKey"])
	want := `{"name":"my-key"}`
	if got != want {
		t.Errorf("CreateKey sent payload %s, want %s", got, want)
	}
}

func TestCreateKey_RejectsEmptyNameWithoutCallingRunner(t *testing.T) {
	runner := &fakeRunner{}
	client := New(runner)

	if _, err := client.CreateKey(context.Background(), ""); err == nil {
		t.Fatal("CreateKey(\"\") error = nil, want non-nil")
	}
	if runner.receivedPayloads != nil {
		t.Error("CreateKey(\"\"): Runner was called, want it never reached — this is exactly the accidental \"Unnamed key\" creation from docs/plans/PHASE_2_GARAGE_INSTALLER.md §0")
	}
}

func TestDeleteKey_SendsID(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{"DeleteKey": []byte("null")}}
	client := New(runner)

	if err := client.DeleteKey(context.Background(), "GKabc123"); err != nil {
		t.Fatalf("DeleteKey() error = %v", err)
	}

	got := string(runner.receivedPayloads["DeleteKey"])
	want := `{"id":"GKabc123"}`
	if got != want {
		t.Errorf("DeleteKey sent payload %s, want %s", got, want)
	}
}

func TestAllowBucketKey_SendsFullShape(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{"AllowBucketKey": []byte("null")}}
	client := New(runner)

	perm := BucketKeyPermission{Read: true, Write: true, Owner: false}
	if err := client.AllowBucketKey(context.Background(), "bucket123", "GKkey456", perm); err != nil {
		t.Fatalf("AllowBucketKey() error = %v", err)
	}

	got := string(runner.receivedPayloads["AllowBucketKey"])
	want := `{"bucketId":"bucket123","accessKeyId":"GKkey456","permissions":{"read":true,"write":true,"owner":false}}`
	if got != want {
		t.Errorf("AllowBucketKey sent payload %s, want %s", got, want)
	}
}

func TestDenyBucketKey_SendsFullShape(t *testing.T) {
	runner := &fakeRunner{responses: map[string][]byte{"DenyBucketKey": []byte("null")}}
	client := New(runner)

	// Revoking read access: per BucketKeyPermission's doc comment, this
	// must go through DenyBucketKey with Read:true (deactivate read) —
	// NOT AllowBucketKey with Read:false (which would be a silent no-op).
	perm := BucketKeyPermission{Read: true}
	if err := client.DenyBucketKey(context.Background(), "bucket123", "GKkey456", perm); err != nil {
		t.Fatalf("DenyBucketKey() error = %v", err)
	}

	got := string(runner.receivedPayloads["DenyBucketKey"])
	want := `{"bucketId":"bucket123","accessKeyId":"GKkey456","permissions":{"read":true,"write":false,"owner":false}}`
	if got != want {
		t.Errorf("DenyBucketKey sent payload %s, want %s", got, want)
	}
}

func TestAllowDenyBucketKey_RejectEmptyIDsWithoutCallingRunner(t *testing.T) {
	perm := BucketKeyPermission{Read: true}

	cases := []struct {
		name     string
		bucketID string
		keyID    string
	}{
		{"empty bucketID", "", "GKkey456"},
		{"empty keyID", "bucket123", ""},
		{"both empty", "", ""},
	}

	for _, tc := range cases {
		t.Run("Allow/"+tc.name, func(t *testing.T) {
			runner := &fakeRunner{}
			client := New(runner)
			if err := client.AllowBucketKey(context.Background(), tc.bucketID, tc.keyID, perm); err == nil {
				t.Error("error = nil, want non-nil")
			}
			if runner.receivedPayloads != nil {
				t.Error("Runner was called, want it never reached")
			}
		})
		t.Run("Deny/"+tc.name, func(t *testing.T) {
			runner := &fakeRunner{}
			client := New(runner)
			if err := client.DenyBucketKey(context.Background(), tc.bucketID, tc.keyID, perm); err == nil {
				t.Error("error = nil, want non-nil")
			}
			if runner.receivedPayloads != nil {
				t.Error("Runner was called, want it never reached")
			}
		})
	}
}

func TestLayoutRequestShapes(t *testing.T) {
	r := &fakeRunner{responses: map[string][]byte{"UpdateClusterLayout": []byte(`{"version":0,"roles":[],"stagedRoleChanges":[]}`)}}
	c := New(r)
	if _, err := c.AssignRole(context.Background(), "abc", "dc1", 100<<30); err != nil {
		t.Fatal(err)
	}
	if got := string(r.receivedPayloads["UpdateClusterLayout"]); got != `{"roles":[{"id":"abc","zone":"dc1","capacity":107374182400,"tags":[]}]}` {
		t.Errorf("UpdateClusterLayout payload = %s", got)
	}
	if err := c.ApplyClusterLayout(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if got := string(r.receivedPayloads["ApplyClusterLayout"]); got != `{"version":1}` {
		t.Errorf("ApplyClusterLayout payload = %s", got)
	}
}

func TestLayoutGuards(t *testing.T) {
	r := &fakeRunner{}
	c := New(r)
	for _, err := range []error{
		func() error { _, e := c.AssignRole(context.Background(), "", "dc1", 1); return e }(),
		func() error { _, e := c.AssignRole(context.Background(), "abc", " ", 1); return e }(),
		func() error { _, e := c.AssignRole(context.Background(), "abc", "dc1", 0); return e }(),
		c.ApplyClusterLayout(context.Background(), 0),
	} {
		if err == nil {
			t.Error("guard didn't reject")
		}
	}
	if len(r.receivedPayloads) != 0 {
		t.Errorf("payloads reached the runner: %v", r.receivedPayloads)
	}
}

func TestGetBucketInfo(t *testing.T) {
	r := &fakeRunner{responses: map[string][]byte{"GetBucketInfo": []byte(`{"id":"b1","globalAliases":["vault-data"],"objects":42,"bytes":1048576,"unfinishedUploads":1,"unfinishedMultipartUploads":0,"keys":[],"quotas":{}}`)}}
	info, err := New(r).GetBucketInfo(context.Background(), "b1")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(r.receivedPayloads["GetBucketInfo"]); got != `{"id":"b1"}` {
		t.Errorf("payload = %s", got)
	}
	if info.Objects != 42 || info.Bytes != 1<<20 || info.UnfinishedUploads != 1 || info.GlobalAliases[0] != "vault-data" {
		t.Errorf("info = %+v", info)
	}
	if _, err := New(&fakeRunner{}).GetBucketInfo(context.Background(), " "); err == nil {
		t.Error("blank id accepted")
	}
}
