package tui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/garage"
	"garage-tui/internal/poller"
	"garage-tui/internal/tui/screens"
)

// fakeGarageRunner implements garage.Runner. It's distinct from the
// poller.NodeSource fake (fakeSource in model_test.go) because
// Model.adminClient() type-asserts poller.Node.Source to *garage.Client —
// wrapping this runner with garage.New(...) is the only way to build a
// test node that adminClient() will actually recognize, matching exactly
// what main.go does for real nodes (garage.New(sshexec.Client)).
type fakeGarageRunner struct {
	responses map[string][]byte
	errors    map[string]error

	// Fields the mutation-flow tests read after driving the model, so
	// they can assert on what was actually sent — same "inspect the
	// request, not just the response" principle as
	// internal/garage/client_test.go's fakeRunner.
	receivedPayloads map[string][]byte
}

func (f *fakeGarageRunner) JSONAPI(_ context.Context, verb string) ([]byte, error) {
	if err, ok := f.errors[verb]; ok {
		return nil, err
	}
	return f.responses[verb], nil
}

func (f *fakeGarageRunner) JSONAPIWithPayload(_ context.Context, verb string, payload []byte) ([]byte, error) {
	if f.receivedPayloads == nil {
		f.receivedPayloads = map[string][]byte{}
	}
	f.receivedPayloads[verb] = payload
	if err, ok := f.errors[verb]; ok {
		return nil, err
	}
	return f.responses[verb], nil
}

// adminTestModel builds a one-node Model wired to runner via a real
// garage.Client, pre-populated with a successful snapshot containing
// buckets (so bucket selection/delete flows have something to select),
// starting on the BUCKETS tab.
func adminTestModel(t *testing.T, runner *fakeGarageRunner, buckets []garage.Bucket) Model {
	t.Helper()
	return adminTestModelFull(t, runner, buckets, nil, tabBuckets)
}

// adminTestModelWithKeys is adminTestModel's counterpart for the KEYS
// tab.
func adminTestModelWithKeys(t *testing.T, runner *fakeGarageRunner, keys []garage.Key) Model {
	t.Helper()
	return adminTestModelFull(t, runner, nil, keys, tabKeys)
}

func adminTestModelFull(t *testing.T, runner *fakeGarageRunner, buckets []garage.Bucket, keys []garage.Key, startTab tab) Model {
	t.Helper()
	if runner.responses == nil {
		runner.responses = map[string][]byte{}
	}
	if _, ok := runner.responses["GetClusterStatus"]; !ok {
		runner.responses["GetClusterStatus"] = []byte(`{"nodes":[]}`)
	}
	if _, ok := runner.responses["GetClusterHealth"]; !ok {
		runner.responses["GetClusterHealth"] = []byte(`{"status":"healthy"}`)
	}
	bucketsJSON, err := json.Marshal(buckets)
	if err != nil {
		t.Fatalf("marshaling buckets fixture: %v", err)
	}
	runner.responses["ListBuckets"] = bucketsJSON
	keysJSON, err := json.Marshal(keys)
	if err != nil {
		t.Fatalf("marshaling keys fixture: %v", err)
	}
	runner.responses["ListKeys"] = keysJSON

	nodes := []poller.Node{{Alias: "test-node", Source: garage.New(runner)}}
	m := NewModel(nodes, 5*time.Second)
	m.width = 120
	m = drive(t, m, snapshotMsg(poller.Fetch(context.Background(), m.nodes)))
	m.activeTab = startTab
	return m
}

// runCmd executes a tea.Cmd synchronously and drives its resulting
// message through Update — Bubble Tea's real event loop does this
// asynchronously via goroutines, but these tests want deterministic,
// synchronous execution.
func runCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		t.Fatal("runCmd: nil Cmd — expected an action to have produced a command")
	}
	msg := cmd()
	return drive(t, m, msg)
}

func TestBucketCreate_FullFlow_Success(t *testing.T) {
	runner := &fakeGarageRunner{responses: map[string][]byte{
		"CreateBucket": []byte(`{"id":"newid123","created":"2026-01-01T00:00:00Z","globalAliases":["fresh-bucket"],"localAliases":[]}`),
	}}
	m := adminTestModel(t, runner, nil)

	m = drive(t, m, tea.KeyPressMsg{Text: "c", Code: 'c'})
	if m.dialog != dialogConfirm {
		t.Fatal("pressing c on BUCKETS tab did not open a confirm dialog")
	}

	m = typeString(t, m, "fresh-bucket")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	if mm.dialog != dialogNone {
		t.Fatal("dialog still open after valid submit")
	}

	mm = runCmd(t, mm, cmd)

	got := string(runner.receivedPayloads["CreateBucket"])
	want := `{"globalAlias":"fresh-bucket"}`
	if got != want {
		t.Errorf("CreateBucket payload = %s, want %s", got, want)
	}

	found := false
	for _, e := range mm.events {
		if containsAll(e, "bucket create", "fresh-bucket", "ok") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a success line, got: %v", mm.events)
	}
}

func TestBucketCreate_FullFlow_ServerError(t *testing.T) {
	runner := &fakeGarageRunner{errors: map[string]error{
		"CreateBucket": errors.New("bucket already exists"),
	}}
	m := adminTestModel(t, runner, nil)

	m = drive(t, m, tea.KeyPressMsg{Text: "c", Code: 'c'})
	m = typeString(t, m, "dup-bucket")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	mm = runCmd(t, mm, cmd)

	found := false
	for _, e := range mm.events {
		if containsAll(e, "bucket create", "dup-bucket", "failed", "already exists") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a failure line, got: %v", mm.events)
	}
}

func TestBucketDelete_RequiresTypedAliasMatch(t *testing.T) {
	runner := &fakeGarageRunner{responses: map[string][]byte{"DeleteBucket": []byte("null")}}
	buckets := []garage.Bucket{{ID: "bucket-id-1", GlobalAliases: []string{"prod-data"}}}
	m := adminTestModel(t, runner, buckets)

	m = drive(t, m, tea.KeyPressMsg{Text: "d", Code: 'd'})
	if m.dialog != dialogConfirm {
		t.Fatal("pressing d did not open a confirm dialog")
	}
	if m.confirm.Mode != screens.ConfirmModeDelete {
		t.Fatalf("dialog Mode = %v, want ConfirmModeDelete", m.confirm.Mode)
	}
	if m.confirm.Target != "prod-data" {
		t.Fatalf("dialog Target = %q, want prod-data", m.confirm.Target)
	}

	// Wrong text: must not delete anything.
	m = typeString(t, m, "prod-dat")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	if cmd != nil {
		t.Fatal("Update returned a Cmd for a non-matching delete confirmation — this must never fire")
	}
	if mm.dialog != dialogConfirm {
		t.Fatal("dialog closed after a non-matching delete attempt")
	}
	if runner.receivedPayloads["DeleteBucket"] != nil {
		t.Fatal("DeleteBucket was called despite the typed text not matching")
	}

	// Complete the correct text.
	mm = typeString(t, mm, "a")
	next, cmd = mm.Update(enterKey())
	mm = next.(Model)
	if cmd == nil {
		t.Fatal("Update returned a nil Cmd for a correctly-matching delete confirmation")
	}
	mm = runCmd(t, mm, cmd)

	got := string(runner.receivedPayloads["DeleteBucket"])
	want := `{"id":"bucket-id-1"}`
	if got != want {
		t.Errorf("DeleteBucket payload = %s, want %s", got, want)
	}

	found := false
	for _, e := range mm.events {
		if containsAll(e, "bucket delete", "prod-data", "ok") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a success line, got: %v", mm.events)
	}
}

func TestBucketDelete_NoOpWhenListEmpty(t *testing.T) {
	runner := &fakeGarageRunner{}
	m := adminTestModel(t, runner, nil)

	m = drive(t, m, tea.KeyPressMsg{Text: "d", Code: 'd'})

	if m.dialog != dialogNone {
		t.Error("pressing d with no buckets opened a dialog, want a no-op")
	}
}

func TestBucketSelection_MovesAndClamps(t *testing.T) {
	runner := &fakeGarageRunner{}
	buckets := []garage.Bucket{
		{ID: "b1", GlobalAliases: []string{"a"}},
		{ID: "b2", GlobalAliases: []string{"b"}},
		{ID: "b3", GlobalAliases: []string{"c"}},
	}
	m := adminTestModel(t, runner, buckets)

	if m.selectedBucket != 0 {
		t.Fatalf("initial selectedBucket = %d, want 0", m.selectedBucket)
	}

	m = drive(t, m, tea.KeyPressMsg{Text: "j", Code: 'j'})
	m = drive(t, m, tea.KeyPressMsg{Text: "j", Code: 'j'})
	if m.selectedBucket != 2 {
		t.Errorf("selectedBucket = %d, want 2 after two down-moves", m.selectedBucket)
	}

	// Clamp at the end.
	m = drive(t, m, tea.KeyPressMsg{Text: "j", Code: 'j'})
	if m.selectedBucket != 2 {
		t.Errorf("selectedBucket = %d, want clamped to 2", m.selectedBucket)
	}

	m = drive(t, m, tea.KeyPressMsg{Text: "k", Code: 'k'})
	if m.selectedBucket != 1 {
		t.Errorf("selectedBucket = %d, want 1 after one up-move", m.selectedBucket)
	}
}

func containsAll(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

func TestKeyCreate_FullFlow_OpensSecretRevealNotEventLog(t *testing.T) {
	runner := &fakeGarageRunner{responses: map[string][]byte{
		"CreateKey": []byte(`{"accessKeyId":"GKnewkey123","name":"app-key","created":"2026-01-01T00:00:00Z","secretAccessKey":"topsecretvalue456"}`),
	}}
	m := adminTestModelWithKeys(t, runner, nil)

	m = drive(t, m, tea.KeyPressMsg{Text: "c", Code: 'c'})
	if m.dialog != dialogConfirm {
		t.Fatal("pressing c on KEYS tab did not open a confirm dialog")
	}

	m = typeString(t, m, "app-key")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	mm = runCmd(t, mm, cmd)

	got := string(runner.receivedPayloads["CreateKey"])
	want := `{"name":"app-key"}`
	if got != want {
		t.Errorf("CreateKey payload = %s, want %s", got, want)
	}

	if mm.dialog != dialogSecret {
		t.Fatalf("dialog = %v, want dialogSecret after a successful create", mm.dialog)
	}
	if mm.secret.SecretAccessKey != "topsecretvalue456" {
		t.Errorf("secret.SecretAccessKey = %q, want topsecretvalue456", mm.secret.SecretAccessKey)
	}
	if mm.secret.AccessKeyID != "GKnewkey123" {
		t.Errorf("secret.AccessKeyID = %q, want GKnewkey123", mm.secret.AccessKeyID)
	}

	// The secret must never be in the event log, even transiently — this
	// is the single most important property from
	// docs/plans/PHASE_2_GARAGE_INSTALLER.md §3 point 4.
	for _, e := range mm.events {
		if strings.Contains(e, "topsecretvalue456") {
			t.Fatalf("event log contains the secret: %q", e)
		}
		if !containsAll(e, "key create", "app-key") && !containsAll(e, "poll") {
			// every event should be either the create-result line or a
			// poll-summary line; anything else here would be a surprise
			continue
		}
	}

	// Dismiss the reveal and confirm it's gone, and STILL never logged.
	mm = drive(t, mm, tea.KeyPressMsg{Text: "x", Code: 'x'})
	if mm.dialog != dialogNone {
		t.Error("secret dialog still open after dismissal")
	}
	for _, e := range mm.events {
		if strings.Contains(e, "topsecretvalue456") {
			t.Fatalf("event log contains the secret after dismissal: %q", e)
		}
	}
}

func TestKeyCreate_FullFlow_ServerError(t *testing.T) {
	runner := &fakeGarageRunner{errors: map[string]error{
		"CreateKey": errors.New("name already in use"),
	}}
	m := adminTestModelWithKeys(t, runner, nil)

	m = drive(t, m, tea.KeyPressMsg{Text: "c", Code: 'c'})
	m = typeString(t, m, "dup-key")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	mm = runCmd(t, mm, cmd)

	if mm.dialog == dialogSecret {
		t.Fatal("secret dialog opened despite CreateKey failing")
	}

	found := false
	for _, e := range mm.events {
		if containsAll(e, "key create", "dup-key", "failed", "already in use") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a failure line, got: %v", mm.events)
	}
}

func TestKeyDelete_RequiresTypedNameMatch(t *testing.T) {
	runner := &fakeGarageRunner{responses: map[string][]byte{"DeleteKey": []byte("null")}}
	keys := []garage.Key{{ID: "GKabc123", Name: "prod-key"}}
	m := adminTestModelWithKeys(t, runner, keys)

	m = drive(t, m, tea.KeyPressMsg{Text: "d", Code: 'd'})
	if m.dialog != dialogConfirm {
		t.Fatal("pressing d did not open a confirm dialog")
	}
	if m.confirm.Target != "prod-key" {
		t.Fatalf("dialog Target = %q, want prod-key", m.confirm.Target)
	}

	m = typeString(t, m, "prod-ke")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	if cmd != nil {
		t.Fatal("Update returned a Cmd for a non-matching delete confirmation")
	}
	if runner.receivedPayloads["DeleteKey"] != nil {
		t.Fatal("DeleteKey was called despite the typed text not matching")
	}

	mm = typeString(t, mm, "y")
	next, cmd = mm.Update(enterKey())
	mm = next.(Model)
	if cmd == nil {
		t.Fatal("Update returned a nil Cmd for a correctly-matching delete confirmation")
	}
	mm = runCmd(t, mm, cmd)

	got := string(runner.receivedPayloads["DeleteKey"])
	want := `{"id":"GKabc123"}`
	if got != want {
		t.Errorf("DeleteKey payload = %s, want %s", got, want)
	}

	found := false
	for _, e := range mm.events {
		if containsAll(e, "key delete", "prod-key", "ok") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a success line, got: %v", mm.events)
	}
}

func TestKeySelection_MovesAndClamps(t *testing.T) {
	runner := &fakeGarageRunner{}
	keys := []garage.Key{
		{ID: "k1", Name: "a"},
		{ID: "k2", Name: "b"},
	}
	m := adminTestModelWithKeys(t, runner, keys)

	m = drive(t, m, tea.KeyPressMsg{Text: "j", Code: 'j'})
	if m.selectedKey != 1 {
		t.Errorf("selectedKey = %d, want 1", m.selectedKey)
	}
	m = drive(t, m, tea.KeyPressMsg{Text: "j", Code: 'j'})
	if m.selectedKey != 1 {
		t.Errorf("selectedKey = %d, want clamped to 1", m.selectedKey)
	}
}
