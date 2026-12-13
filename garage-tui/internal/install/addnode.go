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
	Cluster   string      `json:"cluster"`
	New       config.Node `json:"newNode"`
	NewFacts  Facts       `json:"newFacts"`
	NewAddr   string      `json:"newRpcAddr"`
	OldAddr   string      `json:"oldRpcAddr"`
	OldID     string      `json:"oldNodeId"`
	NewID     string      `json:"newNodeId,omitempty"`
	OldZone   string      `json:"oldZone"`
	NewZone   string      `json:"newZone"`
	Capacity  int64       `json:"capacityBytes"`
	Version   string      `json:"garageVersion"`
	Region    string      `json:"region"`
	Stamp     string      `json:"stamp"`
	Inventory *Inventory  `json:"inventoryBefore,omitempty"`
	// Canary is a throwaway bucket holding one object written before the
	// change, to prove old data reads back through both nodes. Its key is
	// deleted afterwards.
	Canary    *Canary         `json:"canary,omitempty"`
	Done      map[string]bool `json:"done"`
	StartedAt time.Time       `json:"startedAt"`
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

// redoIfSameID repairs a checkpoint written by a build that could record
// the running node's ID as the new node's too: the steps that used it are
// run again. They are all safe to repeat.
func (s *AddNodeState) redoIfSameID() bool {
	if s.NewID == "" || s.NewID != s.OldID {
		return false
	}
	s.NewID = ""
	for _, step := range []string{"start", "connect", "layout"} {
		delete(s.Done, step)
	}
	return true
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

// AddNode runs the operation against the two nodes.
type AddNode struct {
	Cluster  *config.GarageClusterFile
	State    *AddNodeState
	Old, New *Member
	Log      func(string)
}

func (a *AddNode) logf(format string, args ...any) {
	if a.Log != nil {
		a.Log(fmt.Sprintf(format, args...))
	}
}

// Steps returns the steps in order. Everything before "stop" leaves the
// running cluster serving; from "stop" it is down until "verify" passes.
func (a *AddNode) Steps() []AddNodeStep {
	return []AddNodeStep{
		{"prepare", "Write the new node's files and pull the image", a.prepare},
		{"canary", "Write a test object to read back afterwards", a.canary},
		{"stop", "Stop the running node (the service goes down here)", a.stop},
		{"backup", "Copy the node's metadata and config files", a.backup},
		{"reconfigure", "Move the old layout aside and set replication_factor = 2", a.reconfigure},
		{"start", "Start both nodes", a.start},
		{"connect", "Connect the two nodes", a.connect},
		{"layout", "Assign the new storage layout", a.layout},
		{"sync", "Copy the data to the new node", a.sync},
		{"verify", "Check nothing changed and both nodes serve the data", a.verify},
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
	toml, err := a.Old.cat(ctx, "garage.toml")
	if err != nil {
		return err
	}
	if _, err := ParseNodeToml(toml); err != nil {
		return err
	}
	w := a.New.Facts.Workdir
	q := sshexec.ShellQuote
	if _, err := a.New.exec(ctx, checkTimeout, fmt.Sprintf("mkdir -p %s %s && chmod 700 %s %s %s",
		q(a.New.file("data")), q(a.New.file("meta")), q(w), q(a.New.file("data")), q(a.New.file("meta")))); err != nil {
		return err
	}
	newToml := NewNodeToml(toml, 2, a.State.NewAddr, a.State.OldID+"@"+a.State.OldAddr)
	e := &Engine{Conn: a.New.Conn}
	if err := e.writeFile(ctx, a.New.file("garage.toml"), newToml); err != nil {
		return err
	}
	f := a.New.Facts
	compose := Compose(ComposeInput{GarageVersion: a.State.Version, DockerKind: f.DockerKind, UID: f.Identity.UID, GID: f.Identity.GID, Hostname: a.State.New.Host})
	if err := e.writeFile(ctx, a.New.file("docker-compose.yml"), compose); err != nil {
		return err
	}
	a.logf("wrote %s on %s; pulling %s:%s", w, a.New.Node.Host, Image, a.State.Version)
	_, err = a.New.exec(ctx, 15*time.Minute, f.composeCmd("pull --quiet"))
	return err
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
		inv, err := TakeInventory(ctx, a.Old.Garage)
		if err != nil {
			return err
		}
		a.State.Inventory = &inv
		if err := a.State.Save(); err != nil {
			return err
		}
	}
	g := a.Old.Garage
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
	s3, err := s3Client(a.Old.Conn, a.State.Region, c.KeyID, c.Secret)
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

func (a *AddNode) stop(ctx context.Context) error {
	_, err := a.Old.exec(ctx, 3*time.Minute, a.Old.Facts.composeCmd("stop"))
	if err == nil {
		a.logf("%s stopped", a.Old.Node.Host)
	}
	return err
}

func (a *AddNode) backupDir() string {
	return a.Old.file(path.Join("backups", "add-node-"+a.State.Stamp))
}

// backup copies meta/ while Garage is stopped, so the database copy is
// consistent. Object data isn't copied: blocks are immutable and nothing
// here deletes them.
func (a *AddNode) backup(ctx context.Context) error {
	q := sshexec.ShellQuote
	d := a.backupDir()
	// A half-made copy from an interrupted run is replaced.
	cmd := fmt.Sprintf("umask 077 && mkdir -p %s && rm -rf %s && cp -Rp %s %s && cp -p %s %s %s/ && test -f %s",
		q(d), q(path.Join(d, "meta")),
		q(a.Old.file("meta")), q(path.Join(d, "meta")),
		q(a.Old.file("garage.toml")), q(a.Old.file("docker-compose.yml")), q(d),
		q(path.Join(d, "meta", "cluster_layout")))
	if _, err := a.Old.exec(ctx, 10*time.Minute, cmd); err != nil {
		return fmt.Errorf("backup failed: %w", err)
	}
	a.logf("copied to %s on %s", d, a.Old.Node.Host)
	return nil
}

func (a *AddNode) reconfigure(ctx context.Context) error {
	q := sshexec.ShellQuote
	layout := a.Old.file("meta/cluster_layout")
	aside := layout + ".rf1-" + a.State.Stamp
	if _, err := a.Old.exec(ctx, checkTimeout, fmt.Sprintf("if [ -f %s ] && [ ! -f %s ]; then mv %s %s; fi", q(layout), q(aside), q(layout), q(aside))); err != nil {
		return err
	}
	toml, err := a.Old.cat(ctx, "garage.toml")
	if err != nil {
		return err
	}
	c, err := ParseNodeToml(toml)
	if err != nil {
		return err
	}
	if c.ReplicationFactor != 2 {
		e := &Engine{Conn: a.Old.Conn}
		if err := e.writeFile(ctx, a.Old.file("garage.toml"), SetReplicationFactor(toml, 2)); err != nil {
			return err
		}
	}
	a.logf("layout kept as %s; replication_factor = 2", path.Base(aside))
	return nil
}

func (a *AddNode) start(ctx context.Context) error {
	for _, m := range []*Member{a.Old, a.New} {
		if _, err := m.exec(ctx, 3*time.Minute, m.Facts.composeCmd("up -d")); err != nil {
			return err
		}
	}
	oldID, err := a.Old.waitSelf(ctx)
	if err != nil {
		return err
	}
	if oldID != a.State.OldID {
		return fmt.Errorf("%s came back with a different node ID: its metadata isn't the one that was there. Roll back", a.Old.Node.Host)
	}
	newID, err := a.New.waitSelf(ctx)
	if err != nil {
		return err
	}
	if newID == oldID {
		return fmt.Errorf("%s and %s report the same node ID: they must not share metadata", a.Old.Node.Host, a.New.Node.Host)
	}
	a.State.NewID = newID
	a.logf("both nodes are up")
	return nil
}

func (a *AddNode) connect(ctx context.Context) error {
	peer := a.State.NewID + "@" + a.State.NewAddr
	if _, err := a.Old.garageCLI(ctx, time.Minute, "node connect "+sshexec.ShellQuote(peer)); err != nil {
		return err
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		st, err := a.Old.Garage.GetClusterStatus(ctx)
		if err == nil {
			for _, n := range st.Nodes {
				if n.ID == a.State.NewID && n.IsUp {
					a.logf("%s sees %s", a.Old.Node.Host, a.New.Node.Host)
					return nil
				}
			}
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("the nodes didn't see each other within 60s: check port %d between them", Ports.RPC)
}

func (a *AddNode) layout(ctx context.Context) error {
	l, err := a.Old.Garage.GetClusterLayout(ctx)
	if err != nil {
		return err
	}
	if l.RoleFor(a.State.OldID) != nil && l.RoleFor(a.State.NewID) != nil {
		a.logf("both nodes already have a role, layout version %d", l.Version)
		return nil
	}
	var version int64
	for _, r := range []struct{ id, zone string }{{a.State.OldID, a.State.OldZone}, {a.State.NewID, a.State.NewZone}} {
		staged, err := a.Old.Garage.AssignRole(ctx, r.id, r.zone, a.State.Capacity)
		if err != nil {
			return err
		}
		version = staged.Version + 1
	}
	if err := a.Old.Garage.ApplyClusterLayout(ctx, version); err != nil {
		return err
	}
	a.logf("layout version %d applied: zones %s and %s, %d GiB each", version, a.State.OldZone, a.State.NewZone, a.State.Capacity>>30)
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

func (a *AddNode) sync(ctx context.Context) error {
	for _, what := range []string{"tables", "blocks"} {
		if _, err := a.Old.garageCLI(ctx, 2*time.Minute, "repair --all-nodes --yes "+what); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(syncTimeout)
	var last string
	// Two matching reads in a row: the counts can agree for a moment while
	// work is still being queued.
	matches := 0
	for time.Now().Before(deadline) {
		if err := sleep(ctx, 10*time.Second); err != nil {
			return err
		}
		o, err1 := a.stats(ctx, a.Old)
		n, err2 := a.stats(ctx, a.New)
		if err := errors.Join(err1, err2); err != nil {
			last, matches = err.Error(), 0
			continue
		}
		d := SyncDiff(o, n)
		if d == "" {
			if matches++; matches >= 2 {
				a.logf("both nodes hold the same %d objects and %d blocks", o.Items["object"], o.Blocks)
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
	h, err := a.Old.Garage.GetClusterHealth(ctx)
	if err != nil {
		return err
	}
	if h.Status != "healthy" || h.StorageNodesUp != 2 {
		return fmt.Errorf("cluster is %q with %d storage nodes up, want healthy with 2", h.Status, h.StorageNodesUp)
	}
	after, err := TakeInventory(ctx, a.Old.Garage)
	if err != nil {
		return err
	}
	if d := a.State.Inventory.Diff(after); d != "" {
		return fmt.Errorf("the cluster doesn't match what was there before: %s", d)
	}
	c := a.State.Canary
	for _, m := range []*Member{a.Old, a.New} {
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
	a.logf("%d buckets and %d keys match; cluster healthy, 2 nodes", len(a.State.Inventory.Buckets), len(a.State.Inventory.Keys))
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
	if s3, err := s3Client(a.Old.Conn, a.State.Region, c.KeyID, c.Secret); err == nil {
		_ = s3.RemoveObject(ctx, c.Bucket, canaryObject, minio.RemoveObjectOptions{})
	}
	if err := a.Old.Garage.DeleteKey(ctx, c.KeyID); err != nil {
		left = append(left, "key "+c.KeyID)
	}
	if err := a.Old.Garage.DeleteBucket(ctx, c.BucketID); err != nil {
		left = append(left, "bucket "+c.Bucket)
	}
	if len(left) > 0 {
		a.logf("note: delete these by hand: %s", strings.Join(left, ", "))
	}
}

// TwoNodeFile is the cluster file after adding the node.
func TwoNodeFile(before *config.GarageClusterFile, s *AddNodeState) *config.GarageClusterFile {
	out := *before
	out.DeploymentType = "dual"
	old := before.Nodes[0]
	// Monitoring pairs Garage's hostnames with these names.
	old.Name = old.Host
	added := s.New
	added.Name = added.Host
	out.Nodes = []config.Node{old, added}
	out.Cluster.ReplicationFactor = 2
	out.Cluster.Region = s.Region
	out.Cluster.GarageVersion = s.Version
	return &out
}

func (a *AddNode) record(ctx context.Context) error {
	p, err := config.Update(TwoNodeFile(a.Cluster, a.State))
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

// Rollback puts the single node back as it was when stopped. Anything
// written to the cluster since then is lost, so callers confirm first.
func (a *AddNode) Rollback(ctx context.Context) error {
	s, q := a.State, sshexec.ShellQuote
	// The new node is cleaned up if it can be; being unable to reach it must
	// not stop the old one from coming back.
	if err := a.removeNewNode(ctx); err != nil {
		a.logf("note: couldn't clean up %s (%v). Stop its garage container before trying again.", s.New.Host, err)
	}

	if s.Done["backup"] {
		if _, err := a.Old.exec(ctx, 3*time.Minute, a.Old.Facts.composeCmd("stop")); err != nil {
			return err
		}
		d := a.backupDir()
		meta, failed := a.Old.file("meta"), a.Old.file("meta.failed-"+s.Stamp)
		// The current meta is kept, once; a rerun only restores again.
		cmd := fmt.Sprintf("test -f %s && if [ ! -e %s ]; then mv %s %s; fi && rm -rf %s && cp -Rp %s %s && cp -p %s %s",
			q(path.Join(d, "meta", "cluster_layout")),
			q(failed), q(meta), q(failed),
			q(meta), q(path.Join(d, "meta")), q(meta),
			q(path.Join(d, "garage.toml")), q(a.Old.file("garage.toml")))
		if _, err := a.Old.exec(ctx, 10*time.Minute, cmd); err != nil {
			return fmt.Errorf("restoring the backup: %w", err)
		}
		a.logf("%s: metadata and garage.toml restored from %s", a.Old.Node.Host, d)
	}
	if _, err := a.Old.exec(ctx, 3*time.Minute, a.Old.Facts.composeCmd("up -d")); err != nil {
		return err
	}
	if _, err := a.Old.waitSelf(ctx); err != nil {
		return err
	}
	a.removeCanary(ctx)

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
	a.logf("%s is running as a single node again", a.Old.Node.Host)
	return s.remove()
}
