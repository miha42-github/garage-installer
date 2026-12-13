package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/garage"
)

func TestGuidedBucketUser_FullFlow_Success(t *testing.T) {
	runner := &fakeGarageRunner{responses: map[string][]byte{
		"CreateKey":      []byte(`{"accessKeyId":"GKguided123","name":"webapp-user","created":"2026-01-01T00:00:00Z","secretAccessKey":"guidedsecret789"}`),
		"AllowBucketKey": []byte("null"),
	}}
	buckets := []garage.Bucket{{ID: "bucket-abc", GlobalAliases: []string{"webapp-data"}}}
	m := adminTestModelFull(t, runner, buckets, nil, tabBuckets)

	m = drive(t, m, tea.KeyPressMsg{Text: "u", Code: 'u'})
	if m.dialog != dialogConfirm {
		t.Fatal("pressing u did not open a confirm dialog")
	}

	m = typeString(t, m, "webapp-user")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	mm = runCmd(t, mm, cmd)

	// CreateKey called with just the name — same no-empty-payload
	// discipline as every other create call.
	if got, want := string(runner.receivedPayloads["CreateKey"]), `{"name":"webapp-user"}`; got != want {
		t.Errorf("CreateKey payload = %s, want %s", got, want)
	}
	// AllowBucketKey called with read+write, explicitly NOT owner —
	// docs/plans/archive/BUCKET_ADMIN.md's core requirement for this flow.
	got := string(runner.receivedPayloads["AllowBucketKey"])
	want := `{"bucketId":"bucket-abc","accessKeyId":"GKguided123","permissions":{"read":true,"write":true,"owner":false}}`
	if got != want {
		t.Errorf("AllowBucketKey payload = %s, want %s", got, want)
	}

	if mm.dialog != dialogSecret {
		t.Fatal("secret dialog did not open after a successful guided flow")
	}
	if mm.secret.SecretAccessKey != "guidedsecret789" {
		t.Errorf("secret.SecretAccessKey = %q, want guidedsecret789", mm.secret.SecretAccessKey)
	}

	found := false
	for _, e := range mm.events {
		if strings.Contains(e, "guidedsecret789") {
			t.Fatalf("event log contains the secret: %q", e)
		}
		if containsAll(e, "webapp-user", "webapp-data") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a line naming the key and bucket, got: %v", mm.events)
	}
}

func TestGuidedBucketUser_CreateKeyFails_NoSecretShown(t *testing.T) {
	runner := &fakeGarageRunner{errors: map[string]error{
		"CreateKey": errors.New("name already in use"),
	}}
	buckets := []garage.Bucket{{ID: "bucket-abc", GlobalAliases: []string{"webapp-data"}}}
	m := adminTestModelFull(t, runner, buckets, nil, tabBuckets)

	m = drive(t, m, tea.KeyPressMsg{Text: "u", Code: 'u'})
	m = typeString(t, m, "dup-user")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	mm = runCmd(t, mm, cmd)

	if mm.dialog == dialogSecret {
		t.Fatal("secret dialog opened despite CreateKey failing")
	}
	if runner.receivedPayloads["AllowBucketKey"] != nil {
		t.Fatal("AllowBucketKey was called despite CreateKey failing — nothing to grant access for")
	}

	found := false
	for _, e := range mm.events {
		if containsAll(e, "dup-user", "webapp-data", "failed", "key creation") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a failure line, got: %v", mm.events)
	}
}

func TestGuidedBucketUser_GrantFails_SecretStillShown(t *testing.T) {
	// A real key now exists even though the grant failed — withholding
	// the secret wouldn't undo the key's creation, so it's still shown,
	// with the event log making the partial failure explicit.
	runner := &fakeGarageRunner{
		responses: map[string][]byte{
			"CreateKey": []byte(`{"accessKeyId":"GKpartial","name":"partial-user","created":"2026-01-01T00:00:00Z","secretAccessKey":"partialsecret"}`),
		},
		errors: map[string]error{
			"AllowBucketKey": errors.New("bucket is being deleted"),
		},
	}
	buckets := []garage.Bucket{{ID: "bucket-abc", GlobalAliases: []string{"webapp-data"}}}
	m := adminTestModelFull(t, runner, buckets, nil, tabBuckets)

	m = drive(t, m, tea.KeyPressMsg{Text: "u", Code: 'u'})
	m = typeString(t, m, "partial-user")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	mm = runCmd(t, mm, cmd)

	if mm.dialog != dialogSecret {
		t.Fatal("secret dialog did not open even though a real key was created")
	}

	found := false
	for _, e := range mm.events {
		if containsAll(e, "partial-user", "granting access", "failed", "NO bucket access") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing the partial-failure explanation, got: %v", mm.events)
	}
}

func TestGrantAccess_Success(t *testing.T) {
	runner := &fakeGarageRunner{responses: map[string][]byte{"AllowBucketKey": []byte("null")}}
	buckets := []garage.Bucket{{ID: "bucket-xyz", GlobalAliases: []string{"my-bucket"}}}
	keys := []garage.Key{{ID: "GKexisting", Name: "existing-key"}}
	m := adminTestModelFull(t, runner, buckets, keys, tabKeys)

	m = drive(t, m, tea.KeyPressMsg{Text: "g", Code: 'g'})
	if m.dialog != dialogConfirm {
		t.Fatal("pressing g did not open a confirm dialog")
	}

	m = typeString(t, m, "my-bucket")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	mm = runCmd(t, mm, cmd)

	got := string(runner.receivedPayloads["AllowBucketKey"])
	want := `{"bucketId":"bucket-xyz","accessKeyId":"GKexisting","permissions":{"read":true,"write":true,"owner":false}}`
	if got != want {
		t.Errorf("AllowBucketKey payload = %s, want %s", got, want)
	}

	found := false
	for _, e := range mm.events {
		if containsAll(e, "grant", "existing-key", "my-bucket", "ok") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a success line, got: %v", mm.events)
	}
}

func TestGrantAccess_UnknownBucketAlias_NeverCallsAllowBucketKey(t *testing.T) {
	runner := &fakeGarageRunner{}
	buckets := []garage.Bucket{{ID: "bucket-xyz", GlobalAliases: []string{"my-bucket"}}}
	keys := []garage.Key{{ID: "GKexisting", Name: "existing-key"}}
	m := adminTestModelFull(t, runner, buckets, keys, tabKeys)

	m = drive(t, m, tea.KeyPressMsg{Text: "g", Code: 'g'})
	m = typeString(t, m, "does-not-exist")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	mm = runCmd(t, mm, cmd)

	if runner.receivedPayloads["AllowBucketKey"] != nil {
		t.Fatal("AllowBucketKey was called for a bucket alias that doesn't exist")
	}

	found := false
	for _, e := range mm.events {
		if containsAll(e, "failed", "no bucket found", "does-not-exist") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a not-found error, got: %v", mm.events)
	}
}

func TestRevokeAccess_Success(t *testing.T) {
	runner := &fakeGarageRunner{responses: map[string][]byte{"DenyBucketKey": []byte("null")}}
	buckets := []garage.Bucket{{ID: "bucket-xyz", GlobalAliases: []string{"my-bucket"}}}
	keys := []garage.Key{{ID: "GKexisting", Name: "existing-key"}}
	m := adminTestModelFull(t, runner, buckets, keys, tabKeys)

	m = drive(t, m, tea.KeyPressMsg{Text: "r", Code: 'r'})
	if m.dialog != dialogConfirm {
		t.Fatal("pressing r did not open a confirm dialog")
	}

	m = typeString(t, m, "my-bucket")
	next, cmd := m.Update(enterKey())
	mm := next.(Model)
	mm = runCmd(t, mm, cmd)

	// Revoke deactivates ALL three flags — a full, unambiguous revoke,
	// per BucketKeyPermission's "true = act" semantics.
	got := string(runner.receivedPayloads["DenyBucketKey"])
	want := `{"bucketId":"bucket-xyz","accessKeyId":"GKexisting","permissions":{"read":true,"write":true,"owner":true}}`
	if got != want {
		t.Errorf("DenyBucketKey payload = %s, want %s", got, want)
	}

	found := false
	for _, e := range mm.events {
		if containsAll(e, "revoke", "existing-key", "my-bucket", "ok") {
			found = true
		}
	}
	if !found {
		t.Errorf("event log missing a success line, got: %v", mm.events)
	}
}

func TestGrantRevoke_NoOpWhenNoKeysExist(t *testing.T) {
	runner := &fakeGarageRunner{}
	m := adminTestModelWithKeys(t, runner, nil)

	m = drive(t, m, tea.KeyPressMsg{Text: "g", Code: 'g'})
	if m.dialog != dialogNone {
		t.Error("pressing g with no keys opened a dialog, want a no-op")
	}
	m = drive(t, m, tea.KeyPressMsg{Text: "r", Code: 'r'})
	if m.dialog != dialogNone {
		t.Error("pressing r with no keys opened a dialog, want a no-op")
	}
}
