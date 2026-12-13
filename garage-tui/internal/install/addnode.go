package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/sshexec"
)

// Add-node grows a single-node cluster to two nodes (PHASE_3 §16.4, D12).
//
// Going from one copy of the data to two changes replication_factor, which
// Garage does not officially support on an existing cluster: the whole
// cluster stops, the layout file is moved aside and a new layout is made.
// So the metadata is copied first, nothing is deleted, every step is
// checkpointed, and Rollback puts the single node back.

// AddNodeState is the checkpoint of one add-node run, in
// ~/.garage-installer/state/<cluster>.addnode.json (0600).
type AddNodeState struct {
	Cluster  string      `json:"cluster"`
	New      config.Node `json:"newNode"`
	NewFacts Facts       `json:"newFacts"`
	NewAddr  string      `json:"newRpcAddr"`
	NewID    string      `json:"newNodeId,omitempty"`
	NewZone  string      `json:"newZone"`
	// Peers are the nodes that were there before, in cluster-file order.
	Peers     []ExistingNode `json:"existingNodes"`
	Capacity  int64          `json:"capacityBytes"`
	Version   string         `json:"garageVersion"`
	Region    string         `json:"region"`
	Stamp     string         `json:"stamp"`
	Inventory *Inventory     `json:"inventoryBefore,omitempty"`
	// Canary is a throwaway bucket holding one object written before the
	// change, to prove old data reads back through both nodes. Its key is
	// deleted afterwards.
	Canary *Canary `json:"canary,omitempty"`
	// Frozen are the write permissions taken away for the run, to give back.
	Frozen    []WriteGrant    `json:"frozenWrites,omitempty"`
	Done      map[string]bool `json:"done"`
	StartedAt time.Time       `json:"startedAt"`
}

// ExistingNode is what an existing node had before the change.
type ExistingNode struct {
	ID       string `json:"nodeId"`
	Addr     string `json:"rpcAddr"`
	Zone     string `json:"zone"`
	Capacity int64  `json:"capacityBytes"`
}

// Replicas is the copy count, and node count, once the node has joined.
func (s *AddNodeState) Replicas() int { return len(s.Peers) + 1 }

// WriteGrant is one key's write permission on one bucket.
type WriteGrant struct {
	BucketID string `json:"bucketId"`
	KeyID    string `json:"accessKeyId"`
}

// Canary is the test object written before the change.
type Canary struct {
	BucketID, Bucket, KeyID, Secret string
}

// Inventory is what must be the same after the change as before it.
type Inventory struct {
	Buckets []BucketCount `json:"buckets"`
	Keys    []string      `json:"keys"`
}

// BucketCount is one bucket's identity and contents.
type BucketCount struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Objects int64  `json:"objects"`
	Bytes   int64  `json:"bytes"`
}

// Diff says how after differs from before, or "" if it doesn't.
func (before Inventory) Diff(after Inventory) string {
	var d []string
	have := map[string]BucketCount{}
	for _, b := range after.Buckets {
		have[b.ID] = b
	}
	for _, b := range before.Buckets {
		a, ok := have[b.ID]
		switch {
		case !ok:
			d = append(d, "bucket "+b.Name+" is missing")
		case a.Objects != b.Objects || a.Bytes != b.Bytes:
			d = append(d, fmt.Sprintf("bucket %s had %d objects (%d bytes), now %d (%d)", b.Name, b.Objects, b.Bytes, a.Objects, a.Bytes))
		}
	}
	keys := map[string]bool{}
	for _, k := range after.Keys {
		keys[k] = true
	}
	for _, k := range before.Keys {
		if !keys[k] {
			d = append(d, "key "+k+" is missing")
		}
	}
	return strings.Join(d, "; ")
}

func addNodeStatePath(cluster string) (string, error) {
	p, err := StatePath(cluster) // validates the name
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), cluster+".addnode.json"), nil
}

// LoadAddNodeState returns the unfinished run for cluster, or (nil, nil).
func LoadAddNodeState(cluster string) (*AddNodeState, error) {
	p, err := addNodeStatePath(cluster)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s AddNodeState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", p, err)
	}
	if s.Done == nil {
		s.Done = map[string]bool{}
	}
	return &s, nil
}

// Save writes the checkpoint atomically, mode 0600.
func (s *AddNodeState) Save() error {
	p, err := addNodeStatePath(s.Cluster)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeLocalSecret(p, b)
}

func (s *AddNodeState) remove() error {
	p, err := addNodeStatePath(s.Cluster)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// writeLocalSecret writes a 0600 file under ~/.garage-installer atomically.
func writeLocalSecret(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-*") // created 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// clusterBackupPath is the local copy of the cluster file taken before the
// change. It sits outside clusters/ so it isn't listed as a cluster.
func (s *AddNodeState) clusterBackupPath() (string, error) {
	base, err := config.BaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "backups", s.Cluster+".before-add-node-"+s.Stamp+".json"), nil
}

// Member is one node the operation talks to.
type Member struct {
	Node   config.Node
	Conn   Conn
	Garage *garage.Client
	Facts  *Facts // DockerBin, DockerHost, Workdir and compose form
}

func (m *Member) exec(ctx context.Context, timeout time.Duration, cmd string) (string, error) {
	out, err := run(ctx, m.Conn, timeout, cmd)
	if err != nil {
		return out, fmt.Errorf("%s: %s", m.Node.Host, TruncateOneLine(remoteErr(err), 300))
	}
	return out, nil
}

func (m *Member) file(name string) string { return path.Join(m.Facts.Workdir, name) }

func (m *Member) cat(ctx context.Context, name string) (string, error) {
	return m.exec(ctx, checkTimeout, "cat "+sshexec.ShellQuote(m.file(name)))
}

// garageCLI runs the garage command inside the node's container.
func (m *Member) garageCLI(ctx context.Context, timeout time.Duration, args string) (string, error) {
	return m.exec(ctx, timeout, m.Facts.dockerCmd("exec garage /garage "+args))
}

// waitSelf waits for the node's Garage to answer and returns its full ID.
// The ID comes from `garage node id` on that node. GetClusterStatus can't
// tell which entry is the node asked: a peer it has only just connected to
// also has no "last seen" time.
func (m *Member) waitSelf(ctx context.Context) (string, error) {
	deadline := time.Now().Add(90 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		_, err := m.Garage.GetClusterStatus(ctx)
		if err == nil {
			var out, id string
			if out, err = m.garageCLI(ctx, checkTimeout, "node id -q"); err == nil {
				if id, err = ParseNodeID(out); err == nil {
					return id, nil
				}
			}
		}
		last = err
		if err := sleep(ctx, 2*time.Second); err != nil {
			return "", err
		}
	}
	logs, _ := run(ctx, m.Conn, checkTimeout, m.Facts.dockerCmd("logs --tail 15 garage 2>&1"))
	return "", fmt.Errorf("%s: Garage didn't come up within 90s (%v). Container log: %s", m.Node.Host, TruncateOneLine(remoteErr(last), 150), TruncateOneLine(logs, 400))
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// AddNode runs the operation against the existing nodes and the new one.
type AddNode struct {
	Cluster *config.GarageClusterFile
	State   *AddNodeState
	Old     []*Member
	New     *Member
	Log     func(string)
}

func (a *AddNode) all() []*Member { return append(append([]*Member{}, a.Old...), a.New) }

func (a *AddNode) logf(format string, args ...any) {
	if a.Log != nil {
		a.Log(fmt.Sprintf(format, args...))
	}
}

// Steps returns the steps in order. Everything before "stop" leaves the
// running cluster serving; from "stop" it is down until it is started again,
// and unproven until "verify" passes.
func (a *AddNode) Steps() []AddNodeStep {
	return []AddNodeStep{
		{"prepare", "Write the new node's files and pull the image", a.prepare},
		{"freeze", "Refuse writes: take write permission from every key", a.freeze},
		{"canary", "Write a test object to read back afterwards", a.canary},
		{"stop", "Stop the running nodes (the service goes down here)", a.stop},
		{"backup", "Copy each node's metadata and config files", a.backup},
		{"reconfigure", fmt.Sprintf("Move the old layout aside and set replication_factor = %d", a.State.Replicas()), a.reconfigure},
		{"start", "Start every node", a.start},
		{"connect", "Connect the new node", a.connect},
		{"layout", "Assign the new storage layout", a.layout},
		{"sync", "Copy the data to the new node", a.sync},
		{"verify", "Check nothing changed and every node serves the data", a.verify},
		{"settle", "Give the new node the normal request timeout again", a.settle},
		{"unfreeze", "Allow writes again", a.unfreeze},
		{"record", "Update the cluster config file", a.record},
	}
}

// AddNodeStep is one resumable add-node step.
type AddNodeStep struct {
	Name, Title string
	run         func(ctx context.Context) error
}

// Run executes the step unless an earlier run finished it.
func (st AddNodeStep) Run(ctx context.Context, a *AddNode) error {
	if a.State.Done[st.Name] {
		a.logf("already done in an earlier run, skipping")
		return nil
	}
	if err := st.run(ctx); err != nil {
		return err
	}
	a.State.Done[st.Name] = true
	return a.State.Save()
}

// prepare reads the running node's files each time it is needed, so the
// secrets are never stored in the checkpoint.
func (a *AddNode) prepare(ctx context.Context) error {
	first := a.Old[0]
	toml, err := first.cat(ctx, "garage.toml")
	if err != nil {
		return err
	}
	w := a.New.Facts.Workdir
	q := sshexec.ShellQuote
	if _, err := a.New.exec(ctx, checkTimeout, fmt.Sprintf("mkdir -p %s %s && chmod 700 %s %s %s",
		q(a.New.file("data")), q(a.New.file("meta")), q(w), q(a.New.file("data")), q(a.New.file("meta")))); err != nil {
		return err
	}
	var peers []string
	for _, p := range a.State.Peers {
		peers = append(peers, p.ID+"@"+p.Addr)
	}
	newToml := ShortenTimeout(NewNodeToml(toml, a.State.Replicas(), a.State.NewAddr, peers...))
	e := &Engine{Conn: a.New.Conn}
	if err := e.writeFile(ctx, a.New.file("garage.toml"), newToml); err != nil {
		return err
	}
	f := a.New.Facts
	compose := Compose(ComposeInput{GarageVersion: a.State.Version, DockerKind: f.DockerKind, UID: f.Identity.UID, GID: f.Identity.GID, Hostname: a.State.New.Host})
	if a.Cluster.AdoptedFrom != "" {
		theirs, err := first.cat(ctx, "docker-compose.yml")
		if err != nil {
			return err
		}
		compose = CopiedCompose(theirs, f.Identity.UID, f.Identity.GID)
	}
	if err := e.writeFile(ctx, a.New.file("docker-compose.yml"), compose); err != nil {
		return err
	}
	// Checked while the cluster is still serving: a compose file copied from
	// another node must not put this one's data somewhere else.
	resolved, err := a.New.exec(ctx, time.Minute, f.composeCmd("config --format json"))
	if err != nil {
		return err
	}
	if err := VolumesInWorkdir([]byte(resolved), w); err != nil {
		return fmt.Errorf("%s: %w", a.New.Node.Host, err)
	}
	a.logf("wrote %s on %s; pulling %s:%s", w, a.New.Node.Host, Image, a.State.Version)
	_, err = a.New.exec(ctx, 15*time.Minute, f.composeCmd("pull --quiet"))
	return err
}

// VolumesInWorkdir checks that the garage service in `docker compose config
// --format json` mounts its config, metadata and data from workdir.
func VolumesInWorkdir(configJSON []byte, workdir string) error {
	var file struct {
		Services map[string]struct {
			Volumes []struct{ Source, Target string }
		}
	}
	if err := json.Unmarshal(configJSON, &file); err != nil {
		return fmt.Errorf("reading the compose file: %w", err)
	}
	want := map[string]string{
		"/etc/garage.toml":     path.Join(workdir, "garage.toml"),
		"/var/lib/garage/meta": path.Join(workdir, "meta"),
		"/var/lib/garage/data": path.Join(workdir, "data"),
	}
	got := file.Services["garage"].Volumes
	if len(got) != len(want) {
		return fmt.Errorf("the compose file has %d volumes, expected %d", len(got), len(want))
	}
	for _, v := range got {
		if want[v.Target] == "" || path.Clean(v.Source) != want[v.Target] {
			return fmt.Errorf("the compose file mounts %s from %q, not from %s: use --workdir to match it", v.Target, v.Source, workdir)
		}
	}
	return nil
}

const canaryObject = "add-node-canary.txt"

func canaryBody(bucket string) []byte { return []byte("garage-tui add-node canary " + bucket + "\n") }

// s3Client talks S3 to one node through its SSH connection.
func s3Client(conn Conn, region, keyID, secret string) (*minio.Client, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", Ports.S3)
	return minio.New(addr, &minio.Options{
		Creds:        credentials.NewStaticV4(keyID, secret, ""),
		Region:       region,
		BucketLookup: minio.BucketLookupPath,
		Transport: &http.Transport{DialContext: func(_ context.Context, network, _ string) (net.Conn, error) {
			return conn.Dial(network, addr)
		}},
	})
}

func (a *AddNode) canary(ctx context.Context) error {
	// Taken again here, as late as possible but before the canary exists, so
	// the canary isn't in it.
	if a.State.Canary == nil {
		inv, err := TakeInventory(ctx, a.Old[0].Garage)
		if err != nil {
			return err
		}
		a.State.Inventory = &inv
		if err := a.State.Save(); err != nil {
			return err
		}
	}
	g := a.Old[0].Garage
	if a.State.Canary == nil {
		name := "garage-tui-canary-" + strings.ToLower(a.State.Stamp)
		b, err := g.CreateBucket(ctx, name)
		if err != nil {
			return fmt.Errorf("create canary bucket: %w", err)
		}
		k, err := g.CreateKey(ctx, name)
		if err != nil {
			_ = g.DeleteBucket(ctx, b.ID)
			return fmt.Errorf("create canary key: %w", err)
		}
		a.State.Canary = &Canary{BucketID: b.ID, Bucket: name, KeyID: k.AccessKeyID, Secret: k.SecretAccessKey}
		if err := a.State.Save(); err != nil {
			return err
		}
	}
	c := a.State.Canary
	if err := g.AllowBucketKey(ctx, c.BucketID, c.KeyID, garage.BucketKeyPermission{Read: true, Write: true}); err != nil {
		return fmt.Errorf("grant canary key: %w", err)
	}
	s3, err := s3Client(a.Old[0].Conn, a.State.Region, c.KeyID, c.Secret)
	if err != nil {
		return err
	}
	body := canaryBody(c.Bucket)
	for attempt := 0; ; attempt++ {
		_, err = s3.PutObject(ctx, c.Bucket, canaryObject, bytes.NewReader(body), int64(len(body)), minio.PutObjectOptions{ContentType: "text/plain"})
		if err == nil {
			break
		}
		if attempt >= 4 {
			return fmt.Errorf("S3 put of the canary: %w", err)
		}
		if err := sleep(ctx, time.Second); err != nil {
			return err
		}
	}
	a.logf("%d buckets and %d keys recorded; canary object written", len(a.State.Inventory.Buckets), len(a.State.Inventory.Keys))
	return nil
}

// TakeInventory lists every bucket with its contents, and every key.
func TakeInventory(ctx context.Context, g *garage.Client) (Inventory, error) {
	var inv Inventory
	buckets, err := g.ListBuckets(ctx)
	if err != nil {
		return inv, err
	}
	for _, b := range buckets {
		info, err := g.GetBucketInfo(ctx, b.ID)
		if err != nil {
			return inv, err
		}
		inv.Buckets = append(inv.Buckets, BucketCount{ID: b.ID, Name: b.DisplayName(), Objects: info.Objects, Bytes: info.Bytes})
	}
	keys, err := g.ListKeys(ctx)
	if err != nil {
		return inv, err
	}
	for _, k := range keys {
		inv.Keys = append(inv.Keys, k.ID)
	}
	sort.Strings(inv.Keys)
	return inv, nil
}

// freeze makes the cluster read-only for S3 clients, so that what verify
// compares can't change under it: Garage has no switch for that, so every
// key's write permission is removed and recorded.
func (a *AddNode) freeze(ctx context.Context) error {
	// A run resumed from before this step existed has already stopped the
	// nodes; there is nothing to freeze then.
	if a.State.Done["stop"] {
		return nil
	}
	g := a.Old[0].Garage
	if a.State.Frozen == nil {
		buckets, err := g.ListBuckets(ctx)
		if err != nil {
			return err
		}
		grants := []WriteGrant{}
		for _, b := range buckets {
			info, err := g.GetBucketInfo(ctx, b.ID)
			if err != nil {
				return err
			}
			for _, k := range info.Keys {
				if k.Permissions.Write {
					grants = append(grants, WriteGrant{BucketID: b.ID, KeyID: k.AccessKeyID})
				}
			}
		}
		// Saved before anything is removed, so it can always be given back.
		a.State.Frozen = grants
		if err := a.State.Save(); err != nil {
			return err
		}
	}
	for _, w := range a.State.Frozen {
		if err := g.DenyBucketKey(ctx, w.BucketID, w.KeyID, garage.BucketKeyPermission{Write: true}); err != nil {
			return fmt.Errorf("removing write permission: %w", err)
		}
	}
	a.logf("%d write permission(s) removed; reads carry on", len(a.State.Frozen))
	return nil
}

// unfreeze gives back what freeze removed. The cluster may only just have
// started, so each grant is retried for a while.
func (a *AddNode) unfreeze(ctx context.Context) error {
	g := a.Old[0].Garage
	for _, w := range a.State.Frozen {
		var err error
		for attempt := 0; attempt < 10; attempt++ {
			if err = g.AllowBucketKey(ctx, w.BucketID, w.KeyID, garage.BucketKeyPermission{Write: true}); err == nil {
				break
			}
			if serr := sleep(ctx, 3*time.Second); serr != nil {
				return serr
			}
		}
		if err != nil {
			return fmt.Errorf("giving key %s write permission on bucket %.16s back: %w", w.KeyID, w.BucketID, err)
		}
	}
	a.logf("%d write permission(s) given back", len(a.State.Frozen))
	return nil
}

// settle removes the short timeout from the new node and restarts it.
func (a *AddNode) settle(ctx context.Context) error {
	toml, err := a.New.cat(ctx, "garage.toml")
	if err != nil {
		return err
	}
	normal := RestoreTimeout(toml)
	if normal == toml {
		return nil
	}
	e := &Engine{Conn: a.New.Conn}
	if err := e.writeFile(ctx, a.New.file("garage.toml"), normal); err != nil {
		return err
	}
	for _, cmd := range []string{"stop", "up -d"} {
		if _, err := a.New.exec(ctx, 3*time.Minute, a.New.Facts.composeCmd(cmd)); err != nil {
			return err
		}
	}
	if _, err := a.New.waitSelf(ctx); err != nil {
		return err
	}
	n := a.State.Replicas()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		h, err := a.Old[0].Garage.GetClusterHealth(ctx)
		if err == nil && h.Status == "healthy" && h.StorageNodesUp == n {
			a.logf("%s restarted; cluster healthy, %d nodes", a.New.Node.Host, n)
			return nil
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("the cluster didn't return to healthy after restarting %s", a.New.Node.Host)
}

func (a *AddNode) stop(ctx context.Context) error {
	for _, m := range a.Old {
		if _, err := m.exec(ctx, 3*time.Minute, m.Facts.composeCmd("stop")); err != nil {
			return err
		}
		a.logf("%s stopped", m.Node.Host)
	}
	return nil
}

func (a *AddNode) backupDir(m *Member) string {
	return m.file(path.Join("backups", "add-node-"+a.State.Stamp))
}

// backup copies meta/ while Garage is stopped, so the database copy is
// consistent. Object data isn't copied: blocks are immutable and nothing
// here deletes them.
func (a *AddNode) backup(ctx context.Context) error {
	q := sshexec.ShellQuote
	for _, m := range a.Old {
		d := a.backupDir(m)
		// A half-made copy from an interrupted run is replaced.
		cmd := fmt.Sprintf("umask 077 && mkdir -p %s && rm -rf %s && cp -Rp %s %s && cp -p %s %s %s/ && test -f %s",
			q(d), q(path.Join(d, "meta")),
			q(m.file("meta")), q(path.Join(d, "meta")),
			q(m.file("garage.toml")), q(m.file("docker-compose.yml")), q(d),
			q(path.Join(d, "meta", "cluster_layout")))
		if _, err := m.exec(ctx, 10*time.Minute, cmd); err != nil {
			return fmt.Errorf("backup failed: %w", err)
		}
		a.logf("copied to %s on %s", d, m.Node.Host)
	}
	return nil
}

// reconfigure changes every existing node: replication_factor must be the
// same everywhere, and each keeps its own layout file aside.
func (a *AddNode) reconfigure(ctx context.Context) error {
	q := sshexec.ShellQuote
	rf := a.State.Replicas()
	for _, m := range a.Old {
		layout := m.file("meta/cluster_layout")
		aside := fmt.Sprintf("%s.rf%d-%s", layout, rf-1, a.State.Stamp)
		if _, err := m.exec(ctx, checkTimeout, fmt.Sprintf("if [ -f %s ] && [ ! -f %s ]; then mv %s %s; fi", q(layout), q(aside), q(layout), q(aside))); err != nil {
			return err
		}
		toml, err := m.cat(ctx, "garage.toml")
		if err != nil {
			return err
		}
		c, err := parseToml(toml)
		if err != nil {
			return fmt.Errorf("%s: %w", m.Node.Host, err)
		}
		if c.ReplicationFactor != rf {
			if err := rewriteFile(ctx, m.Conn, m.file("garage.toml"), SetReplicationFactor(toml, rf)); err != nil {
				return err
			}
		}
		a.logf("%s: layout kept as %s; replication_factor = %d", m.Node.Host, path.Base(aside), rf)
	}
	return nil
}

func (a *AddNode) start(ctx context.Context) error {
	for _, m := range a.all() {
		if _, err := m.exec(ctx, 3*time.Minute, m.Facts.composeCmd("up -d")); err != nil {
			return err
		}
	}
	seen := map[string]string{}
	for i, m := range a.Old {
		id, err := m.waitSelf(ctx)
		if err != nil {
			return err
		}
		if id != a.State.Peers[i].ID {
			return fmt.Errorf("%s came back with a different node ID: its metadata isn't the one that was there. Roll back", m.Node.Host)
		}
		seen[id] = m.Node.Host
	}
	newID, err := a.New.waitSelf(ctx)
	if err != nil {
		return err
	}
	if other, ok := seen[newID]; ok {
		return fmt.Errorf("%s and %s report the same node ID: they must not share metadata", other, a.New.Node.Host)
	}
	a.State.NewID = newID
	a.logf("every node is up")
	return nil
}

func (a *AddNode) connect(ctx context.Context) error {
	peer := a.State.NewID + "@" + a.State.NewAddr
	for _, m := range a.Old {
		if _, err := m.garageCLI(ctx, time.Minute, "node connect "+sshexec.ShellQuote(peer)); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		st, err := a.Old[0].Garage.GetClusterStatus(ctx)
		if err == nil {
			up := 0
			for _, n := range st.Nodes {
				if n.IsUp {
					up++
				}
			}
			if up == a.State.Replicas() {
				a.logf("%d nodes see each other", up)
				return nil
			}
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("the nodes didn't see each other within 60s: check port %d between them", Ports.RPC)
}

func (a *AddNode) layout(ctx context.Context) error {
	g := a.Old[0].Garage
	l, err := g.GetClusterLayout(ctx)
	if err != nil {
		return err
	}
	s := a.State
	roles := append(append([]ExistingNode{}, s.Peers...), ExistingNode{ID: s.NewID, Zone: s.NewZone, Capacity: s.Capacity})
	missing := 0
	for _, r := range roles {
		if l.RoleFor(r.ID) == nil {
			missing++
		}
	}
	if missing == 0 {
		a.logf("every node already has a role, layout version %d", l.Version)
		return nil
	}
	var version int64
	var zones []string
	for _, r := range roles {
		staged, err := g.AssignRole(ctx, r.ID, r.Zone, r.Capacity)
		if err != nil {
			return err
		}
		version = staged.Version + 1
		zones = append(zones, fmt.Sprintf("%s %d GiB", r.Zone, r.Capacity>>30))
	}
	if err := g.ApplyClusterLayout(ctx, version); err != nil {
		return err
	}
	a.logf("layout version %d applied: %s", version, strings.Join(zones, ", "))
	return nil
}

func (a *AddNode) stats(ctx context.Context, m *Member) (TableStats, error) {
	out, err := m.garageCLI(ctx, time.Minute, "stats")
	if err != nil {
		return TableStats{}, err
	}
	return ParseStats(out)
}

// syncTimeout bounds the wait for the new node to catch up. A rerun waits
// again, so a large cluster only needs the command repeated.
const syncTimeout = 30 * time.Minute

// behind says how the nodes' copies differ, or "" when they all match the
// first one.
func (a *AddNode) behind(ctx context.Context, nodes []*Member) (string, TableStats, error) {
	first, err := a.stats(ctx, nodes[0])
	if err != nil {
		return "", first, err
	}
	var diffs []string
	for _, m := range nodes[1:] {
		other, err := a.stats(ctx, m)
		if err != nil {
			return "", first, err
		}
		if d := SyncDiff(first, other); d != "" {
			diffs = append(diffs, m.Node.Host+": "+d)
		}
	}
	return strings.Join(diffs, "; "), first, nil
}

func (a *AddNode) sync(ctx context.Context) error {
	for _, what := range []string{"tables", "blocks"} {
		if _, err := a.Old[0].garageCLI(ctx, 2*time.Minute, "repair --all-nodes --yes "+what); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(syncTimeout)
	var last string
	a.logf("the new node starts fetching blocks about a minute after it learns of them")
	// Two matching reads in a row: the counts can agree for a moment while
	// work is still being queued.
	matches := 0
	for time.Now().Before(deadline) {
		if err := sleep(ctx, 10*time.Second); err != nil {
			return err
		}
		d, first, err := a.behind(ctx, a.all())
		if err != nil {
			last, matches = err.Error(), 0
			continue
		}
		if d == "" {
			if matches++; matches >= 2 {
				a.logf("every node holds the same %d objects and %d blocks", first.Items["object"], first.Blocks)
				return nil
			}
			continue
		}
		matches = 0
		if d != last {
			a.logf("waiting: %s", d)
			last = d
		}
	}
	return fmt.Errorf("the new node hadn't caught up after %s (%s); run the same command again to keep waiting", syncTimeout, last)
}

func (a *AddNode) verify(ctx context.Context) error {
	h, err := a.Old[0].Garage.GetClusterHealth(ctx)
	if err != nil {
		return err
	}
	n := a.State.Replicas()
	if h.Status != "healthy" || h.StorageNodesUp != n {
		return fmt.Errorf("cluster is %q with %d storage nodes up, want healthy with %d", h.Status, h.StorageNodesUp, n)
	}
	after, err := TakeInventory(ctx, a.Old[0].Garage)
	if err != nil {
		return err
	}
	if d := a.State.Inventory.Diff(after); d != "" {
		return fmt.Errorf("the cluster doesn't match what was there before: %s", d)
	}
	c := a.State.Canary
	for _, m := range a.all() {
		s3, err := s3Client(m.Conn, a.State.Region, c.KeyID, c.Secret)
		if err != nil {
			return err
		}
		obj, err := s3.GetObject(ctx, c.Bucket, canaryObject, minio.GetObjectOptions{})
		if err != nil {
			return fmt.Errorf("reading the canary through %s: %w", m.Node.Host, err)
		}
		got, err := io.ReadAll(obj)
		obj.Close()
		if err != nil || !bytes.Equal(got, canaryBody(c.Bucket)) {
			return fmt.Errorf("reading the canary through %s: got %d bytes, %v", m.Node.Host, len(got), err)
		}
		a.logf("test object read back through %s", m.Node.Host)
	}
	a.removeCanary(ctx)
	a.logf("%d buckets and %d keys match; cluster healthy, %d nodes", len(a.State.Inventory.Buckets), len(a.State.Inventory.Keys), n)
	return nil
}

// removeCanary is best effort: a leftover test bucket doesn't fail the run.
func (a *AddNode) removeCanary(ctx context.Context) {
	c := a.State.Canary
	if c == nil {
		return
	}
	var left []string
	// A bucket with an object in it can't be deleted.
	if s3, err := s3Client(a.Old[0].Conn, a.State.Region, c.KeyID, c.Secret); err == nil {
		_ = s3.RemoveObject(ctx, c.Bucket, canaryObject, minio.RemoveObjectOptions{})
	}
	if err := a.Old[0].Garage.DeleteKey(ctx, c.KeyID); err != nil {
		left = append(left, "key "+c.KeyID)
	}
	if err := a.Old[0].Garage.DeleteBucket(ctx, c.BucketID); err != nil {
		left = append(left, "bucket "+c.Bucket)
	}
	if len(left) > 0 {
		a.logf("note: delete these by hand: %s", strings.Join(left, ", "))
	}
}

// GrownFile is the cluster file after adding the node.
func GrownFile(before *config.GarageClusterFile, s *AddNodeState) *config.GarageClusterFile {
	out := *before
	// A rerun of "record" starts from a file that may already list the node.
	nodes := append([]config.Node{}, before.Nodes[:len(s.Peers)]...)
	// Monitoring pairs Garage's hostnames with these names.
	for i := range nodes {
		nodes[i].Name = nodes[i].Host
	}
	added := s.New
	added.Name = added.Host
	out.Nodes = append(nodes, added)
	out.DeploymentType = map[int]string{2: "dual", 3: "triple"}[s.Replicas()]
	out.Cluster.ReplicationFactor = s.Replicas()
	out.Cluster.Region = s.Region
	out.Cluster.GarageVersion = s.Version
	return &out
}

func (a *AddNode) record(ctx context.Context) error {
	p, err := config.Update(GrownFile(a.Cluster, a.State))
	if err != nil {
		return err
	}
	a.logf("updated %s", p)
	return nil
}

// removeNewNode stops the new node and moves its files aside.
func (a *AddNode) removeNewNode(ctx context.Context) error {
	if a.New == nil {
		return errors.New("not reachable")
	}
	q := sshexec.ShellQuote
	there, err := a.New.exec(ctx, checkTimeout, "if [ -f "+q(a.New.file("docker-compose.yml"))+" ]; then echo yes; fi")
	if err != nil || strings.TrimSpace(there) != "yes" {
		return err
	}
	if _, err := a.New.exec(ctx, 3*time.Minute, a.New.Facts.composeCmd("down")); err != nil {
		return err
	}
	aside := a.New.Facts.Workdir + ".rolled-back-" + a.State.Stamp
	if _, err := a.New.exec(ctx, checkTimeout, fmt.Sprintf("mv %s %s", q(a.New.Facts.Workdir), q(aside))); err != nil {
		return err
	}
	a.logf("%s: stopped, its files moved to %s", a.New.Node.Host, aside)
	return nil
}

// Rollback puts the existing nodes back as they were when stopped. Anything
// written to the cluster since then is lost, so callers confirm first.
func (a *AddNode) Rollback(ctx context.Context) error {
	s, q := a.State, sshexec.ShellQuote
	// The new node is cleaned up if it can be; being unable to reach it must
	// not stop the others from coming back.
	if err := a.removeNewNode(ctx); err != nil {
		a.logf("note: couldn't clean up %s (%v). Stop its garage container before trying again.", s.New.Host, err)
	}

	if s.Done["backup"] {
		// Every node stops before any is restored: they must never run with
		// different copy counts.
		for _, m := range a.Old {
			if _, err := m.exec(ctx, 3*time.Minute, m.Facts.composeCmd("stop")); err != nil {
				return err
			}
		}
		for _, m := range a.Old {
			d := a.backupDir(m)
			meta, failed := m.file("meta"), m.file("meta.failed-"+s.Stamp)
			// The current meta is kept, once; a rerun only restores again.
			cmd := fmt.Sprintf("test -f %s && if [ ! -e %s ]; then mv %s %s; fi && rm -rf %s && cp -Rp %s %s && cp -p %s %s",
				q(path.Join(d, "meta", "cluster_layout")),
				q(failed), q(meta), q(failed),
				q(meta), q(path.Join(d, "meta")), q(meta),
				q(path.Join(d, "garage.toml")), q(m.file("garage.toml")))
			if _, err := m.exec(ctx, 10*time.Minute, cmd); err != nil {
				return fmt.Errorf("restoring the backup: %w", err)
			}
			a.logf("%s: metadata and garage.toml restored from %s", m.Node.Host, d)
		}
	}
	for _, m := range a.Old {
		if _, err := m.exec(ctx, 3*time.Minute, m.Facts.composeCmd("up -d")); err != nil {
			return err
		}
	}
	for _, m := range a.Old {
		if _, err := m.waitSelf(ctx); err != nil {
			return err
		}
	}
	a.removeCanary(ctx)
	// The restored metadata may be from after writes were refused.
	if err := a.unfreeze(ctx); err != nil {
		return err
	}

	backup, err := s.clusterBackupPath()
	if err != nil {
		return err
	}
	old, err := config.Load(backup)
	if err != nil {
		return err
	}
	if _, err := config.Update(old); err != nil {
		return err
	}
	a.logf("the cluster is back to %d node(s), as before", len(a.Old))
	return s.remove()
}
