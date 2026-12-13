package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/sshexec"
)

// Upgrade changes the Garage version of a running cluster within one major
// version, one node at a time (PHASE_3 §16.4, C5).
//
// Garage 2.5 and later can't be downgraded once a node has run them, so each
// node's metadata is copied while it is stopped, just before its image
// changes, and Rollback restores that copy. A node's copy is only ever taken
// while its compose file still names the old version.

// UpgradeState is the checkpoint of one upgrade, in
// ~/.garage-installer/state/<cluster>.upgrade.json (0600).
type UpgradeState struct {
	Cluster   string          `json:"cluster"`
	From      string          `json:"fromVersion"`
	To        string          `json:"toVersion"`
	Region    string          `json:"region"`
	Stamp     string          `json:"stamp"`
	Inventory *Inventory      `json:"inventoryBefore,omitempty"`
	Canary    *Canary         `json:"canary,omitempty"`
	Done      map[string]bool `json:"done"`
	StartedAt time.Time       `json:"startedAt"`
}

func upgradeStatePath(cluster string) (string, error) {
	p, err := StatePath(cluster) // validates the name
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), cluster+".upgrade.json"), nil
}

// LoadUpgradeState returns the unfinished upgrade of cluster, or (nil, nil).
func LoadUpgradeState(cluster string) (*UpgradeState, error) {
	p, err := upgradeStatePath(cluster)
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
	var s UpgradeState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", p, err)
	}
	if s.Done == nil {
		s.Done = map[string]bool{}
	}
	return &s, nil
}

// Save writes the checkpoint atomically, mode 0600.
func (s *UpgradeState) Save() error {
	p, err := upgradeStatePath(s.Cluster)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeLocalSecret(p, b)
}

func (s *UpgradeState) remove() error {
	p, err := upgradeStatePath(s.Cluster)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// parseRelease reads a release tag such as v2.6.0.
func parseRelease(tag string) (v [3]int, err error) {
	parts := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	if len(parts) != 3 {
		return v, fmt.Errorf("%q is not a release tag such as v2.6.0", tag)
	}
	for i, p := range parts {
		if v[i], err = strconv.Atoi(p); err != nil || v[i] < 0 {
			return v, fmt.Errorf("%q is not a release tag such as v2.6.0", tag)
		}
	}
	return v, nil
}

// CheckUpgrade refuses version changes this operation doesn't do.
func CheckUpgrade(from, to string) error {
	f, err := parseRelease(from)
	if err != nil {
		return err
	}
	t, err := parseRelease(to)
	if err != nil {
		return err
	}
	switch {
	case t == f:
		return fmt.Errorf("the cluster already runs %s", from)
	case t[0] != f[0]:
		return fmt.Errorf("%s to %s changes the major version, which needs a migration this doesn't do", from, to)
	case t[1] < f[1] || (t[1] == f[1] && t[2] < f[2]):
		return fmt.Errorf("%s is older than %s: Garage can't be downgraded", to, from)
	}
	return nil
}

// SetComposeVersion changes the image tag and nothing else.
func SetComposeVersion(compose, tag string) (string, error) {
	loc := imageRE.FindStringSubmatchIndex(compose)
	if loc == nil {
		return "", fmt.Errorf("docker-compose.yml has no %s image line", Image)
	}
	return compose[:loc[2]] + tag + compose[loc[3]:], nil
}

// composeVersion reads a node's image tag. An adopted cluster's compose file
// isn't garage-tui's, so only that line is required of it.
func (u *Upgrade) composeVersion(compose string) (string, error) {
	if u.Cluster.AdoptedFrom != "" {
		return imageTag(compose)
	}
	return ComposeVersion(compose)
}

// rewriteFile replaces a file's content, keeping its mode: a file garage-tui
// didn't write stays as readable as its owner left it.
func rewriteFile(ctx context.Context, conn Conn, p, content string) error {
	q, tmp := sshexec.ShellQuote(p), sshexec.ShellQuote(p+".tmp")
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	if _, err := conn.RunInput(cctx, "cp -p "+q+" "+tmp+" && cat > "+tmp+" && mv -f "+tmp+" "+q, []byte(content)); err != nil {
		return fmt.Errorf("writing %s: %s", p, remoteErr(err))
	}
	return nil
}

// Upgrade runs the version change on an established cluster.
type Upgrade struct {
	Cluster *config.GarageClusterFile
	State   *UpgradeState
	Nodes   []*Member
	// OneNode stops after upgrading one node; running again continues.
	OneNode bool
	Log     func(string)

	upgraded int // nodes upgraded by this run
}

// ErrPaused is returned when OneNode stopped the run on purpose.
var ErrPaused = errors.New("stopped after one node, as asked")

func (u *Upgrade) logf(format string, args ...any) {
	if u.Log != nil {
		u.Log(fmt.Sprintf(format, args...))
	}
}

// UpgradeStep is one checkpointed step.
type UpgradeStep struct {
	Name, Title string
	run         func(context.Context) error
}

// Steps returns the upgrade steps in order.
func (u *Upgrade) Steps() []UpgradeStep {
	to := u.State.To
	steps := []UpgradeStep{
		{"pull", "Pull " + to + " on every node", u.pull},
		{"canary", "Record the contents and write a test object", u.canary},
		{"repair", "Sync the metadata tables between nodes", u.repair},
	}
	for _, m := range u.Nodes {
		m := m
		steps = append(steps, UpgradeStep{"node:" + m.Node.Host, "Upgrade " + m.Node.Host + ": stop, back up, start " + to,
			func(ctx context.Context) error { return u.node(ctx, m) }})
	}
	return append(steps,
		UpgradeStep{"verify", "Verify versions, contents and the test object", u.verify},
		UpgradeStep{"record", "Record the new version in the cluster file", u.record},
	)
}

// Run runs one step unless it is already done, and checkpoints it.
func (st UpgradeStep) Run(ctx context.Context, u *Upgrade) error {
	if u.State.Done[st.Name] {
		u.logf("already done")
		return nil
	}
	if err := st.run(ctx); err != nil {
		return err
	}
	u.State.Done[st.Name] = true
	return u.State.Save()
}

func (u *Upgrade) pull(ctx context.Context) error {
	for _, m := range u.Nodes {
		if _, err := m.exec(ctx, 15*time.Minute, m.Facts.dockerCmd("pull --quiet "+sshexec.ShellQuote(Image+":"+u.State.To))); err != nil {
			return err
		}
		u.logf("%s has %s:%s", m.Node.Host, Image, u.State.To)
	}
	return nil
}

func (u *Upgrade) canary(ctx context.Context) error {
	s, first := u.State, u.Nodes[0]
	g := first.Garage
	if s.Canary == nil {
		// Before the canary exists, so it isn't counted.
		inv, err := TakeInventory(ctx, g)
		if err != nil {
			return err
		}
		s.Inventory = &inv
		name := "garage-tui-canary-" + strings.ToLower(s.Stamp)
		b, err := g.CreateBucket(ctx, name)
		if err != nil {
			return fmt.Errorf("create canary bucket: %w", err)
		}
		k, err := g.CreateKey(ctx, name)
		if err != nil {
			_ = g.DeleteBucket(ctx, b.ID)
			return fmt.Errorf("create canary key: %w", err)
		}
		s.Canary = &Canary{BucketID: b.ID, Bucket: name, KeyID: k.AccessKeyID, Secret: k.SecretAccessKey}
		if err := s.Save(); err != nil {
			return err
		}
	}
	c := s.Canary
	if err := g.AllowBucketKey(ctx, c.BucketID, c.KeyID, garage.BucketKeyPermission{Read: true, Write: true}); err != nil {
		return fmt.Errorf("grant canary key: %w", err)
	}
	s3, err := s3Client(first.Conn, s.Region, c.KeyID, c.Secret)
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
			return fmt.Errorf("S3 put of the test object: %w", err)
		}
		if err := sleep(ctx, time.Second); err != nil {
			return err
		}
	}
	u.logf("%d buckets and %d keys recorded; test object written", len(s.Inventory.Buckets), len(s.Inventory.Keys))
	return nil
}

func (u *Upgrade) repair(ctx context.Context) error {
	if len(u.Nodes) < 2 {
		u.logf("single node: nothing to sync")
		return nil
	}
	if _, err := u.Nodes[0].garageCLI(ctx, 2*time.Minute, "repair --all-nodes --yes tables"); err != nil {
		return err
	}
	u.logf("table sync started on every node")
	return nil
}

// readCanary reads the test object through one node.
func (u *Upgrade) readCanary(ctx context.Context, m *Member) error {
	c := u.State.Canary
	s3, err := s3Client(m.Conn, u.State.Region, c.KeyID, c.Secret)
	if err != nil {
		return err
	}
	obj, err := s3.GetObject(ctx, c.Bucket, canaryObject, minio.GetObjectOptions{})
	if err != nil {
		return err
	}
	defer obj.Close()
	got, err := io.ReadAll(obj)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, canaryBody(c.Bucket)) {
		return errors.New("the test object's content changed")
	}
	return nil
}

// healthy waits until m reports a healthy cluster with every node up, itself
// running version, and serves the test object.
func (u *Upgrade) healthy(ctx context.Context, m *Member, version string) error {
	id, err := m.waitSelf(ctx)
	if err != nil {
		return err
	}
	want := len(u.Nodes)
	deadline := time.Now().Add(3 * time.Minute)
	last := "no answer"
	for time.Now().Before(deadline) {
		h, herr := m.Garage.GetClusterHealth(ctx)
		st, serr := m.Garage.GetClusterStatus(ctx)
		switch {
		case herr != nil:
			last = remoteErr(herr)
		case serr != nil:
			last = remoteErr(serr)
		case h.Status != "healthy" || h.StorageNodesUp != want:
			last = fmt.Sprintf("status %s, %d of %d nodes up", h.Status, h.StorageNodesUp, want)
		default:
			running := ""
			for _, n := range st.Nodes {
				if n.ID == id {
					running = n.GarageVersion
				}
			}
			if running != version {
				last = fmt.Sprintf("it reports version %q, not %s", running, version)
				break
			}
			if err := u.readCanary(ctx, m); err != nil {
				last = "reading the test object: " + err.Error()
				break
			}
			return nil
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("%s not healthy on %s after 3m: %s", m.Node.Host, version, TruncateOneLine(last, 200))
}

// othersUp refuses to take a node down while another one is down too.
func (u *Upgrade) othersUp(ctx context.Context, target *Member) error {
	for _, o := range u.Nodes {
		if o == target {
			continue
		}
		h, err := o.Garage.GetClusterHealth(ctx)
		if err != nil {
			return fmt.Errorf("%s isn't answering, so %s stays as it is: %w", o.Node.Host, target.Node.Host, err)
		}
		st, err := o.Garage.GetClusterStatus(ctx)
		if err != nil {
			return err
		}
		// The target may itself be stopped, from an interrupted run.
		up := 0
		for _, n := range st.Nodes {
			if n.IsUp {
				up++
			}
		}
		if up < len(u.Nodes)-1 || (h.Status != "healthy" && up == len(u.Nodes)) {
			return fmt.Errorf("the cluster is %s on %s (%d of %d nodes up): %s stays as it is", h.Status, o.Node.Host, up, len(u.Nodes), target.Node.Host)
		}
	}
	return nil
}

func (u *Upgrade) backupDir(m *Member) string {
	return m.file(path.Join("backups", "upgrade-"+u.State.Stamp))
}

func (u *Upgrade) node(ctx context.Context, m *Member) error {
	if u.OneNode && u.upgraded > 0 {
		return ErrPaused
	}
	s, q := u.State, sshexec.ShellQuote
	compose, err := m.cat(ctx, "docker-compose.yml")
	if err != nil {
		return err
	}
	version, err := u.composeVersion(compose)
	if err != nil {
		return err
	}
	if version != s.From && version != s.To {
		return fmt.Errorf("%s runs %s, neither %s nor %s", m.Node.Host, version, s.From, s.To)
	}
	if err := u.othersUp(ctx, m); err != nil {
		return err
	}
	stopped := time.Now()
	if version == s.From {
		if _, err := m.exec(ctx, 3*time.Minute, m.Facts.composeCmd("stop")); err != nil {
			return err
		}
		d := u.backupDir(m)
		cmd := fmt.Sprintf("umask 077 && mkdir -p %s && rm -rf %s && cp -Rp %s %s && cp -p %s %s %s/ && test -f %s",
			q(d), q(path.Join(d, "meta")),
			q(m.file("meta")), q(path.Join(d, "meta")),
			q(m.file("garage.toml")), q(m.file("docker-compose.yml")), q(d),
			q(path.Join(d, "meta", "cluster_layout")))
		if _, err := m.exec(ctx, 10*time.Minute, cmd); err != nil {
			return fmt.Errorf("backup failed, %s is stopped and unchanged: %w", m.Node.Host, err)
		}
		u.logf("%s stopped; metadata copied to %s", m.Node.Host, d)
		next, err := SetComposeVersion(compose, s.To)
		if err != nil {
			return err
		}
		if err := rewriteFile(ctx, m.Conn, m.file("docker-compose.yml"), next); err != nil {
			return err
		}
	}
	if _, err := m.exec(ctx, 3*time.Minute, m.Facts.composeCmd("up -d")); err != nil {
		return err
	}
	if err := u.healthy(ctx, m, s.To); err != nil {
		return err
	}
	u.upgraded++
	u.logf("%s runs %s and serves the test object (%.0fs from stop to healthy)", m.Node.Host, s.To, time.Since(stopped).Seconds())
	return nil
}

func (u *Upgrade) verify(ctx context.Context) error {
	for _, m := range u.Nodes {
		if err := u.healthy(ctx, m, u.State.To); err != nil {
			return err
		}
	}
	inv, err := TakeInventory(ctx, u.Nodes[0].Garage)
	if err != nil {
		return err
	}
	if d := u.State.Inventory.Diff(inv); d != "" {
		return fmt.Errorf("the contents differ from before: %s", d)
	}
	u.removeCanary(ctx)
	u.logf("%d buckets and %d keys match; every node on %s", len(u.State.Inventory.Buckets), len(u.State.Inventory.Keys), u.State.To)
	return nil
}

// removeCanary is best effort: a leftover test bucket doesn't fail the run.
func (u *Upgrade) removeCanary(ctx context.Context) {
	c := u.State.Canary
	if c == nil {
		return
	}
	first := u.Nodes[0]
	// A bucket with an object in it can't be deleted.
	if s3, err := s3Client(first.Conn, u.State.Region, c.KeyID, c.Secret); err == nil {
		_ = s3.RemoveObject(ctx, c.Bucket, canaryObject, minio.RemoveObjectOptions{})
	}
	var left []string
	if err := first.Garage.DeleteKey(ctx, c.KeyID); err != nil {
		left = append(left, "key "+c.KeyID)
	}
	if err := first.Garage.DeleteBucket(ctx, c.BucketID); err != nil {
		left = append(left, "bucket "+c.Bucket)
	}
	if len(left) > 0 {
		u.logf("note: delete these by hand: %s", strings.Join(left, ", "))
	}
}

func (u *Upgrade) record(ctx context.Context) error {
	next := *u.Cluster
	next.Cluster.GarageVersion = u.State.To
	file, err := config.Update(&next)
	if err != nil {
		return fmt.Errorf("saving the cluster file: %w", err)
	}
	u.logf("updated %s", file)
	return nil
}

// Rollback puts every node that was upgraded back on the old version with the
// metadata copied just before. A node that never changed keeps its own, which
// is current.
func (u *Upgrade) Rollback(ctx context.Context) error {
	s, q := u.State, sshexec.ShellQuote
	composes := make([]string, len(u.Nodes))
	for i, m := range u.Nodes {
		c, err := m.cat(ctx, "docker-compose.yml")
		if err != nil {
			return err
		}
		composes[i] = c
		v, err := u.composeVersion(c)
		if err != nil {
			return err
		}
		// Check every backup before anything is stopped.
		if v == s.To {
			d := u.backupDir(m)
			if _, err := m.exec(ctx, checkTimeout, "test -f "+q(path.Join(d, "meta", "cluster_layout"))+" && test -f "+q(path.Join(d, "docker-compose.yml"))); err != nil {
				return fmt.Errorf("no complete backup in %s on %s; nothing was changed", d, m.Node.Host)
			}
		}
	}
	for _, m := range u.Nodes {
		if _, err := m.exec(ctx, 3*time.Minute, m.Facts.composeCmd("stop")); err != nil {
			return err
		}
	}
	for i, m := range u.Nodes {
		if v, _ := u.composeVersion(composes[i]); v != s.To {
			u.logf("%s was never upgraded: its metadata is kept", m.Node.Host)
			continue
		}
		d := u.backupDir(m)
		meta, failed := m.file("meta"), m.file("meta.failed-"+s.Stamp)
		// The newer meta is kept, once. The compose file is restored last: it
		// is what says this node still needs restoring.
		cmd := fmt.Sprintf("if [ ! -e %s ]; then mv %s %s; fi && rm -rf %s && cp -Rp %s %s && cp -p %s %s && cp -p %s %s",
			q(failed), q(meta), q(failed),
			q(meta), q(path.Join(d, "meta")), q(meta),
			q(path.Join(d, "garage.toml")), q(m.file("garage.toml")),
			q(path.Join(d, "docker-compose.yml")), q(m.file("docker-compose.yml")))
		if _, err := m.exec(ctx, 10*time.Minute, cmd); err != nil {
			return fmt.Errorf("restoring %s: %w", m.Node.Host, err)
		}
		u.logf("%s: %s and its metadata restored from %s", m.Node.Host, s.From, d)
	}
	for _, m := range u.Nodes {
		if _, err := m.exec(ctx, 3*time.Minute, m.Facts.composeCmd("up -d")); err != nil {
			return err
		}
	}
	for _, m := range u.Nodes {
		if s.Canary != nil {
			if err := u.healthy(ctx, m, s.From); err != nil {
				return err
			}
		} else if _, err := m.waitSelf(ctx); err != nil {
			return err
		}
	}
	if err := u.repair(ctx); err != nil {
		u.logf("note: %v", err)
	}
	u.removeCanary(ctx)
	if s.Inventory != nil {
		inv, err := TakeInventory(ctx, u.Nodes[0].Garage)
		if err != nil {
			u.logf("note: couldn't check the contents: %v", err)
		} else if d := s.Inventory.Diff(inv); d != "" {
			u.logf("note: contents differ from before the upgrade: %s", d)
		}
	}
	// The cluster file only changes in the last step, but put it right in case.
	next := *u.Cluster
	next.Cluster.GarageVersion = s.From
	if _, err := config.Update(&next); err != nil {
		return err
	}
	u.logf("the cluster is running %s again", s.From)
	return s.remove()
}
