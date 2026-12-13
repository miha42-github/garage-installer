package garage

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Runner is the subset of sshexec.Client that Client needs. Depending on
// this narrow interface (rather than *sshexec.Client directly) is what
// lets client_test.go exercise real captured JSON (testdata/*.json)
// without any SSH connection at all.
type Runner interface {
	JSONAPI(ctx context.Context, verb string) ([]byte, error)
	JSONAPIWithPayload(ctx context.Context, verb string, payload []byte) ([]byte, error)
}

// Client wraps a Runner and decodes the specific json-api verbs Phase 1
// needs into typed structs.
type Client struct {
	Runner Runner
}

// New wraps runner (typically an *sshexec.Client) as a garage.Client.
func New(runner Runner) *Client {
	return &Client{Runner: runner}
}

func (c *Client) call(ctx context.Context, verb string, out interface{}) error {
	raw, err := c.Runner.JSONAPI(ctx, verb)
	if err != nil {
		return fmt.Errorf("%s: %w", verb, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s: decoding response: %w", verb, err)
	}
	return nil
}

// GetClusterStatus runs `json-api GetClusterStatus`.
func (c *Client) GetClusterStatus(ctx context.Context) (*ClusterStatus, error) {
	var status ClusterStatus
	if err := c.call(ctx, "GetClusterStatus", &status); err != nil {
		return nil, err
	}
	return &status, nil
}

// GetClusterHealth runs `json-api GetClusterHealth`.
func (c *Client) GetClusterHealth(ctx context.Context) (*ClusterHealth, error) {
	var health ClusterHealth
	if err := c.call(ctx, "GetClusterHealth", &health); err != nil {
		return nil, err
	}
	return &health, nil
}

// ListBuckets runs `json-api ListBuckets`.
func (c *Client) ListBuckets(ctx context.Context) ([]Bucket, error) {
	var buckets []Bucket
	if err := c.call(ctx, "ListBuckets", &buckets); err != nil {
		return nil, err
	}
	return buckets, nil
}

// ListKeys runs `json-api ListKeys`.
func (c *Client) ListKeys(ctx context.Context) ([]Key, error) {
	var keys []Key
	if err := c.call(ctx, "ListKeys", &keys); err != nil {
		return nil, err
	}
	return keys, nil
}

// --- Phase 2: mutating operations ---
//
// See docs/plans/PHASE_2_GARAGE_INSTALLER.md §3 point 3: every method below takes a
// required Go parameter for whatever it's creating, and validates it
// before ever touching the Runner. There is no code path through this
// client that can send Garage a payload equivalent to `{}` for a create
// call — that's what actually created a real bucket and a real key
// against a live cluster during this plan's own research (§0). The
// callWithPayload helper is the one place a payload gets marshaled and
// sent, for exactly the same "one place per operation" reason §3 point 5
// gives.

func (c *Client) callWithPayload(ctx context.Context, verb string, payload interface{}, out interface{}) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("%s: encoding request: %w", verb, err)
	}
	raw, err := c.Runner.JSONAPIWithPayload(ctx, verb, body)
	if err != nil {
		return fmt.Errorf("%s: %w", verb, err)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s: decoding response: %w", verb, err)
	}
	return nil
}

// requireNonBlank rejects empty or whitespace-only names before any
// request is built — the structural guard described above.
func requireNonBlank(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s must not be empty", field)
	}
	return nil
}

// bucketNameRE is the core of S3's bucket naming rules (which Garage
// enforces server-side, since it speaks the S3 API): 3-63 characters,
// lowercase letters/digits/hyphens/periods only, must start and end with
// a letter or digit. This intentionally doesn't chase every AWS edge
// case (no IP-address-formatted names, no adjacent periods, the
// "xn--"/"sthree-" prefix bans, etc.) — those are rare enough that
// letting Garage's own validation catch them is fine. What this does
// catch is the common mistakes (uppercase, underscores, too short) fast,
// locally, before ever opening an SSH connection — found live: Garage's
// own rejection for one of these is a technical 400 with an AWS-docs
// URL embedded in it, not exactly a friendly first-response.
var bucketNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func validateBucketName(alias string) error {
	if bucketNameRE.MatchString(alias) {
		return nil
	}
	return fmt.Errorf("invalid bucket name %q: must be 3-63 characters, lowercase letters/digits/hyphens/periods only, starting and ending with a letter or digit", alias)
}

// CreateBucket creates a bucket with alias as its global alias. alias
// must be non-empty and a valid S3 bucket name — this client has no way
// to create an alias-less bucket, unlike the raw API
// (docs/plans/PHASE_2_GARAGE_INSTALLER.md §1 non-goals: Phase 2 only supports the
// single-global-alias case).
func (c *Client) CreateBucket(ctx context.Context, alias string) (*Bucket, error) {
	if err := requireNonBlank("bucket alias", alias); err != nil {
		return nil, err
	}
	if err := validateBucketName(alias); err != nil {
		return nil, err
	}
	var bucket Bucket
	req := createBucketRequest{GlobalAlias: &alias}
	if err := c.callWithPayload(ctx, "CreateBucket", req, &bucket); err != nil {
		return nil, err
	}
	return &bucket, nil
}

// DeleteBucket deletes the bucket identified by id (a bucket ID, as
// returned by ListBuckets/CreateBucket — not an alias). Garage refuses to
// delete a non-empty bucket; that refusal surfaces here as an error, not
// a silent no-op.
func (c *Client) DeleteBucket(ctx context.Context, id string) error {
	if err := requireNonBlank("bucket id", id); err != nil {
		return err
	}
	return c.callWithPayload(ctx, "DeleteBucket", deleteRequest{ID: id}, nil)
}

// CreateKey creates a new access key named name. The response's
// SecretAccessKey is populated exactly once — the TUI layer is
// responsible for showing it to the user and never persisting or logging
// it (docs/plans/PHASE_2_GARAGE_INSTALLER.md §3 point 4).
func (c *Client) CreateKey(ctx context.Context, name string) (*CreatedKey, error) {
	if err := requireNonBlank("key name", name); err != nil {
		return nil, err
	}
	var key CreatedKey
	req := createKeyRequest{Name: name}
	if err := c.callWithPayload(ctx, "CreateKey", req, &key); err != nil {
		return nil, err
	}
	return &key, nil
}

// DeleteKey deletes the key identified by id. Buckets the key had access
// to are not affected (Garage's own DeleteKey semantics — see the
// endpoint description in the OpenAPI spec).
func (c *Client) DeleteKey(ctx context.Context, id string) error {
	if err := requireNonBlank("key id", id); err != nil {
		return err
	}
	return c.callWithPayload(ctx, "DeleteKey", deleteRequest{ID: id}, nil)
}

// AllowBucketKey activates the permission flags set to true in perm for
// keyID on bucketID. Flags left false are NOT revoked — they're left at
// whatever they already were. See BucketKeyPermission's doc comment; this
// is not a "set to this state" call, and callers must not treat it as
// one. To revoke a permission, call DenyBucketKey, not this method with
// that flag set false.
func (c *Client) AllowBucketKey(ctx context.Context, bucketID, keyID string, perm BucketKeyPermission) error {
	if err := requireNonBlank("bucket id", bucketID); err != nil {
		return err
	}
	if err := requireNonBlank("key id", keyID); err != nil {
		return err
	}
	req := bucketKeyPermChangeRequest{BucketID: bucketID, AccessKeyID: keyID, Permissions: perm}
	return c.callWithPayload(ctx, "AllowBucketKey", req, nil)
}

// DenyBucketKey deactivates the permission flags set to true in perm for
// keyID on bucketID. Flags left false are left unchanged, exactly the
// same "true = act, false = leave alone" semantics as AllowBucketKey, in
// the opposite direction.
func (c *Client) DenyBucketKey(ctx context.Context, bucketID, keyID string, perm BucketKeyPermission) error {
	if err := requireNonBlank("bucket id", bucketID); err != nil {
		return err
	}
	if err := requireNonBlank("key id", keyID); err != nil {
		return err
	}
	req := bucketKeyPermChangeRequest{BucketID: bucketID, AccessKeyID: keyID, Permissions: perm}
	return c.callWithPayload(ctx, "DenyBucketKey", req, nil)
}

// --- Phase 3: cluster layout (installer) ---
//
// Payload shapes come from Garage's admin API v2 OpenAPI spec
// (docs/plans/PHASE_3_GARAGE_INSTALLER.md §12), not from probing a live cluster.

// GetClusterLayout runs `json-api GetClusterLayout`.
func (c *Client) GetClusterLayout(ctx context.Context) (*ClusterLayout, error) {
	var l ClusterLayout
	if err := c.call(ctx, "GetClusterLayout", &l); err != nil {
		return nil, err
	}
	return &l, nil
}

// AssignRole stages a storage role for node id. It does not apply it:
// call ApplyClusterLayout with the next version.
func (c *Client) AssignRole(ctx context.Context, id, zone string, capacityBytes int64) (*ClusterLayout, error) {
	if err := requireNonBlank("node id", id); err != nil {
		return nil, err
	}
	if err := requireNonBlank("zone", zone); err != nil {
		return nil, err
	}
	if capacityBytes <= 0 {
		return nil, fmt.Errorf("capacity must be positive, got %d", capacityBytes)
	}
	req := assignRoleRequest{Roles: []assignRole{{ID: id, Zone: zone, Capacity: capacityBytes, Tags: []string{}}}}
	var l ClusterLayout
	if err := c.callWithPayload(ctx, "UpdateClusterLayout", req, &l); err != nil {
		return nil, err
	}
	return &l, nil
}

// ApplyClusterLayout applies staged changes as layout version version,
// which must be exactly the current version + 1 (Garage's own safety
// check).
func (c *Client) ApplyClusterLayout(ctx context.Context, version int64) error {
	if version < 1 {
		return fmt.Errorf("layout version must be at least 1, got %d", version)
	}
	return c.callWithPayload(ctx, "ApplyClusterLayout", applyLayoutRequest{Version: version}, nil)
}

// GetBucketInfo returns object count and size for the bucket with this
// exact ID. Read-only.
func (c *Client) GetBucketInfo(ctx context.Context, id string) (*BucketInfo, error) {
	if err := requireNonBlank("bucket id", id); err != nil {
		return nil, err
	}
	var info BucketInfo
	if err := c.callWithPayload(ctx, "GetBucketInfo", getBucketInfoRequest{ID: id}, &info); err != nil {
		return nil, err
	}
	return &info, nil
}
