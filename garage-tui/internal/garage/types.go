// Package garage wraps the `garage json-api` verbs Phase 1 needs, as typed
// Go structs. Field shapes were verified against a live v2.1.0 cluster this
// session (see PHASE_1_GARAGE_INSTALLER.md §1) — not guessed from docs.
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
