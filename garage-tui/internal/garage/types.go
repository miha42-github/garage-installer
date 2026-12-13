// Package garage wraps the `garage json-api` verbs Phase 1 needs, as typed
// Go structs. Field shapes were verified against a live v2.1.0 cluster this
// session (see docs/plans/PHASE_1_GARAGE_INSTALLER.md §1) — not guessed from docs.
package garage

import "time"

// Partition mirrors the dataPartition/metadataPartition object shape in
// GetClusterStatus's per-node entries.
type Partition struct {
	Available int64 `json:"available"`
	Total     int64 `json:"total"`
}

// UsedFraction returns the fraction of this partition in use, in [0,1].
// Returns 0 if Total is 0 (avoids a division-by-zero rather than NaN
// propagating into a rendered percentage).
func (p Partition) UsedFraction() float64 {
	if p.Total == 0 {
		return 0
	}
	return float64(p.Total-p.Available) / float64(p.Total)
}

// NodeRole mirrors GetClusterStatus's per-node "role" object.
type NodeRole struct {
	Capacity int64    `json:"capacity"`
	Tags     []string `json:"tags"`
	Zone     string   `json:"zone"`
}

// NodeStatus mirrors one entry of GetClusterStatus's "nodes" array.
//
// LastSeenSecsAgo is nil for the node being queried (a node doesn't report
// "seconds since I last saw myself") and a number for every other node —
// verified live: querying legacy-node-1 returns null for legacy-node-1's own
// entry and a number for legacy-node-2's, and vice versa.
type NodeStatus struct {
	Addr              string    `json:"addr"`
	DataPartition     Partition `json:"dataPartition"`
	Draining          bool      `json:"draining"`
	GarageVersion     string    `json:"garageVersion"`
	Hostname          string    `json:"hostname"`
	ID                string    `json:"id"`
	IsUp              bool      `json:"isUp"`
	LastSeenSecsAgo   *int64    `json:"lastSeenSecsAgo"`
	MetadataPartition Partition `json:"metadataPartition"`
	Role              NodeRole  `json:"role"`
}

// ClusterStatus is GetClusterStatus's response.
type ClusterStatus struct {
	LayoutVersion int          `json:"layoutVersion"`
	Nodes         []NodeStatus `json:"nodes"`
}

// ClusterHealth is GetClusterHealth's response.
type ClusterHealth struct {
	ConnectedNodes   int    `json:"connectedNodes"`
	KnownNodes       int    `json:"knownNodes"`
	Partitions       int    `json:"partitions"`
	PartitionsAllOk  int    `json:"partitionsAllOk"`
	PartitionsQuorum int    `json:"partitionsQuorum"`
	Status           string `json:"status"`
	StorageNodes     int    `json:"storageNodes"`
	StorageNodesUp   int    `json:"storageNodesUp"`
}

// Bucket is one entry of ListBuckets's response.
type Bucket struct {
	ID            string    `json:"id"`
	Created       time.Time `json:"created"`
	GlobalAliases []string  `json:"globalAliases"`
	LocalAliases  []string  `json:"localAliases"`
}

// DisplayName returns the bucket's first global alias, or its raw ID
// (truncated for readability) if it has none.
func (b Bucket) DisplayName() string {
	if len(b.GlobalAliases) > 0 {
		return b.GlobalAliases[0]
	}
	if len(b.ID) > 12 {
		return b.ID[:12] + "…"
	}
	return b.ID
}

// Key is one entry of ListKeys's response.
type Key struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Created    time.Time  `json:"created"`
	Expiration *time.Time `json:"expiration"`
	Expired    bool       `json:"expired"`
}

// --- Phase 2: mutating operations ---
//
// Every request/response shape below was confirmed against Garage's
// published OpenAPI v2 spec (https://garagehq.deuxfleurs.fr/api/garage-admin-v2.json)
// and, where noted, against a real server's validation error for an
// intentionally-incomplete payload — never by sending a "probably fine"
// payload and seeing what happens (see docs/plans/PHASE_2_GARAGE_INSTALLER.md §0 for
// why that's the one thing not to do here).

// createBucketRequest is CreateBucket's request body. GlobalAlias is the
// only field Phase 2 uses — Garage also supports LocalAlias (a
// key-scoped, non-global alias) and creating a bucket with no alias at
// all, neither of which Phase 2 exposes (docs/plans/PHASE_2_GARAGE_INSTALLER.md §1
// non-goals).
type createBucketRequest struct {
	GlobalAlias *string `json:"globalAlias"`
}

// deleteRequest is DeleteBucket's and DeleteKey's shared request shape —
// both take exactly one field, confirmed via each endpoint's own
// "missing field `id`" validation error.
type deleteRequest struct {
	ID string `json:"id"`
}

// createKeyRequest is CreateKey's request body (Garage's OpenAPI spec
// names the schema UpdateKeyRequestBody and reuses it for creation).
// Phase 2 only sets Name — expiration and the key-level createBucket
// permission are both out of scope (docs/plans/PHASE_2_GARAGE_INSTALLER.md §1).
type createKeyRequest struct {
	Name string `json:"name"`
}

// CreatedKey is CreateKey's response. SecretAccessKey is populated only
// on this call and on GetKeyInfo with show_secret=true — ListKeys never
// includes it. Note the field name split from Key.ID: this response uses
// "accessKeyId" where ListKeys uses "id" for the same value — a real
// inconsistency in Garage's own API across endpoints, not a typo here.
type CreatedKey struct {
	AccessKeyID     string    `json:"accessKeyId"`
	Name            string    `json:"name"`
	Created         time.Time `json:"created"`
	SecretAccessKey string    `json:"secretAccessKey"`
}

// BucketKeyPermission is the set of permission flags AllowBucketKey and
// DenyBucketKey operate on.
//
// Garage's own docs carry a disclaimer on both endpoints for a reason:
// these are NOT "set permissions to exactly this state" calls. A `true`
// flag is acted on (activated by Allow, deactivated by Deny); a `false`
// flag means "leave this permission's current value alone" — it does
// NOT mean "deactivate." To revoke read access, call
// DenyBucketKey(..., BucketKeyPermission{Read: true}) — calling
// AllowBucketKey(..., BucketKeyPermission{Read: false}) is a silent no-op.
type BucketKeyPermission struct {
	Read  bool `json:"read"`
	Write bool `json:"write"`
	Owner bool `json:"owner"`
}

// bucketKeyPermChangeRequest is AllowBucketKey's and DenyBucketKey's
// shared request shape.
type bucketKeyPermChangeRequest struct {
	BucketID    string              `json:"bucketId"`
	AccessKeyID string              `json:"accessKeyId"`
	Permissions BucketKeyPermission `json:"permissions"`
}

// LayoutRole is one entry of GetClusterLayout's "roles" array (OpenAPI
// LayoutNodeRole). Capacity is nil for gateway nodes.
type LayoutRole struct {
	ID       string   `json:"id"`
	Zone     string   `json:"zone"`
	Capacity *int64   `json:"capacity"`
	Tags     []string `json:"tags"`
}

// StagedRoleChange is one entry of GetClusterLayout's
// "stagedRoleChanges" (OpenAPI NodeRoleChange): either a removal or a new
// role for ID.
type StagedRoleChange struct {
	ID       string   `json:"id"`
	Remove   bool     `json:"remove,omitempty"`
	Zone     string   `json:"zone,omitempty"`
	Capacity *int64   `json:"capacity,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

// ClusterLayout is GetClusterLayout's response (the fields the installer
// uses).
type ClusterLayout struct {
	Version           int64              `json:"version"`
	Roles             []LayoutRole       `json:"roles"`
	StagedRoleChanges []StagedRoleChange `json:"stagedRoleChanges"`
}

// RoleFor returns the role assigned to node id in the current layout.
func (l ClusterLayout) RoleFor(id string) *LayoutRole {
	for i := range l.Roles {
		if l.Roles[i].ID == id {
			return &l.Roles[i]
		}
	}
	return nil
}

// assignRoleRequest is UpdateClusterLayout's request with one role
// assignment (OpenAPI UpdateClusterLayoutRequest/NodeRoleChangeRequest).
type assignRoleRequest struct {
	Roles []assignRole `json:"roles"`
}

type assignRole struct {
	ID       string   `json:"id"`
	Zone     string   `json:"zone"`
	Capacity int64    `json:"capacity"`
	Tags     []string `json:"tags"`
}

type applyLayoutRequest struct {
	Version int64 `json:"version"`
}

// BucketInfo is the part of GetBucketInfo's response the monitor uses:
// how much is stored in a bucket (Phase 4 ACTIVITY → Buckets).
type BucketInfo struct {
	ID                         string   `json:"id"`
	GlobalAliases              []string `json:"globalAliases"`
	Objects                    int64    `json:"objects"`
	Bytes                      int64    `json:"bytes"`
	UnfinishedUploads          int64    `json:"unfinishedUploads"`
	UnfinishedMultipartUploads int64    `json:"unfinishedMultipartUploads"`
	// Keys are the access keys with permissions on this bucket.
	Keys []BucketKeyGrant `json:"keys"`
}

// BucketKeyGrant is one key's permissions on a bucket, as GetBucketInfo
// lists them.
type BucketKeyGrant struct {
	AccessKeyID string              `json:"accessKeyId"`
	Permissions BucketKeyPermission `json:"permissions"`
}

// getBucketInfoRequest is GetBucketInfo's payload: the json-api CLI
// deserialises it into GetBucketInfoRequest{id, globalAlias, search}
// (Garage v2.6.0 src/api/admin/api.rs; the HTTP API takes the same as
// query parameters).
type getBucketInfoRequest struct {
	ID string `json:"id"`
}
