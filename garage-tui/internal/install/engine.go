package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/sshexec"
)

// Conn is a node connection the engine can run commands on and tunnel
// TCP through. *sshexec.Client implements it.
type Conn interface {
	Runner
	Dial(network, addr string) (net.Conn, error)
}

// Step is one resumable install step (§7 steps 5-10).
type Step struct {
	Name  string // key in State.Done
	Title string
	run   func(ctx context.Context) error
}

// Run executes the step and records it as done in the state file.
func (st Step) Run(ctx context.Context, e *Engine) error {
	if e.State.Done[st.Name] {
		e.logf("%s: already done in an earlier run, skipping", st.Title)
		return nil
	}
	if err := st.run(ctx); err != nil {
		return err
	}
	e.State.Done[st.Name] = true
	return e.State.Save()
}

// Engine runs a single-node install against one node.
type Engine struct {
	Conn   Conn
	Garage *garage.Client
	State  *State
	// Log receives progress lines. It must not be given secrets, and the
	// engine never passes it any.
	Log func(string)
}

// NewState starts a fresh install: secrets are generated here, once.
func NewState(s Settings, f *Facts, rpcPublicIP string) (*State, error) {
	sec, err := NewSecrets()
	if err != nil {
		return nil, err
	}
	return &State{
		Settings:      s,
		Facts:         *f,
		Secrets:       sec,
		RPCPublicAddr: net.JoinHostPort(rpcPublicIP, fmt.Sprint(Ports.RPC)),
		Done:          map[string]bool{},
		StartedAt:     time.Now().UTC(),
	}, nil
}

func (e *Engine) logf(format string, args ...any) {
	if e.Log != nil {
		e.Log(fmt.Sprintf(format, args...))
	}
}

// Steps returns the install steps in order.
func (e *Engine) Steps() []Step {
	return []Step{
		{"files", "Write garage.toml and docker-compose.yml", e.writeFiles},
		{"pull", "Pull the Garage image", e.pull},
		{"up", "Start the container", e.up},
		{"wait", "Wait for Garage to start", e.waitUp},
		{"layout", "Assign the storage layout", e.layout},
		{"health", "Wait for the cluster to be healthy", e.health},
		{"smoke", "Smoke test: bucket, key, S3 put/get/delete", e.smoke},
		{"save", "Save the cluster config file", e.save},
	}
}

func (e *Engine) facts() *Facts { return &e.State.Facts }

func (e *Engine) exec(ctx context.Context, timeout time.Duration, cmd string) (string, error) {
	out, err := run(ctx, e.Conn, timeout, cmd)
	if err != nil {
		return out, errors.New(TruncateOneLine(remoteErr(err), 300))
	}
	return out, nil
}

// writeFile writes content to p on the node via stdin (never argv: the
// content may be secret), mode 0600, atomically.
func (e *Engine) writeFile(ctx context.Context, p, content string) error {
	q := sshexec.ShellQuote(p)
	tmp := sshexec.ShellQuote(p + ".tmp")
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	if _, err := e.Conn.RunInput(cctx, "umask 077 && cat > "+tmp+" && mv -f "+tmp+" "+q, []byte(content)); err != nil {
		return fmt.Errorf("writing %s: %s", p, remoteErr(err))
	}
	return nil
}

func (e *Engine) writeFiles(ctx context.Context) error {
	f := e.facts()
	w := f.Workdir
	if _, err := e.exec(ctx, checkTimeout, fmt.Sprintf("mkdir -p %s %s && chmod 700 %s %s %s",
		sshexec.ShellQuote(path.Join(w, "data")), sshexec.ShellQuote(path.Join(w, "meta")),
		sshexec.ShellQuote(w), sshexec.ShellQuote(path.Join(w, "data")), sshexec.ShellQuote(path.Join(w, "meta")))); err != nil {
		return err
	}
	toml := GarageToml(TomlInput{ReplicationFactor: 1, RPCPublicAddr: e.State.RPCPublicAddr, Secrets: e.State.Secrets, Region: e.State.Settings.S3Region()})
	if err := e.writeFile(ctx, path.Join(w, "garage.toml"), toml); err != nil {
		return err
	}
	compose := Compose(ComposeInput{GarageVersion: e.State.Settings.GarageVersion, DockerKind: f.DockerKind, UID: f.Identity.UID, GID: f.Identity.GID, Hostname: e.State.Settings.Host})
	if err := e.writeFile(ctx, path.Join(w, "docker-compose.yml"), compose); err != nil {
		return err
	}
	e.logf("wrote %s/garage.toml (0600) and docker-compose.yml", w)
	return nil
}

func (e *Engine) pull(ctx context.Context) error {
	e.logf("pulling %s:%s (can take a few minutes)", Image, e.State.Settings.GarageVersion)
	_, err := e.exec(ctx, 15*time.Minute, e.facts().composeCmd("pull --quiet"))
	return err
}

func (e *Engine) up(ctx context.Context) error {
	if _, err := e.exec(ctx, 2*time.Minute, e.facts().composeCmd("up -d")); err != nil {
		return err
	}
	e.logf("container started")
	return nil
}

func (e *Engine) containerLogs(ctx context.Context) string {
	out, _ := run(ctx, e.Conn, checkTimeout, e.facts().dockerCmd("logs --tail 15 garage 2>&1"))
	return TruncateOneLine(out, 400)
}

func (e *Engine) waitUp(ctx context.Context) error {
	deadline := time.Now().Add(90 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		st, err := e.Garage.GetClusterStatus(ctx)
		if err == nil {
			for _, n := range st.Nodes {
				if n.LastSeenSecsAgo == nil && n.IsUp {
					e.State.NodeID = n.ID
					e.logf("Garage %s is up, node %s…", n.GarageVersion, short(n.ID))
					return nil
				}
			}
			lastErr = errors.New("node not reported up yet")
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("Garage didn't come up within 90s (%v). Container log: %s", TruncateOneLine(remoteErr(lastErr), 150), e.containerLogs(ctx))
}

func (e *Engine) layout(ctx context.Context) error {
	if e.State.NodeID == "" {
		return errors.New("node ID unknown: the wait step didn't record it")
	}
	l, err := e.Garage.GetClusterLayout(ctx)
	if err != nil {
		return err
	}
	if r := l.RoleFor(e.State.NodeID); r != nil {
		e.logf("node already has a role (zone %s), layout version %d", r.Zone, l.Version)
		return nil
	}
	capacity := int64(e.State.Settings.CapacityGB) << 30
	staged, err := e.Garage.AssignRole(ctx, e.State.NodeID, "dc1", capacity)
	if err != nil {
		return err
	}
	if err := e.Garage.ApplyClusterLayout(ctx, staged.Version+1); err != nil {
		return err
	}
	e.logf("layout version %d applied: zone dc1, %d GiB", staged.Version+1, e.State.Settings.CapacityGB)
	return nil
}

func (e *Engine) health(ctx context.Context) error {
	deadline := time.Now().Add(60 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		h, err := e.Garage.GetClusterHealth(ctx)
		if err == nil && h.Status == "healthy" {
			e.logf("cluster healthy: %d/%d partitions with quorum", h.PartitionsQuorum, h.Partitions)
			return nil
		}
		if err != nil {
			last = remoteErr(err)
		} else {
			last = "status " + h.Status
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("cluster not healthy after 60s: %s", TruncateOneLine(last, 200))
}

// WithScratchBucket creates a throwaway bucket and a read/write key
// through the guarded Phase 2 client, hands fn an S3 client tunnelled
// through SSH to the node's 127.0.0.1:3900, and always deletes the key
// and bucket afterwards. fn must delete the objects it writes (a bucket
// with objects in it can't be deleted); cleanup reports anything left.
func WithScratchBucket(ctx context.Context, conn Conn, g *garage.Client, region string, logf func(string, ...any), fn func(s3 *minio.Client, bucket string) error) (err error) {
	name := fmt.Sprintf("garage-tui-selftest-%d", time.Now().Unix())
	bucket, err := g.CreateBucket(ctx, name)
	if err != nil {
		return fmt.Errorf("create bucket: %w", err)
	}
	logf("created bucket %s", name)
	var key *garage.CreatedKey
	defer func() {
		var leftovers []string
		if key != nil {
			if derr := g.DeleteKey(context.Background(), key.AccessKeyID); derr != nil {
				leftovers = append(leftovers, "key "+key.AccessKeyID)
			}
		}
		if derr := g.DeleteBucket(context.Background(), bucket.ID); derr != nil {
			leftovers = append(leftovers, "bucket "+name)
		}
		if len(leftovers) > 0 {
			msg := "cleanup left behind: " + strings.Join(leftovers, ", ")
			logf("%s", msg)
			if err == nil {
				err = errors.New(msg)
			}
		} else {
			logf("deleted the self-test key and bucket")
		}
	}()

	key, err = g.CreateKey(ctx, name)
	if err != nil {
		return fmt.Errorf("create key: %w", err)
	}
	if err = g.AllowBucketKey(ctx, bucket.ID, key.AccessKeyID, garage.BucketKeyPermission{Read: true, Write: true}); err != nil {
		return fmt.Errorf("grant read/write: %w", err)
	}
	logf("created key and granted read/write")

	tr := &http.Transport{
		DialContext: func(_ context.Context, network, _ string) (net.Conn, error) {
			return conn.Dial(network, fmt.Sprintf("127.0.0.1:%d", Ports.S3))
		},
	}
	s3, err := minio.New(fmt.Sprintf("127.0.0.1:%d", Ports.S3), &minio.Options{
		Creds:        credentials.NewStaticV4(key.AccessKeyID, key.SecretAccessKey, ""),
		Region:       region,
		BucketLookup: minio.BucketLookupPath,
		Transport:    tr,
	})
	if err != nil {
		return fmt.Errorf("S3 client: %w", err)
	}
	return fn(s3, name)
}

// smoke round-trips one object through a scratch bucket.
func (e *Engine) smoke(ctx context.Context) error {
	return WithScratchBucket(ctx, e.Conn, e.Garage, e.State.Settings.S3Region(), e.logf, func(s3 *minio.Client, name string) (err error) {
		putDone := false
		defer func() {
			if putDone {
				_ = s3.RemoveObject(context.Background(), name, "selftest.txt", minio.RemoveObjectOptions{})
			}
		}()
		body := []byte("garage-tui self-test " + name + "\n")
		// Garage can take a moment to see a freshly granted permission.
		for attempt := 0; ; attempt++ {
			_, err = s3.PutObject(ctx, name, "selftest.txt", bytes.NewReader(body), int64(len(body)), minio.PutObjectOptions{ContentType: "text/plain"})
			if err == nil || attempt >= 4 {
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil {
			return fmt.Errorf("S3 put: %w", err)
		}
		putDone = true
		obj, err := s3.GetObject(ctx, name, "selftest.txt", minio.GetObjectOptions{})
		if err != nil {
			return fmt.Errorf("S3 get: %w", err)
		}
		got, err := io.ReadAll(obj)
		obj.Close()
		if err != nil {
			return fmt.Errorf("S3 get: %w", err)
		}
		if !bytes.Equal(got, body) {
			return fmt.Errorf("S3 get returned %d bytes that don't match what was written", len(got))
		}
		if err = s3.RemoveObject(ctx, name, "selftest.txt", minio.RemoveObjectOptions{}); err != nil {
			return fmt.Errorf("S3 delete: %w", err)
		}
		putDone = false
		e.logf("S3 put, get and delete of one object succeeded")
		return nil
	})
}

// ClusterFile builds the per-cluster config file for this install.
func (e *Engine) ClusterFile() *config.GarageClusterFile {
	s, f := e.State.Settings, e.State.Facts
	return &config.GarageClusterFile{
		ClusterName:    s.ClusterName,
		DeploymentType: "single",
		Nodes: []config.Node{{
			Name: s.ClusterName, Host: s.Host, SSHUser: s.SSHUser,
			Platform: f.Platform.OS, Arch: f.Platform.Arch, DockerKind: f.DockerKind,
			DockerBin: f.DockerBin, DockerHost: f.DockerHost, Workdir: f.Workdir,
		}},
		Cluster: config.Cluster{
			RPCSecret: e.State.Secrets.RPCSecret, AdminToken: e.State.Secrets.AdminToken, MetricsToken: e.State.Secrets.MetricsToken,
			CapacityPerNode: fmt.Sprintf("%dG", s.CapacityGB), DataDir: path.Join(f.Workdir, "data"), MetaDir: path.Join(f.Workdir, "meta"),
			Workdir: f.Workdir, GarageVersion: s.GarageVersion, Region: s.S3Region(), ReplicationFactor: 1,
			Ports: config.Ports{S3API: Ports.S3, RPC: Ports.RPC, S3Web: Ports.Web, Admin: Ports.Admin},
		},
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
	}
}

func (e *Engine) save(ctx context.Context) error {
	p, err := config.SaveNew(e.ClusterFile())
	if err != nil {
		return err
	}
	e.State.ClusterFile = p
	e.logf("saved %s (0600)", p)
	return nil
}

func short(id string) string {
	if len(id) > 16 {
		return id[:16]
	}
	return id
}
